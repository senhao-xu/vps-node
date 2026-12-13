package agentruntime

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"vps-node/internal/agentclient"
)

const (
	detectionTypeSNI = "sni"

	defaultSNIPort = 443
	sniDialTimeout = 4 * time.Second
	sniMaxHosts    = 32
	sniConcurrency = 8
)

const (
	sniStatusOK   = "ok"
	sniStatusWarn = "warn"
	sniStatusFail = "fail"
)

const sniUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

type sniRunParams struct {
	Hosts []string `json:"hosts"`
}

// SNIDetector probes REALITY handshake targets from the server itself: a
// usable dest must speak TLS 1.3 with ALPN h2, present a certificate that
// covers the host, and not redirect across hosts or ride a free public CDN.
type SNIDetector struct {
	// port overrides the probe port in tests; zero means the default 443.
	port int
	// dialTimeout overrides sniDialTimeout in tests; zero means sniDialTimeout.
	dialTimeout time.Duration
	// insecureTLS skips TLS certificate verification in tests with self-signed
	// servers; production always leaves this false.
	insecureTLS bool
	// dialControl overrides the dialer's Control check in tests that dial
	// loopback servers; nil defaults to rejectPrivateIPControl.
	dialControl func(network, address string, c syscall.RawConn) error
}

func NewSNIDetector() *SNIDetector {
	return &SNIDetector{
		dialControl: rejectPrivateIPControl,
	}
}

func (d *SNIDetector) effectiveTimeout() time.Duration {
	if d.dialTimeout > 0 {
		return d.dialTimeout
	}
	return sniDialTimeout
}

func (d *SNIDetector) effectiveDialControl() func(network, address string, c syscall.RawConn) error {
	if d.dialControl != nil {
		return d.dialControl
	}
	return rejectPrivateIPControl
}

func rejectPrivateIPControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("invalid dial address %q: %w", address, err)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("invalid dial ip %q: %w", host, err)
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) {
		return fmt.Errorf("refusing to dial non-public address %s", addr)
	}
	return nil
}

func isValidSNIHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func (d *SNIDetector) Type() string { return detectionTypeSNI }

func (d *SNIDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	var p sniRunParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("decode sni params: %w", err)
		}
	}
	hosts := normalizeSNIHosts(p.Hosts)
	if len(hosts) == 0 {
		return nil, fmt.Errorf("sni params: no hosts")
	}
	if len(hosts) > sniMaxHosts {
		hosts = hosts[:sniMaxHosts]
	}

	items := make([]agentclient.SNIResultItem, len(hosts))
	sem := make(chan struct{}, sniConcurrency)
	var wg sync.WaitGroup
	for i, host := range hosts {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, host string) {
			defer wg.Done()
			defer func() { <-sem }()
			items[i] = d.probe(ctx, host)
		}(i, host)
	}
	wg.Wait()

	results := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		results = append(results, buf)
	}
	return results, nil
}

func normalizeSNIHosts(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	hosts := make([]string, 0, len(raw))
	for _, host := range raw {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	return hosts
}

func (d *SNIDetector) probe(ctx context.Context, host string) agentclient.SNIResultItem {
	item := agentclient.SNIResultItem{Host: host, Status: sniStatusFail}

	if !isValidSNIHost(host) {
		item.Notes = "invalid host"
		return item
	}

	port := d.port
	if port == 0 {
		port = defaultSNIPort
	}
	timeout := d.effectiveTimeout()
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: d.effectiveDialControl(),
	}

	started := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		item.Notes = "dial failed"
		return item
	}
	tlsConn := tls.Client(conn, &tls.Config{
		ServerName:         host,
		NextProtos:         []string{"h2", "http/1.1"},
		InsecureSkipVerify: d.insecureTLS,
		MinVersion:         tls.VersionTLS12,
	})
	hsCtx, hsCancel := context.WithTimeout(ctx, timeout)
	err = tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	if err != nil {
		_ = conn.Close()
		item.Notes = "tls handshake failed"
		return item
	}
	item.RTTMS = float64(time.Since(started).Milliseconds())

	state := tlsConn.ConnectionState()
	item.TLSVersion = tlsVersionText(state.Version)
	item.ALPN = state.NegotiatedProtocol
	sanMatch := certCoversHost(state.PeerCertificates, host)

	var notes []string
	if item.TLSVersion != "TLSv1.3" {
		notes = append(notes, "needs TLS 1.3, got "+item.TLSVersion)
	}
	if item.ALPN != "h2" {
		notes = append(notes, "needs h2, got "+orDefault(item.ALPN, "none"))
	}
	if !sanMatch {
		notes = append(notes, "certificate does not cover host")
	}
	if len(notes) > 0 {
		item.Notes = strings.Join(notes, "; ")
		_ = tlsConn.Close()
		return item
	}
	_ = tlsConn.Close()

	d.classifyHTTP(ctx, host, &item)
	if item.Notes != "" {
		item.Status = sniStatusWarn
		return item
	}
	item.Status = sniStatusOK
	return item
}

