package subscription

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func entryKeyOf(t *testing.T, appKey []byte, proxy map[string]any) string {
	t.Helper()
	key, err := EntryKey(appKey, proxy)
	if err != nil {
		t.Fatalf("entry key: %v", err)
	}
	return key
}

func TestRenderProxyShareLinkRoundTrip(t *testing.T) {
	appKey := make([]byte, 32)
	vmessPayload, err := json.Marshal(map[string]any{
		"ps": "vm-jp", "add": "vm.example.com", "port": 10086, "id": "11111111-2222-3333-4444-555555555555",
		"aid": 0, "scy": "auto", "net": "ws", "host": "ws.example.com", "path": "/wspath",
		"tls": "tls", "sni": "sni.example.com", "fp": "chrome",
	})
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"ss":          "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:se:cret")) + "@ext.example.com:8388#ext-ss",
		"vmess":       "vmess://" + base64.StdEncoding.EncodeToString(vmessPayload),
		"vless":       "vless://uuid-1@v.example.com:443?security=reality&encryption=none&flow=xtls-rprx-vision&sni=www.example.com&pbk=PBK&sid=09ab&type=tcp&fp=chrome#vless-reality",
		"vless-ws":    "vless://uuid-2@v2.example.com:443?security=tls&sni=sni.example.com&type=ws&path=%2Fpath&host=ws.example.com#vless-ws",
		"vless-plain": "vless://uuid-3@v3.example.com:80?type=tcp&security=none#vless-plain",
		"trojan":      "trojan://t%3Apass%40x@t.example.com:443?sni=t.example.com&type=grpc&serviceName=grpc-svc&fp=chrome&allowInsecure=1#trojan-grpc",
		"hysteria2":   "hysteria2://hy-pass@h.example.com:443?sni=h.example.com&insecure=1&obfs=salamander&obfs-password=ob&p&mport=20000-50000#hy2",
		"hy2-pinned":  "hysteria2://hy-pass@h.example.com:443?insecure=1&sni=h.example.com&pinSHA256=AA:BB:CC:DD:EE:FF#hy2-pin",
		"anytls":      "anytls://at-pass@a.example.com:443?sni=a.example.com&insecure=1#anytls",
		"socks5":      "socks://" + base64.RawURLEncoding.EncodeToString([]byte("user:pass")) + "@s.example.com:1080#socks",
		"socks-anon":  "socks://anon.example.com:1080#socks-anon",
		"http":        "http://u%40ser:p%3Ass@http.example.com:8080#http-plain",
		"https":       "https://u%40ser:p%3Ass@https.example.com:8443?sni=https.example.com&allowInsecure=1#http-tls",
	}
	for label, link := range links {
		t.Run(label, func(t *testing.T) {
			first, err := ParseShareURI(link)
			if err != nil {
				t.Fatalf("parse original: %v", err)
			}
			rendered, err := RenderProxyShareLink(first)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			second, err := ParseShareURI(rendered)
			if err != nil {
				t.Fatalf("re-parse %q: %v", rendered, err)
			}
			if entryKeyOf(t, appKey, first) != entryKeyOf(t, appKey, second) {
				t.Fatalf("round trip changed connection params:\nfirst  %#v\nsecond %#v", first, second)
			}
			if first["name"] != second["name"] {
				t.Fatalf("round trip changed name: %v -> %v", first["name"], second["name"])
			}
			again, err := RenderProxyShareLink(second)
			if err != nil {
				t.Fatalf("re-render: %v", err)
			}
			if again != rendered {
				t.Fatalf("rendering is not canonical:\nfirst  %q\nsecond %q", rendered, again)
			}
		})
	}
}

