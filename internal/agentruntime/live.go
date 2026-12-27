package agentruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"

	"vps-node/internal/agentstate"
)

type liveKernel interface {
	Activity(watch, targets bool) agentstate.LiveReport
	Disconnect([]string)
	DialProbe(context.Context, string, string) (net.Conn, error)
}

// The sync worker owns Start and Stop. Telemetry drains retired counters.
func (l *Loop) stopDisabled() {
	l.mu.Lock()
	l.forceApply = true
	l.lastSyncError = ""
	stopped := l.stopped
	l.mu.Unlock()
	if stopped || l.kernel == nil {
		return
	}
	err := l.kernel.Stop()
	l.mu.Lock()
	l.stopped = err == nil
	l.lastSyncAt = time.Time{}
	l.state.AppliedRevision = 0
	l.state.AppliedGeneration = ""
	l.failedAttempts = 0
	l.lastApplyError = ""
	l.activity = nil
	if err != nil {
		l.lastApplyError = truncate(err.Error(), 256)
	}
	nudge := l.nudgeHeartbeat
	l.mu.Unlock()
	if err != nil {
		l.logger.Error("failed to stop disabled proxy", "error", err)
		return
	}
	l.logger.Info("server disabled, proxy stopped")
	if nudge != nil {
		nudge()
	}
}

// Network counters reset independently when interfaces disappear or restart.
type linkCounters struct{ tx, rx int64 }
type networkSample struct {
	at    time.Time
	links map[string]linkCounters
}

func (s *networkSample) collect() *agentstate.Network {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil
	}
	now := time.Now()
	links := make(map[string]linkCounters)
	var tx, rx int64
	for _, line := range strings.Split(string(raw), "\n") {
		name, data, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "lo" {
			continue
		}
		fields := strings.Fields(data)
		if len(fields) < 9 {
			continue
		}
		sent, e1 := strconv.ParseInt(fields[8], 10, 64)
		received, e2 := strconv.ParseInt(fields[0], 10, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		links[name] = linkCounters{sent, received}
		if prev, ok := s.links[name]; ok {
			tx += max(0, sent-prev.tx)
			rx += max(0, received-prev.rx)
		}
	}
	elapsed := now.Sub(s.at).Seconds()
	first := s.at.IsZero()
	s.links, s.at = links, now
	if first || elapsed <= 0 {
		return nil
	}
	var load float64
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		field, _, _ := strings.Cut(string(data), " ")
		load, _ = strconv.ParseFloat(field, 64)
	}
	return &agentstate.Network{TX: int64(float64(tx) / elapsed), RX: int64(float64(rx) / elapsed), Load: load}
}

func (l *Loop) runLive(ctx context.Context) {
	kernel, ok := l.kernel.(liveKernel)
	if !ok {
		return
	}
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	var watch, targets, busy bool
	var network networkSample
	var result *agentstate.SpeedResult
	done := make(chan *agentstate.SpeedResult, 1)
	var generation string
	for {
		select {
		case <-ctx.Done():
			if busy {
				<-done
			}
			return
		case result = <-done:
			busy = false
		case <-tick.C:
		}
		l.mu.Lock()
		enabled, current := l.liveEnabled && !l.stopped, l.liveGeneration
		if l.state.AppliedRevision > 0 && current != l.state.AppliedGeneration {
			enabled = false
		}
		l.mu.Unlock()
		if !enabled {
			result = nil
			watch, targets = false, false
			network = networkSample{}
			continue
		}
		if generation != current {
			result = nil
			watch = false
			generation = current
		}
		report := kernel.Activity(watch, targets && l.cfg.Collection.Visits)
		report.Network = network.collect()
		report.Generation = generation
		report.Result = result
		report.Busy = busy
		l.mu.Lock()
		if l.liveEnabled {
			l.activity = &report.Activity
		}
		l.mu.Unlock()
		poll, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
		commands, err := l.client.Live(poll, report)
		cancel()
		if err != nil {
			watch, targets = false, false
			continue
		}
		result = nil
		watch, targets = commands.Watch, commands.Targets
		kernel.Disconnect(commands.Close)
		if task := commands.Test; task != nil && !busy {
			busy = true
			go func() { done <- measureSpeed(ctx, kernel, *task) }()
		}
	}
}

func measureSpeed(parent context.Context, kernel liveKernel, task agentstate.SpeedTask) *agentstate.SpeedResult {
	ctx, cancel := context.WithTimeout(parent, 28*time.Second)
	defer cancel()
	transport := &http.Transport{DisableCompression: true, DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		return kernel.DialProbe(ctx, task.Tag, addr)
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	result := &agentstate.SpeedResult{ID: task.ID}
	loss := make(chan *int, 1)
	go func() { loss <- directPacketLoss(ctx) }()
	defer func() { result.ICMPLost = <-loss }()
	probe := func(size int64, timeout time.Duration) (time.Duration, bool) {
		requestCtx, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, "https://speed.cloudflare.com/__down?bytes="+strconv.FormatInt(size, 10), nil)
		if err != nil {
			return 0, false
		}
		start := time.Now()
		res, err := client.Do(req)
		if err != nil {
			return 0, false
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return 0, false
		}
		n, err := io.Copy(io.Discard, io.LimitReader(res.Body, size+1))
		return time.Since(start), err == nil && n == size
	}
	for range 5 {
		elapsed, ok := probe(1, 3*time.Second)
		if !ok {
			result.Failures++
			continue
		}
		result.LatencyMS += float64(elapsed) / float64(time.Millisecond)
	}
	if result.Failures == 5 {
		result.Error = "节点出口探测失败，请检查入站、分流策略和网络"
		return result
	}
	result.LatencyMS /= float64(5 - result.Failures)
	const download = 4 << 20
	elapsed, ok := probe(download, 12*time.Second)
	if !ok || elapsed <= 0 {
		result.Error = "下载失败或超时"
		return result
	}
	result.BytesPerSecond = int64(download / elapsed.Seconds())
	return result
}

// ICMP measures the host's direct IPv4 path. A missing socket or route is
// different from a probe that was sent but timed out.
func directPacketLoss(ctx context.Context) *int {
	ip := net.IPv4(1, 1, 1, 1)
	var target net.Addr = &net.UDPAddr{IP: ip}
	conn, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		target = &net.IPAddr{IP: ip}
		conn, err = icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			return nil
		}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	payload := []byte(rand.Text())
	buffer := make([]byte, 1500)
	lost := 0
	for seq := range 5 {
		message := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: os.Getpid() & 0xffff, Seq: seq, Data: payload}}
		packet, err := message.Marshal(nil)
		if err != nil || conn.SetDeadline(time.Now().Add(time.Second)) != nil {
			return nil
		}
		if _, err := conn.WriteTo(packet, target); err != nil {
			return nil
		}
		for {
			n, peer, err := conn.ReadFrom(buffer)
			if os.IsTimeout(err) {
				lost++
				break
			}
			if err != nil {
				return nil
			}
			reply, err := icmp.ParseMessage(1, buffer[:n])
			if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			var source net.IP
			switch addr := peer.(type) {
			case *net.UDPAddr:
				source = addr.IP
			case *net.IPAddr:
				source = addr.IP
			}
			if !source.Equal(ip) {
				continue
			}
			echo, ok := reply.Body.(*icmp.Echo)
			if ok && echo.Seq == seq && bytes.Equal(echo.Data, payload) {
				break
			}
		}
	}
	return &lost
}
