package agentruntime

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vps-node/internal/agentclient"
)

func startTLSTestServer(t *testing.T, handler http.HandlerFunc, alpn []string) (*httptest.Server, *SNIDetector) {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{NextProtos: alpn}
	srv.StartTLS()
	detector := &SNIDetector{port: portFromTestURL(t, srv.URL)}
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
	detector = &SNIDetector{port: portFromTestURL(t, deadURL)}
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