// Handcrafted upstream proxies mirror what extractClashProxies lifts out of a
// Clash YAML subscription: arbitrary key order plus client-only fields (udp)
// the share-link form does not carry.
func TestRenderProxyShareLinkFromClashMapping(t *testing.T) {
	cases := []struct {
		name     string
		proxy    map[string]any
		contains []string
		check    func(t *testing.T, parsed map[string]any)
	}{
		{
			name:     "vless ws numeric short id",
			proxy:    map[string]any{"name": "jp-1", "type": "vless", "server": "v.example.com", "port": 443, "uuid": "u1", "tls": true, "servername": "www.example.com", "network": "tcp", "reality-opts": map[string]any{"public-key": "PBK", "short-id": 0}, "client-fingerprint": "chrome", "udp": true},
			contains: []string{"vless://u1@v.example.com:443?", "security=reality", "pbk=PBK", "sid=0", "sni=www.example.com", "fp=chrome"},
			check: func(t *testing.T, parsed map[string]any) {
				reality := parsed["reality-opts"].(map[string]any)
				if reality["short-id"] != "0" {
					t.Fatalf("numeric short-id must render as its decimal string: %v", reality)
				}
			},
		},
		{
			name:     "ss 2022 password kept verbatim",
			proxy:    map[string]any{"name": "hk-ss", "type": "ss", "server": "ss.example.com", "port": 8388, "cipher": "2022-blake3-aes-128-gcm", "password": "abc123:def", "udp": true},
			contains: []string{"ss://", "@ss.example.com:8388#hk-ss"},
			check: func(t *testing.T, parsed map[string]any) {
				if parsed["cipher"] != "2022-blake3-aes-128-gcm" || parsed["password"] != "abc123:def" {
					t.Fatalf("ss credentials changed: %v", parsed)
				}
			},
		},
		{
			name:     "trojan ws",
			proxy:    map[string]any{"name": "tw", "type": "trojan", "server": "t.example.com", "port": 443, "password": "pw", "sni": "t.example.com", "network": "ws", "ws-opts": map[string]any{"path": "/tr", "headers": map[string]any{"Host": "h.example.com"}}, "skip-cert-verify": true},
			contains: []string{"trojan://pw@t.example.com:443?", "sni=t.example.com", "type=ws", "path=%2Ftr", "host=h.example.com", "allowInsecure=1"},
			check: func(t *testing.T, parsed map[string]any) {
				ws := parsed["ws-opts"].(map[string]any)
				if ws["path"] != "/tr" || ws["headers"].(map[string]any)["Host"] != "h.example.com" {
					t.Fatalf("ws transport lost: %v", ws)
				}
			},
		},
		{
			// Upstream Clash subscriptions carry httpupgrade as ws + the
			// v2ray-http-upgrade flag; it must survive the link round trip so
			// the entry is not dropped from general subscriptions.
			name:     "vmess httpupgrade",
			proxy:    map[string]any{"name": "vh", "type": "vmess", "server": "v.example.com", "port": 443, "uuid": "u1", "alterId": 0, "cipher": "auto", "tls": true, "servername": "v.example.com", "network": "ws", "ws-opts": map[string]any{"path": "/hu", "v2ray-http-upgrade": true, "headers": map[string]any{"Host": "h.example.com"}}},
			contains: []string{"vmess://"},
			check: func(t *testing.T, parsed map[string]any) {
				ws := parsed["ws-opts"].(map[string]any)
				if parsed["network"] != "ws" || ws["v2ray-http-upgrade"] != true || ws["path"] != "/hu" || ws["headers"].(map[string]any)["Host"] != "h.example.com" {
					t.Fatalf("httpupgrade transport lost: %v", parsed)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link, err := RenderProxyShareLink(tc.proxy)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			for _, want := range tc.contains {
				if !strings.Contains(link, want) {
					t.Fatalf("link %q must contain %q", link, want)
				}
			}
			parsed, err := ParseShareURI(link)
			if err != nil {
				t.Fatalf("re-parse %q: %v", link, err)
			}
			tc.check(t, parsed)
		})
	}
}

func TestRenderProxyShareLinkRejectsUnusableProxies(t *testing.T) {
	cases := []struct {
		name  string
		proxy map[string]any
	}{
		{"unknown type", map[string]any{"name": "s", "type": "snell", "server": "s.example.com", "port": 6160, "psk": "p"}},
		{"missing type", map[string]any{"name": "s", "server": "s.example.com", "port": 1}},
		{"missing server", map[string]any{"name": "s", "type": "ss", "port": 1}},
		{"missing port", map[string]any{"name": "s", "type": "ss", "server": "s.example.com"}},
		{"bad port", map[string]any{"name": "s", "type": "ss", "server": "s.example.com", "port": 0}},
		{"ss missing cipher", map[string]any{"name": "s", "type": "ss", "server": "s.example.com", "port": 1, "password": "p"}},
		{"vless missing uuid", map[string]any{"name": "s", "type": "vless", "server": "s.example.com", "port": 1}},
		{"vmess bad network", map[string]any{"name": "s", "type": "vmess", "server": "s.example.com", "port": 1, "uuid": "u", "network": "kcp"}},
		{"trojan missing password", map[string]any{"name": "s", "type": "trojan", "server": "s.example.com", "port": 1}},
		{"hysteria2 missing password", map[string]any{"name": "s", "type": "hysteria2", "server": "s.example.com", "port": 1}},
		{"anytls missing password", map[string]any{"name": "s", "type": "anytls", "server": "s.example.com", "port": 1}},
		{"server with newline", map[string]any{"name": "s", "type": "ss", "server": "a.example.com\nvless://evil", "port": 443, "cipher": "aes-128-gcm", "password": "p"}},
		{"server with cr", map[string]any{"name": "s", "type": "ss", "server": "a.example.com\r", "port": 443, "cipher": "aes-128-gcm", "password": "p"}},
		{"server with nul", map[string]any{"name": "s", "type": "ss", "server": "a.example.com\x00", "port": 443, "cipher": "aes-128-gcm", "password": "p"}},
		{"server with space", map[string]any{"name": "s", "type": "ss", "server": "a.example.com b", "port": 443, "cipher": "aes-128-gcm", "password": "p"}},
		{"server with at", map[string]any{"name": "s", "type": "vless", "server": "evil@good.example.com", "port": 443, "uuid": "u"}},
		{"server with query", map[string]any{"name": "s", "type": "trojan", "server": "a.example.com?x=1", "port": 443, "password": "p"}},
		{"server with hash", map[string]any{"name": "s", "type": "trojan", "server": "a.example.com#frag", "port": 443, "password": "p"}},
		{"server with slash", map[string]any{"name": "s", "type": "trojan", "server": "a.example.com/path", "port": 443, "password": "p"}},
		{"hysteria2 invalid fingerprint", map[string]any{"name": "s", "type": "hysteria2", "server": "h.example.com", "port": 443, "password": "p", "fingerprint": "AA:BB&insecure=0\n#x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := RenderProxyShareLink(tc.proxy); err == nil {
				t.Fatalf("expected error for %v", tc.proxy)
			}
		})
	}
}

