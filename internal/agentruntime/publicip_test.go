package agentruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// withIPv6Route pins whether the provider sees an IPv6 route, so the IPv6
// lookup is testable whatever the test machine's own connectivity is. It also
// lets tests point url6 at an IPv4 httptest.Server (127.0.0.1).
func withIPv6Route(p *PublicIPProvider, hasRoute bool) *PublicIPProvider {
	p.hasIPv6Route = func() bool { return hasRoute }
	p.client6 = &http.Client{Timeout: publicIPFetchTimeout}
	return p
}

func TestPublicIPProviderFetchesAndCaches(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("203.0.113.7\n"))
	}))
	t.Cleanup(srv.Close)

	p := NewPublicIPProvider("", "", srv.URL, "")
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if got := p.Get(ctx); got != "203.0.113.7" {
			t.Fatalf("Get()=%q want 203.0.113.7", got)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("expected single fetch within TTL, got %d", hits.Load())
	}
}

func TestPublicIPProviderStaleKeptOnFailure(t *testing.T) {
	var ok atomic.Bool
	ok.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("198.51.100.4"))
	}))
	t.Cleanup(srv.Close)

	p := NewPublicIPProvider("", "", srv.URL, "")
	ctx := context.Background()
	if got := p.Get(ctx); got != "198.51.100.4" {
		t.Fatalf("Get()=%q", got)
	}
	p.mu.Lock()
	p.v4.fetchedAt = time.Now().Add(-2 * publicIPCacheTTL)
	p.mu.Unlock()
	ok.Store(false)
	if got := p.Get(ctx); got != "198.51.100.4" {
		t.Fatalf("stale cache must survive fetch failure, got %q", got)
	}
}

func TestPublicIPProviderStaticSkipsNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("static ip must not trigger requests")
	}))
	t.Cleanup(srv.Close)

	p := NewPublicIPProvider("203.0.113.9", "", srv.URL, "")
	if got := p.Get(context.Background()); got != "203.0.113.9" {
		t.Fatalf("Get()=%q", got)
	}
}

func TestPublicIPv6Provider(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("2001:db8::7\n"))
	}))
	t.Cleanup(srv.Close)

	p := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	ctx := context.Background()
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || got.ProbeFailed {
		t.Fatalf("Get6()=%+v want confirmed address", got)
	}
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || hits.Load() != 1 {
		t.Fatalf("Get6()=%+v hits=%d want cached", got, hits.Load())
	}

	p.mu.Lock()
	p.v6.fetchedAt = time.Now().Add(-2 * publicIPCacheTTL)
	p.mu.Unlock()
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || hits.Load() != 2 {
		t.Fatalf("Get6()=%+v hits=%d want refetch after TTL", got, hits.Load())
	}
}

func TestPublicIPv6StaticSkipsNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("static ipv6 must not trigger requests")
	}))
	t.Cleanup(srv.Close)

	// A static override answers even on a host without an IPv6 route.
	p := withIPv6Route(NewPublicIPProvider("", "2001:db8::9", "", srv.URL), false)
	if got := p.Get6(context.Background()); got.Address != "2001:db8::9" || got.ProbeFailed {
		t.Fatalf("Get6()=%+v", got)
	}
}

func TestPublicIPv6NoRouteIsDefinitive(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("2001:db8::7"))
	}))
	t.Cleanup(srv.Close)

	p := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	ctx := context.Background()
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || got.ProbeFailed {
		t.Fatalf("Get6()=%+v want confirmed address", got)
	}

	// Losing the route is a definitive "no IPv6": the cached address goes away
	// and no probe is spent on it.
	withIPv6Route(p, false)
	if got := p.Get6(ctx); got != (PublicIPResult{}) {
		t.Fatalf("Get6()=%+v want a plain empty result without a route", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("no route must skip the probe, got %d requests", hits.Load())
	}
}

func TestPublicIPv6ProbeFailureIsInconclusive(t *testing.T) {
	var ok atomic.Bool
	ok.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok.Load() {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		_, _ = w.Write([]byte("2001:db8::7"))
	}))
	t.Cleanup(srv.Close)

	p := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	ctx := context.Background()
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || got.ProbeFailed {
		t.Fatalf("Get6()=%+v want confirmed address", got)
	}

	// A failed probe keeps serving the last confirmed address, flagged as
	// unconfirmed: it is neither a new address nor "no IPv6".
	p.mu.Lock()
	p.v6.fetchedAt = time.Now().Add(-2 * publicIPCacheTTL)
	p.mu.Unlock()
	ok.Store(false)
	if got := p.Get6(ctx); got.Address != "2001:db8::7" || !got.ProbeFailed {
		t.Fatalf("Get6()=%+v want stale address flagged as probe-failed", got)
	}

	// Right after a restart there is no confirmed address to serve; that is
	// still inconclusive, never a definitive "no IPv6".
	fresh := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	if got := fresh.Get6(ctx); got.Address != "" || !got.ProbeFailed {
		t.Fatalf("Get6()=%+v want an empty address flagged as probe-failed", got)
	}
}

