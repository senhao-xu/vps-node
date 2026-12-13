package agentruntime

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"vps-node/internal/agentclient"
)

func allowAllDialControl(string, string, syscall.RawConn) error { return nil }

func startTLSTestServer(t *testing.T, handler http.HandlerFunc, alpn []string) (*httptest.Server, *SNIDetector) {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{NextProtos: alpn}
	srv.StartTLS()
	detector := &SNIDetector{
		port:        portFromTestURL(t, srv.URL),
		insecureTLS: true,
		dialControl: allowAllDialControl,
	}
	t.Cleanup(srv.Close)
	return srv, detector
}

func portFromTestURL(t *testing.T, raw string) int {
	t.Helper()
	mark := strings.LastIndex(raw, ":")
	if mark < 0 {
		t.Fatalf("test url without port: %s", raw)
	}
	port := 0
	for _, r := range raw[mark+1:] {
		if r < '0' || r > '9' {
			t.Fatalf("non-numeric port in test url: %s", raw)
		}
		port = port*10 + int(r-'0')
	}
	return port
}

func decodeSNIResults(t *testing.T, raw []agentclient.DetectionItem) map[string]agentclient.SNIResultItem {
	t.Helper()
	out := make(map[string]agentclient.SNIResultItem, len(raw))
	for _, item := range raw {
		var decoded agentclient.SNIResultItem
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatalf("decode sni item %s: %v", item, err)
		}
		out[decoded.Host] = decoded
	}
	return out
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	buf, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return buf
}

func TestSNIDetectorProbeGradesHosts(t *testing.T) {
	ctx := context.Background()

	srv, detector := startTLSTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, []string{"h2", "http/1.1"})
	items, err := detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item := decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusOK || item.TLSVersion != "TLSv1.3" || item.ALPN != "h2" || item.CDN != "Direct" || item.Notes != "" {
		t.Fatalf("clean host must grade ok: %+v", item)
	}
	if item.RTTMS < 0 {
		t.Fatalf("rtt must be recorded: %+v", item)
	}

	// Free public CDN headers downgrade to warn even on a clean handshake.
	srv, detector = startTLSTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cf-Ray", "8abc")
		w.WriteHeader(http.StatusOK)
	}, []string{"h2", "http/1.1"})
	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item = decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusWarn || item.CDN != "CF" || !strings.Contains(item.Notes, "CF") {
		t.Fatalf("CF host must warn: %+v", item)
	}

	// Cross-host redirects warn; same-host redirects stay ok.
	srv, detector = startTLSTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://other.example.com/en")
		w.WriteHeader(http.StatusMovedPermanently)
	}, []string{"h2", "http/1.1"})
	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item = decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusWarn || item.RedirectHost != "other.example.com" {
		t.Fatalf("cross-host redirect must warn: %+v", item)
	}

	srv, detector = startTLSTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/us/en/")
		w.WriteHeader(http.StatusMovedPermanently)
	}, []string{"h2", "http/1.1"})
	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item = decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusOK || item.RedirectHost != "" || item.HTTPStatus != 301 {
		t.Fatalf("same-host redirect must stay ok: %+v", item)
	}

	// Without h2 ALPN the host is unusable for REALITY.
	srv, detector = startTLSTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, []string{"http/1.1"})
	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item = decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusFail || !strings.Contains(item.Notes, "h2") {
		t.Fatalf("host without h2 must fail: %+v", item)
	}

	// A dead port fails cleanly.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	detector = &SNIDetector{port: portFromTestURL(t, deadURL), insecureTLS: true, dialControl: allowAllDialControl}
	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	item = decodeSNIResults(t, items)["127.0.0.1"]
	if item.Status != sniStatusFail || item.Notes == "" {
		t.Fatalf("dead host must fail with notes: %+v", item)
	}
	_ = srv
}