func TestRenderGeneralLinksMergedEncodesUpstreamProxies(t *testing.T) {
	appKey := make([]byte, 32)
	custom := []CustomSource{
		{ID: 3, Name: "up", Proxies: []map[string]any{
			{"name": "jp", "type": "trojan", "server": "up.example.com", "port": 443, "password": "p"},
			{"name": "sn", "type": "snell", "server": "s.example.com", "port": 6160, "psk": "psk"},
		}},
	}
	var skipped []string
	encoded := RenderGeneralLinksMerged(appKey, User{UUID: "user-uuid"}, nil, custom, nil, func(_ int64, item string, _ error) {
		skipped = append(skipped, item)
	})
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected one converted link, got %q", raw)
	}
	if !strings.HasPrefix(lines[0], "trojan://p@up.example.com:443?") || !strings.Contains(lines[0], "type=tcp") || !strings.HasSuffix(lines[0], "#jp") {
		t.Fatalf("converted link: %q", lines[0])
	}
	if len(skipped) != 1 || skipped[0] != "sn" {
		t.Fatalf("unsupported proxy must be skipped via onSkipCustom: %v", skipped)
	}
}

func TestRenderGeneralLinksMergedWithoutProxiesUnchanged(t *testing.T) {
	appKey := make([]byte, 32)
	custom := []CustomSource{{ID: 1, Name: "ext", Links: []string{"ss://ZXh0ZXJuYWw@ext.example.com:8388#ext"}}}
	withProxies := RenderGeneralLinksMerged(appKey, User{UUID: "user-uuid"}, nil, custom, nil, nil)
	plain := RenderGeneralLinks(appKey, User{UUID: "user-uuid"}, nil, nil)
	decoded, err := base64.StdEncoding.DecodeString(withProxies)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(decoded)) != custom[0].Links[0] {
		t.Fatalf("links-only source must pass through verbatim: %q", decoded)
	}
	if plain != base64.StdEncoding.EncodeToString([]byte("")) {
		t.Fatalf("no nodes and no custom entries must render empty output: %q", plain)
	}
}