// classifyHTTP issues one HEAD request to grade the redirect and CDN surface.
// Failures are non-fatal: sites that block HEAD requests remain usable
// handshake targets (the TLS stage already passed).
func (d *SNIDetector) classifyHTTP(ctx context.Context, host string, item *agentclient.SNIResultItem) {
	port := d.port
	if port == 0 {
		port = defaultSNIPort
	}
	timeout := d.effectiveTimeout()
	control := d.effectiveDialControl()
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialer := &net.Dialer{
					Timeout: timeout,
					Control: control,
				}
				conn, err := dialer.DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				tlsConn := tls.Client(conn, &tls.Config{
					ServerName:         host,
					NextProtos:         []string{"http/1.1"},
					InsecureSkipVerify: d.insecureTLS,
				})
				hsCtx, hsCancel := context.WithTimeout(ctx, timeout)
				err = tlsConn.HandshakeContext(hsCtx)
				hsCancel()
				if err != nil {
					_ = conn.Close()
					return nil, err
				}
				return tlsConn, nil
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+net.JoinHostPort(host, strconv.Itoa(port))+"/", nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", sniUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	item.HTTPStatus = resp.StatusCode
	item.CDN = classifySNICDN(resp.Header)

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if target, err := url.Parse(resp.Header.Get("Location")); err == nil && target.Host != "" {
			redirectHost := strings.ToLower(target.Hostname())
			if redirectHost != "" && redirectHost != host {
				item.RedirectHost = redirectHost
			}
		}
	}

	var notes []string
	if item.RedirectHost != "" {
		notes = append(notes, "redirects to "+item.RedirectHost)
	}
	if item.CDN == "CF" || item.CDN == "CloudFront" {
		notes = append(notes, "free public CDN ("+item.CDN+")")
	}
	if len(notes) > 0 {
		item.Notes = strings.Join(notes, "; ")
	}
}

func certCoversHost(certs []*x509.Certificate, host string) bool {
	if len(certs) == 0 {
		return false
	}
	return certs[0].VerifyHostname(host) == nil
}

func tlsVersionText(version uint16) string {
	switch version {
	case tls.VersionTLS10:
		return "TLSv1.0"
	case tls.VersionTLS11:
		return "TLSv1.1"
	case tls.VersionTLS12:
		return "TLSv1.2"
	case tls.VersionTLS13:
		return "TLSv1.3"
	default:
		return fmt.Sprintf("0x%04X", version)
	}
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// classifySNICDN fingerprints the CDN behind a host from response headers,
// following the runbook's no-free-CDN policy: CF/CloudFront mean the domain
// rides a free public CDN anyone can abuse, while Akamai/Fastly/EntCDN are
// paid enterprise tiers that stay acceptable.
func classifySNICDN(header http.Header) string {
	server := strings.ToLower(header.Get("Server"))
	via := strings.ToLower(header.Get("Via"))
	servedBy := strings.ToLower(header.Get("X-Served-By"))

	get := func(keys ...string) bool {
		for _, key := range keys {
			if header.Get(key) != "" {
				return true
			}
		}
		return false
	}
	contains := func(values ...string) bool {
		for _, value := range values {
			if strings.Contains(server, value) || strings.Contains(via, value) {
				return true
			}
		}
		return false
	}

	switch {
	case get("Cf-Ray", "Cf-Cache-Status") || contains("cloudflare"):
		return "CF"
	case get("X-Akamai-Transformed", "Akamai-GRN") || contains("akamai"):
		return "Akamai"
	case get("X-Fastly-Request-ID", "Fastly-Restarts") || contains("fastly") || strings.Contains(servedBy, "cache-"):
		return "Fastly"
	case get("X-Amz-Cf-Id", "X-Amz-Cf-Pop") || contains("cloudfront"):
		return "CloudFront"
	case get("X-Iinfo", "X-Sucuri-Id", "X-Azure-Ref", "X-Vercel-Id", "X-Nf-Request-Id", "X-Pantheon-Styx-Hostname"):
		return "EntCDN"
	default:
		return "Direct"
	}
}
