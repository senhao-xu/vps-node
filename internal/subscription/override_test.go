package subscription

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestRewriteShareURIRoundTrip(t *testing.T) {
	legacySS := "ss://" + base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:pass@old.example.com:8388")) + "#legacy-ss"
	sip002SS := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("2022-blake3-aes-128-gcm:k1:k2")) + "@old.example.com:8388?plugin=v2ray-plugin%3Btls#sip002-ss"
	plainSS := "ss://aes-256-gcm:p%40ss@old.example.com:8388#plain-ss"
	vmessJSON, _ := json.Marshal(map[string]any{
		"v": "2", "ps": "old-vmess", "add": "old.example.com", "port": "443",
		"id": "11111111-1111-1111-1111-111111111111", "aid": 0, "scy": "auto",
		"net": "ws", "host": "ws.example.com", "path": "/ws", "tls": "tls",
		"sni": "sni.example.com", "fp": "chrome", "custom_extra": "keep-me",
	})
	vmessLink := "vmess://" + base64.StdEncoding.EncodeToString(vmessJSON)

	cases := []struct {
		label  string
		raw    string
		server string
		name   string
		extra  func(t *testing.T, rewritten string, parsed map[string]any)
	}{
		{
			label:  "ss sip002 with plugin query and IPv6",
			raw:    sip002SS,
			server: "2001:db8::1",
			name:   "香港 优选 #1 / A?b=1",
			extra: func(t *testing.T, rewritten string, parsed map[string]any) {
				if !strings.Contains(rewritten, "?plugin=v2ray-plugin%3Btls#") {
					t.Fatalf("plugin query lost: %s", rewritten)
				}
				if parsed["cipher"] != "2022-blake3-aes-128-gcm" || parsed["password"] != "k1:k2" {
					t.Fatalf("ss creds changed: %v", parsed)
				}
			},
		},
		{
			label:  "ss sip002 with trailing slash before plugin query",
			raw:    "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:secret")) + "@old.example.com:8388/?plugin=obfs-local%3Bobfs%3Dhttp#ss-slash",
			server: "new.example.com",
			name:   "SS-Slash",
			extra: func(t *testing.T, rewritten string, parsed map[string]any) {
				if !strings.Contains(rewritten, "@new.example.com:8388/?plugin=obfs-local%3Bobfs%3Dhttp#") {
					t.Fatalf("expected valid SIP002 trailing slash and plugin query, got: %s", rewritten)
				}
				if parsed["cipher"] != "aes-128-gcm" || parsed["password"] != "secret" {
					t.Fatalf("ss creds changed: %v", parsed)
				}
			},
		},
		{
			label:  "ss legacy full base64",
			raw:    legacySS,
			server: "1.2.3.4",
			name:   "HK-Legacy",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["cipher"] != "aes-128-gcm" || parsed["password"] != "pass" {
					t.Fatalf("legacy ss creds changed: %v", parsed)
				}
			},
		},
		{
			label:  "ss plain userinfo",
			raw:    plainSS,
			server: "5.6.7.8",
			name:   "HK-Plain",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["password"] != "p@ss" {
					t.Fatalf("plain ss password changed: %v", parsed)
				}
			},
		},
		{
			label:  "vless reality preserves sni and pbk",
			raw:    "vless://11111111-1111-1111-1111-111111111111@old.example.com:443?security=reality&encryption=none&flow=xtls-rprx-vision&sni=www.apple.com&pbk=PUBKEY&sid=abcd&type=tcp&fp=chrome#old-vless",
			server: "10.20.30.40",
			name:   "美国 Reality #1 / A?b=1%20 🇺🇸",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["servername"] != "www.apple.com" || parsed["flow"] != "xtls-rprx-vision" {
					t.Fatalf("vless params changed: %v", parsed)
				}
			},
		},
		{
			label:  "hysteria2 and hy2",
			raw:    "hy2://secret-pw@old.example.com:8443?sni=hy.example.com&obfs=salamander&obfs-password=opw#old-hy2",
			server: "2001:db8::99",
			name:   "日本 HY2",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["sni"] != "hy.example.com" || parsed["obfs-password"] != "opw" {
					t.Fatalf("hy2 params changed: %v", parsed)
				}
			},
		},
		{
			label:  "anytls",
			raw:    "anytls://secret@old.example.com:443?sni=any.example.com&insecure=1#old-anytls",
			server: "9.9.9.9",
			name:   "新加坡 AnyTLS",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["sni"] != "any.example.com" || parsed["skip-cert-verify"] != true {
					t.Fatalf("anytls params changed: %v", parsed)
				}
			},
		},
		{
			label:  "http proxy with auth and tls",
			raw:    "https://alice:bob@old.example.com:8080?sni=proxy.example.com#old-http",
			server: "198.51.100.10",
			name:   "HTTP-TLS",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["username"] != "alice" || parsed["password"] != "bob" || parsed["tls"] != true {
					t.Fatalf("http params changed: %v", parsed)
				}
			},
		},
		{
			label:  "socks5 proxy",
			raw:    "socks5://u1:p1@old.example.com:1080#old-socks",
			server: "198.51.100.11",
			name:   "SOCKS5",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["username"] != "u1" || parsed["password"] != "p1" {
					t.Fatalf("socks params changed: %v", parsed)
				}
			},
		},
		{
			label:  "trojan ws",
			raw:    "trojan://trpass@old.example.com:443?sni=tr.example.com&type=ws&path=/tr&host=cdn.example.com#old-trojan",
			server: "203.0.113.1",
			name:   "Trojan-CDN",
			extra: func(t *testing.T, _ string, parsed map[string]any) {
				if parsed["sni"] != "tr.example.com" || parsed["password"] != "trpass" {
					t.Fatalf("trojan params changed: %v", parsed)
				}
			},
		},
		{
			label:  "vmess preserves unknown JSON fields and string port",
			raw:    vmessLink,
			server: "2001:db8::2",
			name:   "台湾 VMess",
			extra: func(t *testing.T, rewritten string, parsed map[string]any) {
				rawB64 := strings.TrimPrefix(rewritten, "vmess://")
				decoded, err := decodeBase64(rawB64)
				if err != nil {
					t.Fatalf("decode rewritten vmess: %v", err)
				}
				var obj map[string]any
				if err := json.Unmarshal(decoded, &obj); err != nil {
					t.Fatalf("unmarshal rewritten vmess: %v", err)
				}
				if obj["custom_extra"] != "keep-me" || obj["sni"] != "sni.example.com" {
					t.Fatalf("vmess extra fields lost: %v", obj)
				}
				if parsed["servername"] != "sni.example.com" {
					t.Fatalf("vmess sni changed: %v", parsed)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			rewritten, err := RewriteShareURI(tc.raw, tc.name, tc.server)
			if err != nil {
				t.Fatalf("rewrite: %v", err)
			}
			parsed, err := ParseShareURI(rewritten)
			if err != nil {
				t.Fatalf("re-parse %q: %v", rewritten, err)
			}
			if parsed["name"] != tc.name {
				t.Fatalf("name: got %q want %q (uri=%s)", parsed["name"], tc.name, rewritten)
			}
			if parsed["server"] != tc.server {
				t.Fatalf("server: got %q want %q (uri=%s)", parsed["server"], tc.server, rewritten)
			}
			if tc.extra != nil {
				tc.extra(t, rewritten, parsed)
			}
		})
	}
}