func TestRenderProxyShareLinkEscapesFragmentAndPreventsLineInjection(t *testing.T) {
	evilName := "HK #1 / 50% off\nvless://injected@evil.example.com:443#evil"
	proxies := []map[string]any{
		{"name": evilName, "type": "ss", "server": "a.example.com", "port": 8388, "cipher": "aes-128-gcm", "password": "p"},
		{"name": evilName, "type": "vless", "server": "a.example.com", "port": 443, "uuid": "u-1"},
		{"name": evilName, "type": "trojan", "server": "a.example.com", "port": 443, "password": "p"},
		{"name": evilName, "type": "hysteria2", "server": "a.example.com", "port": 443, "password": "p", "sni": "a.example.com", "fingerprint": "AA:BB:CC"},
		{"name": evilName, "type": "anytls", "server": "a.example.com", "port": 443, "password": "p", "sni": "a.example.com"},
		{"name": evilName, "type": "socks5", "server": "a.example.com", "port": 1080, "username": "u", "password": "p"},
		{"name": evilName, "type": "http", "server": "a.example.com", "port": 8080, "username": "u", "password": "p"},
		{"name": evilName, "type": "vmess", "server": "a.example.com", "port": 443, "uuid": "u-1"},
	}

	for _, p := range proxies {
		typ := p["type"].(string)
		t.Run(typ, func(t *testing.T) {
			link, err := RenderProxyShareLink(p)
			if err != nil {
				t.Fatalf("render %s: %v", typ, err)
			}
			if strings.ContainsAny(link, "\r\n") {
				t.Fatalf("%s share link must not contain raw newlines: %q", typ, link)
			}
			if typ != "vmess" && strings.Contains(link, " ") {
				t.Fatalf("%s share link fragment must be percent-escaped: %q", typ, link)
			}
			if typ == "hysteria2" && !strings.Contains(link, "pinSHA256=AA:BB:CC") {
				t.Fatalf("hysteria2 share link must preserve unencoded colons in pinSHA256: %q", link)
			}
			parsed, err := ParseShareURI(link)
			if err != nil {
				t.Fatalf("re-parse %s link %q: %v", typ, link, err)
			}
			if parsed["name"] != evilName {
				t.Fatalf("%s round-trip name mismatch: got %q want %q", typ, parsed["name"], evilName)
			}
			if typ == "hysteria2" && parsed["fingerprint"] != "AA:BB:CC" {
				t.Fatalf("hysteria2 fingerprint did not round-trip: %v", parsed)
			}
		})
	}
}

func TestRenderProxyShareLinkNaivePreservesServerName(t *testing.T) {
	cases := []struct {
		name     string
		proxy    map[string]any
		wantSNI  string
		wantLink string
	}{
		{
			name:     "servername field is exported as sni",
			proxy:    map[string]any{"name": "naive-servername", "type": "naive", "server": "edge.example.com", "port": 443, "username": "u", "password": "p", "servername": "cert.example.com"},
			wantSNI:  "cert.example.com",
			wantLink: "naive+https://u:p@edge.example.com:443?sni=cert.example.com#naive-servername",
		},
		{
			name:     "sni equal to server is still emitted",
			proxy:    map[string]any{"name": "naive-same", "type": "naive", "server": "node.example.com", "port": 443, "username": "u", "password": "p", "sni": "node.example.com"},
			wantSNI:  "node.example.com",
			wantLink: "naive+https://u:p@node.example.com:443?sni=node.example.com#naive-same",
		},
		{
			name:     "sni takes precedence over sni when both are set",
			proxy:    map[string]any{"name": "naive-both", "type": "naive", "server": "node.example.com", "port": 443, "username": "u", "password": "p", "servername": "cert.example.com", "sni": "ignored.example.com"},
			wantSNI:  "cert.example.com",
			wantLink: "naive+https://u:p@node.example.com:443?sni=cert.example.com#naive-both",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link, err := RenderProxyShareLink(tc.proxy)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if link != tc.wantLink {
				t.Fatalf("link mismatch:\n got %q\nwant %q", link, tc.wantLink)
			}
			parsed, err := ParseShareURI(link)
			if err != nil {
				t.Fatalf("re-parse %q: %v", link, err)
			}
			if parsed["sni"] != tc.wantSNI {
				t.Fatalf("round-trip sni = %v, want %q (proxy: %v)", parsed["sni"], tc.wantSNI, parsed)
			}
		})
	}
}
