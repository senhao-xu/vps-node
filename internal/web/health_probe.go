package web

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sagernet/quic-go"
	"github.com/sagernet/sing-quic/hysteria2"

	"vps-node/internal/agentruntime/probe"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

type healthTask struct {
	node     repo.Node
	revision string
}

func RunNodeHealth(ctx context.Context, store *repo.Repo, key []byte, logger *slog.Logger) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		tasks, err := pendingHealth(ctx, store)
		if err != nil {
			logger.Warn("load node health checks", "error", err)
			continue
		}
		var workers sync.WaitGroup
		for _, task := range tasks {
			workers.Go(func() {
				sample := probeNode(ctx, task.node, key)
				if ctx.Err() != nil || !store.Maintenance.TryRLock() {
					return
				}
				defer store.Maintenance.RUnlock()
				if err := saveHealth(ctx, store, task, sample); err != nil {
					logger.Warn("save node health check", "node_id", task.node.ID, "error", err)
				}
			})
		}
		workers.Wait()
	}
}

// Hold the restore lock only for snapshots and writes, never across network I/O.
func pendingHealth(ctx context.Context, store *repo.Repo) ([]healthTask, error) {
	if !store.Maintenance.TryRLock() {
		return nil, nil
	}
	defer store.Maintenance.RUnlock()
	rows, err := store.DB.QueryContext(ctx, `SELECT h.node_id,h.revision FROM node_health h
 JOIN nodes n ON n.id=h.node_id JOIN servers s ON s.id=n.server_id
 WHERE n.status='active' AND s.status='active' AND h.due BETWEEN 1 AND ?
 ORDER BY h.due,h.node_id LIMIT 12`, store.CurrentTime().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []healthTask
	for rows.Next() {
		var t healthTask
		if err := rows.Scan(&t.node.ID, &t.revision); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range tasks {
		tasks[i].node, err = store.GetNode(ctx, tasks[i].node.ID)
		if err != nil {
			return nil, err
		}
	}
	return tasks, nil
}

type healthProbe struct {
	mode string
	tls  *tls.Config
	obfs string
}

func nodeProbe(n repo.Node, key []byte) (healthProbe, error) {
	var settings map[string]any
	if err := json.Unmarshal([]byte(n.ProtocolSettings), &settings); err != nil {
		return healthProbe{}, err
	}
	p := healthProbe{mode: "TCP"}
	isQUIC := n.Protocol == repo.ProtocolHysteria2 || n.Protocol == repo.ProtocolNaive && singbox.NaiveNetwork(settings) == "udp"
	if n.Protocol == repo.ProtocolVLESS && singbox.VLESSMode(settings) != singbox.VLESSTLS {
		return p, nil
	}
	if !isQUIC && n.SNI == "" {
		return p, nil
	}
	options := singbox.StreamTLS(n.Protocol, settings)
	insecure, _ := options["allow_insecure"].(bool)
	p.mode = "TLS"
	p.tls = &tls.Config{ServerName: n.SNI, InsecureSkipVerify: insecure, NextProtos: []string{"h2", "http/1.1"}}
	if !insecure && len(n.SecretEnc) > 0 {
		raw, err := secrets.Decrypt(key, n.SecretEnc)
		if err != nil {
			return p, err
		}
		var secret struct {
			Certificate string `json:"certificate"`
		}
		if err := json.Unmarshal(raw, &secret); err != nil {
			return p, err
		}
		if secret.Certificate != "" {
			pool, err := x509.SystemCertPool()
			if err != nil {
				pool = x509.NewCertPool()
			}
			pool.AppendCertsFromPEM([]byte(secret.Certificate))
			p.tls.RootCAs = pool
		}
	}
	if isQUIC {
		p.mode = "QUIC"
		p.tls.NextProtos = []string{"h3"}
		obfs := singbox.SettingMap(settings, "obfs")
		if obfs["open"] != false {
			p.obfs = singbox.SettingString(obfs, "password")
		}
	}
	return p, nil
}

func (p healthProbe) dial(ctx context.Context, ip netip.Addr, port int) error {
	if p.mode == "QUIC" {
		network := "udp4"
		if ip.Is6() {
			network = "udp6"
		}
		udp, err := net.ListenUDP(network, nil)
		if err != nil {
			return err
		}
		defer udp.Close()
		var socket net.PacketConn = udp
		if p.obfs != "" {
			socket = hysteria2.NewSalamanderConn(socket, []byte(p.obfs))
		}
		conn, err := quic.Dial(ctx, socket, &net.UDPAddr{IP: ip.AsSlice(), Port: port}, p.tls, nil)
		if err != nil {
			return err
		}
		_ = conn.CloseWithError(0, "")
		return nil
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	if p.tls != nil {
		return tls.Client(conn, p.tls).HandshakeContext(ctx)
	}
	return nil
}

func probeNode(ctx context.Context, n repo.Node, key []byte) healthSample {
	p, err := nodeProbe(n, key)
	result := healthSample{Mode: p.mode}
	if err != nil {
		result.unavailable = true
		result.Error = "节点配置读取失败"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", strings.Trim(n.Address, "[]"))
	if err != nil {
		result.Error = "域名解析失败"
		return result
	}
	// Pin the exact validated address for TCP, QUIC and ICMP alike.
	var targets []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if !subscription.IsPrivateOrSpecialIP(ip) {
			targets = append(targets, ip)
		}
	}
	if len(targets) == 0 {
		result.unavailable = true
		result.Error = "无公网地址"
		return result
	}
	loss := make(chan *int, 1)
	if targets[0].Is4() {
		go func() { loss <- probe.LostIPv4(ctx, targets[0].AsSlice()) }()
	} else {
		loss <- nil
	}
	result.Error = p.mode + " 连接失败"
	for _, ip := range targets {
		if ctx.Err() != nil {
			break
		}
		attempt, stop := context.WithTimeout(ctx, 4*time.Second)
		start := time.Now()
		err = p.dial(attempt, ip, n.Port)
		elapsed := time.Since(start)
		stop()
		if err == nil {
			result.Latency = max(1, elapsed.Milliseconds())
			result.Error = ""
			break
		}
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			result.Error = "TLS 证书验证失败"
		} else if errors.Is(err, context.DeadlineExceeded) {
			result.Error = p.mode + " 连接超时"
		}
	}
	if lost := <-loss; lost != nil {
		percent := *lost * 20
		result.Loss = &percent
	}
	return result
}