func TestSNIDetectorRunParams(t *testing.T) {
	detector := NewSNIDetector()
	ctx := context.Background()

	if _, err := detector.Run(ctx, mustJSON(t, sniRunParams{})); err == nil {
		t.Fatal("empty hosts must error")
	}
	if _, err := detector.Run(ctx, nil); err == nil {
		t.Fatal("missing params must error")
	}
	if _, err := detector.Run(ctx, mustJSON(t, "not-json")); err == nil {
		t.Fatal("malformed params must error")
	}

	hosts := make([]string, sniMaxHosts+5)
	for i := range hosts {
		hosts[i] = fmt.Sprintf("host%02d.example.com", i)
	}
	items, err := detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: hosts}))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != sniMaxHosts {
		t.Fatalf("host list must truncate to %d, got %d", sniMaxHosts, len(items))
	}

	items, err = detector.Run(ctx, mustJSON(t, sniRunParams{Hosts: []string{"WWW.Example.INVALID.", "", "www.example.invalid"}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("hosts must normalize, lowercase and dedupe, got %d items", len(items))
	}
	if decoded := decodeSNIResults(t, items); decoded["www.example.invalid"].Status != sniStatusFail {
		t.Fatalf("unroutable host must fail, got %+v", decoded["www.example.invalid"])
	}
}

func TestClassifySNICDN(t *testing.T) {
	cases := []struct {
		name   string
		header http.Header
		want   string
	}{
		{"direct", http.Header{}, "Direct"},
		{"cf-ray", http.Header{"Cf-Ray": []string{"8x"}}, "CF"},
		{"cf-server", http.Header{"Server": []string{"cloudflare"}}, "CF"},
		{"akamai", http.Header{"X-Akamai-Transformed": []string{"0 - 0"}}, "Akamai"},
		{"akamai-grn", http.Header{"Akamai-Grn": []string{"0.abc"}}, "Akamai"},
		{"fastly", http.Header{"X-Fastly-Request-Id": []string{"x"}}, "Fastly"},
		{"fastly-served", http.Header{"X-Served-By": []string{"cache-hhn"}}, "Fastly"},
		{"cloudfront", http.Header{"X-Amz-Cf-Id": []string{"x"}}, "CloudFront"},
		{"imperva", http.Header{"X-Iinfo": []string{"x"}}, "EntCDN"},
		{"azure", http.Header{"X-Azure-Ref": []string{"x"}}, "EntCDN"},
		{"vercel", http.Header{"X-Vercel-Id": []string{"x"}}, "EntCDN"},
	}
	for _, tc := range cases {
		if got := classifySNICDN(tc.header); got != tc.want {
			t.Fatalf("%s: got %s want %s", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeSNIHosts(t *testing.T) {
	got := normalizeSNIHosts([]string{"WWW.Example.COM.", "", "www.example.com", "  www.kernel.org  ", "www.example.com."})
	want := []string{"www.example.com", "www.kernel.org"}
	if len(got) != len(want) {
		t.Fatalf("normalize: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("normalize: got %v want %v", got, want)
		}
	}
}

func TestSNIDetectorRejectPrivateIPControl(t *testing.T) {
	blocked := []string{
		"127.0.0.1:443",
		"[::1]:443",
		"10.0.0.1:443",
		"172.16.0.1:443",
		"192.168.1.1:443",
		"[fc00::1]:443",
		"[fd12:3456::1]:443",
		"169.254.169.254:80",
		"[fe80::1]:443",
		"100.64.0.1:443",
		"224.0.0.1:443",
		"[ff02::1]:443",
		"0.0.0.0:443",
		"[::]:443",
		"[::ffff:127.0.0.1]:443",
		"[::ffff:169.254.169.254]:80",
	}
	for _, addr := range blocked {
		if err := rejectPrivateIPControl("tcp", addr, nil); err == nil {
			t.Fatalf("expected %s to be rejected", addr)
		}
	}
	allowed := []string{
		"1.1.1.1:443",
		"8.8.8.8:443",
		"[2606:4700:4700::1111]:443",
	}
	for _, addr := range allowed {
		if err := rejectPrivateIPControl("tcp", addr, nil); err != nil {
			t.Fatalf("expected public %s to be allowed, got %v", addr, err)
		}
	}
}

func TestSNIDetectorHardeningProductionDefaults(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	srv.StartTLS()
	defer srv.Close()
	port := portFromTestURL(t, srv.URL)

	// 1. Default dialControl refuses loopback targets.
	prod := NewSNIDetector()
	prod.port = port
	items, err := prod.Run(context.Background(), mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	got := decodeSNIResults(t, items)["127.0.0.1"]
	if got.Status != sniStatusFail || got.Notes != "dial failed" {
		t.Fatalf("default SNIDetector must reject loopback dial, got %+v", got)
	}

	// 2. Even when loopback dialing is permitted, production TLS verification
	// (insecureTLS=false) rejects self-signed certificates.
	verifyTLS := NewSNIDetector()
	verifyTLS.port = port
	verifyTLS.dialControl = allowAllDialControl
	items, err = verifyTLS.Run(context.Background(), mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	if err != nil {
		t.Fatal(err)
	}
	got = decodeSNIResults(t, items)["127.0.0.1"]
	if got.Status != sniStatusFail || got.Notes != "tls handshake failed" {
		t.Fatalf("default SNIDetector must verify TLS certs and reject self-signed, got %+v", got)
	}

	// 3. Invalid host syntax fails cleanly without dialing.
	for _, bad := range []string{"example.com/path", "bad@host.com", "host with space", "-bad.example.com"} {
		items, err = prod.Run(context.Background(), mustJSON(t, sniRunParams{Hosts: []string{bad}}))
		if err != nil {
			t.Fatal(err)
		}
		res := decodeSNIResults(t, items)[strings.ToLower(bad)]
		if res.Status != sniStatusFail || res.Notes != "invalid host" {
			t.Fatalf("invalid host %q must fail as invalid host, got %+v", bad, res)
		}
	}

	// 4. Stalled TLS handshake is bounded by dialTimeout.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	stallDone := make(chan struct{})
	go func() {
		defer close(stallDone)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(2 * time.Second)
	}()
	stallDetector := &SNIDetector{
		port:        ln.Addr().(*net.TCPAddr).Port,
		dialTimeout: 100 * time.Millisecond,
		insecureTLS: true,
		dialControl: allowAllDialControl,
	}
	start := time.Now()
	items, err = stallDetector.Run(context.Background(), mustJSON(t, sniRunParams{Hosts: []string{"127.0.0.1"}}))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	got = decodeSNIResults(t, items)["127.0.0.1"]
	if got.Status != sniStatusFail || got.Notes != "tls handshake failed" {
		t.Fatalf("stalled TLS handshake must fail, got %+v", got)
	}
	if elapsed > time.Second {
		t.Fatalf("stalled TLS handshake took %v, expected bounded by 100ms timeout", elapsed)
	}
}