func TestPublicIPv6RejectsV4EndpointResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203.0.113.7"))
	}))
	t.Cleanup(srv.Close)

	p := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	if got := p.Get6(context.Background()); got.Address != "" || !got.ProbeFailed {
		t.Fatalf("Get6()=%+v want an unusable answer to count as a failed probe", got)
	}
}

func TestNormalizePublicIP(t *testing.T) {
	cases := map[string]struct {
		raw    string
		wantV6 bool
		want   string
	}{
		"v4 accepted":        {"203.0.113.7\n", false, "203.0.113.7"},
		"v4 trimmed":         {" 198.51.100.4 ", false, "198.51.100.4"},
		"v4 rejected for v6": {"203.0.113.7", true, ""},
		"v6 accepted":        {"2001:db8::1", true, "2001:db8::1"},
		"v6 rejected for v4": {"2001:db8::1", false, ""},
		"private v4":         {"10.0.0.1", false, ""},
		"loopback":           {"127.0.0.1", false, ""},
		"link local":         {"169.254.1.1", false, ""},
		"unspecified":        {"0.0.0.0", false, ""},
		"not an ip":          {"not-an-ip", false, ""},
		"empty":              {"", false, ""},
		"trailing junk":      {"2001:db8::1 extra", true, ""},
		"v4 mapped loopback": {"::ffff:127.0.0.1", true, ""},
		"v4 mapped private":  {"::ffff:10.0.0.1", true, ""},
		"cgnat v4":           {"100.64.0.1", false, ""},
	}
	for name, tc := range cases {
		if got := normalizePublicIP(tc.raw, tc.wantV6); got != tc.want {
			t.Fatalf("%s: normalizePublicIP(%q,%v)=%q want %q", name, tc.raw, tc.wantV6, got, tc.want)
		}
	}
}

func TestPublicIPProviderNegativeCachesFailures(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	p := withIPv6Route(NewPublicIPProvider("", "", "", srv.URL), true)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if got := p.Get6(ctx); got.Address != "" || !got.ProbeFailed {
			t.Fatalf("Get6()=%+v want an empty probe-failed result", got)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("expected single failed attempt within negative cache TTL, got %d", hits.Load())
	}
}

func TestPublicIPProviderUsesSeparateV4AndV6Clients(t *testing.T) {
	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203.0.113.4"))
	}))
	t.Cleanup(v4Srv.Close)

	// NewPublicIPProvider configures distinct tcp4 and tcp6 clients.
	p := NewPublicIPProvider("", "", v4Srv.URL, v4Srv.URL)
	p.hasIPv6Route = func() bool { return true }
	if p.client4 == nil || p.client6 == nil || p.client4 == p.client6 {
		t.Fatal("expected distinct client4 and client6 HTTP clients")
	}
	// client4 connects over IPv4 to the 127.0.0.1 httptest server.
	if got := p.Get(context.Background()); got != "203.0.113.4" {
		t.Fatalf("Get() via client4 = %q, want 203.0.113.4", got)
	}
	// client6 dials with tcp6, so pointing it at an IPv4-only 127.0.0.1 server
	// fails to dial (proving tcp6 isolation on dual-stack configs).
	if got := p.Get6(context.Background()); got.Address != "" || !got.ProbeFailed {
		t.Fatalf("client6 forcing tcp6 must not dial IPv4 literal, got %+v", got)
	}

	// Verify fetch routes wantV6=false to client4 and wantV6=true to client6
	// when both point at the same custom dual-stack URL.
	var v4Hits, v6Hits atomic.Int32
	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v6Hits.Add(1)
		_, _ = w.Write([]byte("2001:db8::6"))
	}))
	t.Cleanup(v6Srv.Close)
	v4Srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v4Hits.Add(1)
		_, _ = w.Write([]byte("198.51.100.4"))
	}))
	t.Cleanup(v4Srv2.Close)

	dual := NewPublicIPProvider("", "", "http://dual.example.test/ip", "http://dual.example.test/ip")
	dual.hasIPv6Route = func() bool { return true }
	dual.client4 = &http.Client{Transport: rewriteHostTransport{target: v4Srv2.URL}}
	dual.client6 = &http.Client{Transport: rewriteHostTransport{target: v6Srv.URL}}

	if got := dual.Get(context.Background()); got != "198.51.100.4" {
		t.Fatalf("dual Get() = %q, want 198.51.100.4", got)
	}
	if got := dual.Get6(context.Background()); got.Address != "2001:db8::6" || got.ProbeFailed {
		t.Fatalf("dual Get6() = %+v, want 2001:db8::6", got)
	}
	if v4Hits.Load() != 1 || v6Hits.Load() != 1 {
		t.Fatalf("expected 1 hit each on client4 and client6, got v4=%d v6=%d", v4Hits.Load(), v6Hits.Load())
	}
}

type rewriteHostTransport struct {
	target string
}

func (r rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	parsed, err := http.NewRequestWithContext(req.Context(), req.Method, r.target, nil)
	if err != nil {
		return nil, err
	}
	cloned.URL = parsed.URL
	cloned.Host = parsed.Host
	return http.DefaultTransport.RoundTrip(cloned)
}
