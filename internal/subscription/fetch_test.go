package subscription

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestFetchSubscription(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		body, err := FetchSubscription(context.Background(), srv.URL, "", false)
		if err != nil || body != "ss://payload" {
			t.Fatalf("fetch: %q %v", body, err)
		}
	})

	t.Run("rejects non http schemes", func(t *testing.T) {
		for _, raw := range []string{"ftp://example.com/x", "file:///etc/passwd", "example.com/x", "http://"} {
			if _, err := FetchSubscription(context.Background(), raw, "", false); err == nil {
				t.Fatalf("expected error for %q", raw)
			}
		}
	})

	t.Run("rejects non-2xx", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err == nil {
			t.Fatal("expected error for 502 upstream")
		}
	})

	t.Run("caps response size", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("a", MaxFetchBytes+1)))
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err == nil {
			t.Fatal("expected error for oversized response")
		}
	})

	t.Run("bounds redirects", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Endless redirect loop onto itself.
			http.Redirect(w, r, srv.URL+"/next", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err == nil {
			t.Fatal("expected error for redirect loop")
		}
	})

	t.Run("honors context cancellation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := FetchSubscription(ctx, srv.URL, "", false); err == nil {
			t.Fatal("expected error for cancelled context")
		}
	})

	t.Run("sends configured user agent", func(t *testing.T) {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.UserAgent()
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "Mihomo/1.18.0", false); err != nil {
			t.Fatalf("fetch: %v", err)
		}
		if got != "Mihomo/1.18.0" {
			t.Fatalf("upstream received user agent %q", got)
		}
	})

	t.Run("falls back to the default user agent", func(t *testing.T) {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.UserAgent()
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err != nil {
			t.Fatalf("fetch: %v", err)
		}
		if got != DefaultUserAgent {
			t.Fatalf("upstream received user agent %q, want %q", got, DefaultUserAgent)
		}
	})

	t.Run("insecure skip verify allows a self-signed upstream", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err == nil {
			t.Fatal("expected a certificate verification error without insecure skip verify")
		}
		body, err := FetchSubscription(context.Background(), srv.URL, "", true)
		if err != nil || body != "ss://payload" {
			t.Fatalf("insecure fetch: %q %v", body, err)
		}
	})

	t.Run("redacts secret query and path from transport errors", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := FetchSubscription(ctx, "https://user:pass@sub.example.com/secret-path?token=super-secret-token", "", false)
		if err == nil {
			t.Fatal("expected error for cancelled context")
		}
		for _, secret := range []string{"super-secret-token", "secret-path", "user:pass"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("fetch error leaked %q: %v", secret, err)
			}
		}
	})

	t.Run("redacts nested redirect transport errors", func(t *testing.T) {
		// The first hop redirects to a token-carrying URL that then fails to
		// connect, so the transport error nests *url.Error values (one per hop).
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://user:pass@127.0.0.1:1/secret-path?token=super-secret-token", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		_, err := FetchSubscription(context.Background(), srv.URL+"/entry?token=entry-secret", "", false)
		if err == nil {
			t.Fatal("expected redirect error")
		}
		for _, secret := range []string{"super-secret-token", "secret-path", "user:pass"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("redirect error leaked %q: %v", secret, err)
			}
		}
	})

	t.Run("redacts url parse errors", func(t *testing.T) {
		_, err := FetchSubscription(context.Background(), "https://user:pass@sub.example.com/secret\x7f path?token=super-secret-token", "", false)
		if err == nil {
			t.Fatal("expected parse error")
		}
		for _, secret := range []string{"super-secret-token", "secret-path", "user:pass"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("parse error leaked %q: %v", secret, err)
			}
		}
	})

	t.Run("rejects an empty upstream body", func(t *testing.T) {
		for _, payload := range []string{"", "   \n\t "} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(payload))
			}))
			t.Cleanup(srv.Close)
			if _, err := FetchSubscription(context.Background(), srv.URL, "", false); err == nil {
				t.Fatalf("expected empty/blank body %q to be a fetch error", payload)
			}
		}
	})

	t.Run("captures subscription userinfo header", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("subscription-userinfo", "upload=11; download=22; total=333; expire=1798761600")
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		res, err := FetchSubscriptionWithMeta(context.Background(), srv.URL, "", false)
		if err != nil || res.Content != "ss://payload" {
			t.Fatalf("fetch with meta: %+v %v", res, err)
		}
		if res.Userinfo == nil || res.Userinfo.Upload != 11 || res.Userinfo.Download != 22 || res.Userinfo.Total != 333 || res.Userinfo.Expire == nil || *res.Userinfo.Expire != 1798761600 {
			t.Fatalf("unexpected userinfo: %+v", res.Userinfo)
		}
	})

	t.Run("missing userinfo header returns nil metadata", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ss://payload"))
		}))
		t.Cleanup(srv.Close)
		res, err := FetchSubscriptionWithMeta(context.Background(), srv.URL, "", false)
		if err != nil || res.Userinfo != nil {
			t.Fatalf("expected nil userinfo, got %+v %v", res.Userinfo, err)
		}
	})

	t.Run("blocks cloud metadata and special IPs", func(t *testing.T) {
		for _, target := range []string{
			"http://169.254.169.254/latest/meta-data/",
			"http://[::ffff:169.254.169.254]/latest/meta-data/",
			"http://[fe80::1]/",
			"http://0.0.0.0/",
			"http://[::]/",
			"http://224.0.0.1/",
		} {
			_, err := FetchSubscription(context.Background(), target, "", false)
			if !errors.Is(err, errBlockedIP) {
				t.Fatalf("expected errBlockedIP for %q, got %v", target, err)
			}
		}
	})

	t.Run("rejects https to http redirect downgrade", func(t *testing.T) {
		plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ss://downgraded"))
		}))
		t.Cleanup(plainSrv.Close)

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainSrv.URL+"/sub", http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		_, err := FetchSubscription(context.Background(), tlsSrv.URL, "", true)
		if !errors.Is(err, errRedirectDowngrade) {
			t.Fatalf("expected errRedirectDowngrade, got %v", err)
		}
	})

	t.Run("rejects redirect from public host to loopback private or metadata IPs", func(t *testing.T) {
		secretSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ss://internal-secret"))
		}))
		t.Cleanup(secretSrv.Close)

		var redirectTarget string
		publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, redirectTarget, http.StatusFound)
		}))
		t.Cleanup(publicSrv.Close)

		publicAddr := publicSrv.Listener.Addr().String()
		publicPort := strings.Split(publicAddr, ":")[1]

		lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "public.example.test":
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			case "public2.example.test":
				return []netip.Addr{netip.MustParseAddr("93.184.216.35")}, nil
			case "private.example.test":
				return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
			case "cgnat.example.test":
				return []netip.Addr{netip.MustParseAddr("100.64.0.5")}, nil
			case "ula.example.test":
				return []netip.Addr{netip.MustParseAddr("fd00::1")}, nil
			case "metadata.example.test":
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			default:
				return nil, fmt.Errorf("unexpected host %q", host)
			}
		}
		rawDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var d net.Dialer
			switch host {
			case "93.184.216.34":
				return d.DialContext(ctx, network, publicAddr)
			case "93.184.216.35":
				return d.DialContext(ctx, network, secretSrv.Listener.Addr().String())
			default:
				return d.DialContext(ctx, network, addr)
			}
		}

		client := newFetchClientWithDialer(false, lookup, rawDial)
		for _, tc := range []struct {
			name    string
			target  string
			wantErr error
		}{
			{"loopback literal", secretSrv.URL + "/internal", errRedirectToPrivateIP},
			{"rfc1918 host", "http://private.example.test/internal", errRedirectToPrivateIP},
			{"cgnat host", "http://cgnat.example.test/internal", errRedirectToPrivateIP},
			{"ula host", "http://ula.example.test/internal", errRedirectToPrivateIP},
			{"metadata literal", "http://169.254.169.254/latest/meta-data/", errBlockedIP},
			{"metadata host", "http://metadata.example.test/latest/meta-data/", errBlockedIP},
		} {
			t.Run(tc.name, func(t *testing.T) {
				redirectTarget = tc.target
				_, err := fetchSubscriptionWithClient(context.Background(), client, "http://public.example.test:"+publicPort+"/sub", "")
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("redirect to %s: got err=%v, want %v", tc.target, err, tc.wantErr)
				}
			})
		}

		// Redirect from one public host to another public host succeeds.
		redirectTarget = "http://public2.example.test/ok"
		res, err := fetchSubscriptionWithClient(context.Background(), client, "http://public.example.test:"+publicPort+"/sub", "")
		if err != nil || res.Content != "ss://internal-secret" {
			t.Fatalf("public-to-public redirect must succeed: %+v %v", res, err)
		}
	})
}