func TestApplyEntryOverrides(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	link := "ss://aes-128-gcm:secret@1.2.3.4:8388#HK-1"
	linkKey, ok := LinkEntryKey(appKey, link)
	if !ok {
		t.Fatal("expected link key")
	}

	proxy := map[string]any{
		"name": "JP-1", "type": "trojan", "server": "jp.example.com", "port": 443, "password": "pw",
	}
	proxyKey, err := EntryKey(appKey, proxy)
	if err != nil {
		t.Fatalf("proxy key: %v", err)
	}

	// Empty overrides must return inputs unmodified.
	sameLinks, sameProxies := ApplyEntryOverrides(appKey, []string{link, "garbage"}, []map[string]any{proxy}, nil)
	if sameLinks[0] != link || sameLinks[1] != "garbage" || sameProxies[0]["server"] != "jp.example.com" {
		t.Fatalf("empty override mutated input: %v %v", sameLinks, sameProxies)
	}

	overrides := map[string]EntryOverride{
		linkKey:  {Name: "HK-Opt", Server: "9.8.7.6"},
		proxyKey: {Name: "JP-Opt", Server: "2001:db8::7"},
	}
	gotLinks, gotProxies := ApplyEntryOverrides(appKey, []string{link, "garbage"}, []map[string]any{proxy}, overrides)

	parsedLink, err := ParseShareURI(gotLinks[0])
	if err != nil || parsedLink["name"] != "HK-Opt" || parsedLink["server"] != "9.8.7.6" {
		t.Fatalf("rewritten link mismatch: %q %v %v", gotLinks[0], parsedLink, err)
	}
	if gotLinks[1] != "garbage" {
		t.Fatalf("unparseable line must pass through: %q", gotLinks[1])
	}
	if gotProxies[0]["name"] != "JP-Opt" || gotProxies[0]["server"] != "2001:db8::7" {
		t.Fatalf("overridden proxy mismatch: %v", gotProxies[0])
	}
	// Original proxy map must not be mutated in place.
	if proxy["name"] != "JP-1" || proxy["server"] != "jp.example.com" {
		t.Fatalf("original proxy was mutated: %v", proxy)
	}
}

func TestRewriteShareURINaiveKeepsServerName(t *testing.T) {
	cases := []struct {
		label   string
		raw     string
		server  string
		want    string
		wantSNI string
	}{
		{
			label:   "domain host without sni gains original sni",
			raw:     "naive+https://user:pass@node.example.com#naive-domain",
			server:  "203.0.113.10",
			want:    "naive+https://user:pass@203.0.113.10:443?sni=node.example.com#naive-domain",
			wantSNI: "node.example.com",
		},
		{
			label:   "explicit sni is preserved",
			raw:     "naive+quic://user:pass@node.example.com:8443?sni=cert.example.com#naive-explicit",
			server:  "203.0.113.11",
			want:    "naive+quic://user:pass@203.0.113.11:8443?sni=cert.example.com#naive-explicit",
			wantSNI: "cert.example.com",
		},
		{
			label:  "ip host does not gain a sni",
			raw:    "naive+https://user:pass@198.51.100.7:443#naive-ip",
			server: "203.0.113.12",
			want:   "naive+https://user:pass@203.0.113.12:443#naive-ip",
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			rewritten, err := RewriteShareURI(tc.raw, "", tc.server)
			if err != nil {
				t.Fatalf("rewrite: %v", err)
			}
			if rewritten != tc.want {
				t.Fatalf("rewritten link mismatch:\n got %q\nwant %q", rewritten, tc.want)
			}
			parsed, err := ParseShareURI(rewritten)
			if err != nil {
				t.Fatalf("re-parse %q: %v", rewritten, err)
			}
			if parsed["server"] != tc.server {
				t.Fatalf("server = %v, want %q", parsed["server"], tc.server)
			}
			if gotSNI, _ := parsed["sni"].(string); gotSNI != tc.wantSNI {
				t.Fatalf("sni = %q, want %q (parsed: %v)", gotSNI, tc.wantSNI, parsed)
			}
		})
	}
}

func TestCloneProxyWithOverridePreservesImplicitSNIAndSnellRoundTrip(t *testing.T) {
	naive := map[string]any{"type": "naive", "server": "naive.example.com", "port": 443, "username": "u", "password": "p"}
	overridden := CloneProxyWithOverride(naive, EntryOverride{Server: "198.51.100.1"})
	if overridden["server"] != "198.51.100.1" || overridden["sni"] != "naive.example.com" {
		t.Fatalf("naive override must preserve original domain as sni: %v", overridden)
	}

	vless := map[string]any{"type": "vless", "server": "vless.example.com", "port": 443, "uuid": "u", "tls": true}
	vlessOver := CloneProxyWithOverride(vless, EntryOverride{Server: "198.51.100.2"})
	if vlessOver["servername"] != "vless.example.com" {
		t.Fatalf("vless TLS override must preserve original domain as servername: %v", vlessOver)
	}

	snellURI := "snell://my-secret-psk@snell.example.com:6160?mode=unshaped&userkey=u1&version=6#SN-1"
	parsed, err := ParseShareURI(snellURI)
	if err != nil {
		t.Fatalf("parse snell: %v", err)
	}
	rendered, err := RenderProxyShareLink(parsed)
	if err != nil {
		t.Fatalf("render snell: %v", err)
	}
	rewritten, err := RewriteShareURI(rendered, "SN-2", "203.0.113.5")
	if err != nil {
		t.Fatalf("rewrite snell: %v", err)
	}
	if !strings.Contains(rewritten, "@203.0.113.5:6160?") || !strings.HasSuffix(rewritten, "#SN-2") {
		t.Fatalf("unexpected rewritten snell URI: %q", rewritten)
	}
}