func TestNormalizeFetchedContent(t *testing.T) {
	ssLink := "ss://aes-128-gcm:secret@1.2.3.4:8388#node-a"

	t.Run("clash yaml", func(t *testing.T) {
		content := "mixed-port: 7890\nproxies:\n  - {name: up-a, type: ss, server: a.example.com, port: 443, cipher: aes-128-gcm, password: x}\n  - {name: up-b, type: trojan, server: b.example.com, port: 443, password: y}\nproxy-groups: []\n"
		links, proxies := NormalizeFetchedContent(content)
		if len(links) != 0 || len(proxies) != 2 {
			t.Fatalf("clash yaml: links=%v proxies=%v", links, proxies)
		}
		if proxies[0]["name"] != "up-a" || proxies[1]["type"] != "trojan" {
			t.Fatalf("proxies: %v", proxies)
		}
	})

	t.Run("clash yaml with malformed proxy falls back to links", func(t *testing.T) {
		content := "proxies:\n  - {name: ''}\n"
		links, proxies := NormalizeFetchedContent(content)
		if proxies != nil {
			t.Fatalf("malformed proxies must not be accepted: %v", proxies)
		}
		if len(links) != 0 {
			t.Fatalf("no share links in a yaml document: %v", links)
		}
	})

	t.Run("clash yaml skips bad entries and keeps good ones", func(t *testing.T) {
		content := "proxies:\n" +
			"  - {name: '', type: ss, server: a.example.com, port: 443, cipher: aes-128-gcm, password: x}\n" +
			"  - {name: no-server, type: ss, port: 443}\n" +
			"  - {name: no-type, server: a.example.com, port: 443}\n" +
			"  - 42\n" +
			"  - {name: up-a, type: ss, server: a.example.com, port: 443, cipher: aes-128-gcm, password: x}\n" +
			"  - {name: up-b, type: trojan, server: b.example.com, port: 443, password: y}\n"
		links, proxies := NormalizeFetchedContent(content)
		if len(links) != 0 || len(proxies) != 2 {
			t.Fatalf("mixed proxies: links=%v proxies=%v", links, proxies)
		}
		if proxies[0]["name"] != "up-a" || proxies[1]["name"] != "up-b" {
			t.Fatalf("good entries must be kept in order: %v", proxies)
		}
	})

	t.Run("base64 share links", func(t *testing.T) {
		content := base64.StdEncoding.EncodeToString([]byte(ssLink + "\nvless://uuid@b.example.com:443?security=none#node-b\n"))
		links, proxies := NormalizeFetchedContent(content)
		if len(proxies) != 0 || len(links) != 2 || links[0] != ssLink {
			t.Fatalf("base64: links=%v proxies=%v", links, proxies)
		}
	})

	t.Run("plain share links", func(t *testing.T) {
		content := "\n" + ssLink + "\n\nnot-a-link\n"
		links, _ := NormalizeFetchedContent(content)
		if len(links) != 1 || links[0] != ssLink {
			t.Fatalf("plain: %v", links)
		}
	})

	t.Run("empty", func(t *testing.T) {
		links, proxies := NormalizeFetchedContent("  \n")
		if links != nil || proxies != nil {
			t.Fatalf("empty: %v %v", links, proxies)
		}
	})
}

func TestSplitLinkLinesKeepsUnparseable(t *testing.T) {
	lines := SplitLinkLines("\nss://a@b:1#x\n\n garbage line \nvless://u@h:443#y\n")
	if len(lines) != 3 || lines[1] != "garbage line" {
		t.Fatalf("SplitLinkLines must keep every non-empty line verbatim: %v", lines)
	}
}

func ExampleNormalizeFetchedContent() {
	links, _ := NormalizeFetchedContent(base64.StdEncoding.EncodeToString([]byte("ss://m:p@a.example.com:443#n")))
	fmt.Println(links)
	// Output: [ss://m:p@a.example.com:443#n]
}

func TestFetchSSRFHardening(t *testing.T) {
	for _, blocked := range []string{
		"fd00:ec2::254",
		"100.100.100.200",
		"64:ff9b::169.254.169.254",
		"64:ff9b:1::10.0.0.1",
	} {
		addr := netip.MustParseAddr(blocked)
		if !isAlwaysBlockedIP(addr) {
			t.Fatalf("expected %s to be always blocked", blocked)
		}
	}

	// Mixed public+private DNS response must be rejected on hop 0 so an
	// attacker cannot defeat the redirect guard or fall back to loopback.
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "dual.example.com" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, fmt.Errorf("unexpected host %s", host)
	}
	client := newFetchClientWithDialer(false, lookup, func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dial must not run on mixed public+private DNS response")
		return nil, nil
	})
	if _, err := fetchSubscriptionWithClient(t.Context(), client, "https://dual.example.com/sub", ""); !errors.Is(err, errRedirectToPrivateIP) {
		t.Fatalf("expected errRedirectToPrivateIP, got %v", err)
	}
}
