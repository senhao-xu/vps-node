package singbox_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	kernelsingbox "vps-node/internal/kernel/singbox"
	"vps-node/internal/singbox"
)

// validateOutbound proves the produced mapping is accepted by the embedded
// sing-box option parser.
func validateOutbound(t *testing.T, outbound map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"outbounds": []any{outbound},
		"route":     map[string]any{"final": "direct"},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := kernelsingbox.Validate(body); err != nil {
		t.Fatalf("embedded sing-box rejected outbound %v: %v", outbound, err)
	}
}

func TestProxyToOutboundShadowsocks(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-ss", "type": "ss", "server": "ss.example.com", "port": 8388,
		"cipher": "aes-256-gcm", "password": "secret",
	})
	if err != nil {
		t.Fatalf("convert ss: %v", err)
	}
	if outbound["type"] != "shadowsocks" || outbound["server"] != "ss.example.com" ||
		outbound["server_port"] != 8388 || outbound["method"] != "aes-256-gcm" || outbound["password"] != "secret" {
		t.Fatalf("unexpected ss outbound: %+v", outbound)
	}
	if _, has := outbound["tag"]; has {
		t.Fatalf("converter must not set a tag: %+v", outbound)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundVLESSReality(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-vless", "type": "vless", "server": "vless.example.com", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "flow": "xtls-rprx-vision",
		"tls": true, "servername": "reality.example.com", "network": "ws",
		"reality-opts":       map[string]any{"public-key": "PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8", "short-id": "abcd1234"},
		"client-fingerprint": "firefox",
		"ws-opts":            map[string]any{"path": "/ws", "headers": map[string]any{"Host": "h.example.com"}},
	})
	if err != nil {
		t.Fatalf("convert vless: %v", err)
	}
	if outbound["type"] != "vless" || outbound["uuid"] != "11111111-2222-3333-4444-555555555555" || outbound["flow"] != "xtls-rprx-vision" {
		t.Fatalf("unexpected vless outbound: %+v", outbound)
	}
	tls := outbound["tls"].(map[string]any)
	if tls["enabled"] != true || tls["server_name"] != "reality.example.com" {
		t.Fatalf("unexpected vless tls: %+v", tls)
	}
	reality := tls["reality"].(map[string]any)
	if reality["enabled"] != true || reality["public_key"] != "PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8" || reality["short_id"] != "abcd1234" {
		t.Fatalf("unexpected reality block: %+v", reality)
	}
	utls := tls["utls"].(map[string]any)
	if utls["enabled"] != true || utls["fingerprint"] != "firefox" {
		t.Fatalf("reality client requires tls.utls with the proxy fingerprint: %+v", tls["utls"])
	}
	transport := outbound["transport"].(map[string]any)
	if transport["type"] != "ws" || transport["path"] != "/ws" {
		t.Fatalf("unexpected transport: %+v", transport)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundVLESSPlainTLS(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-vless", "type": "vless", "server": "vless.example.com", "port": 8443,
		"uuid": "uuid-1", "tls": true, "sni": "sni.example.com", "skip-cert-verify": true,
	})
	if err != nil {
		t.Fatalf("convert vless: %v", err)
	}
	if _, has := outbound["flow"]; has {
		t.Fatalf("a flowless vless proxy must not carry flow: %+v", outbound)
	}
	tls := outbound["tls"].(map[string]any)
	if tls["server_name"] != "sni.example.com" || tls["insecure"] != true {
		t.Fatalf("unexpected vless tls: %+v", tls)
	}
	if _, has := tls["reality"]; has {
		t.Fatalf("no reality-opts means no reality block: %+v", tls)
	}
	if _, has := tls["utls"]; has {
		t.Fatalf("non-reality vless must not carry tls.utls: %+v", tls)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundTrojan(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-trojan", "type": "trojan", "server": "trojan.example.com", "port": 443,
		"password": "pw", "sni": "trojan.example.com", "skip-cert-verify": true, "network": "grpc",
		"grpc-opts": map[string]any{"grpc-service-name": "gs"},
	})
	if err != nil {
		t.Fatalf("convert trojan: %v", err)
	}
	if outbound["type"] != "trojan" || outbound["password"] != "pw" {
		t.Fatalf("unexpected trojan outbound: %+v", outbound)
	}
	tls := outbound["tls"].(map[string]any)
	if tls["enabled"] != true || tls["server_name"] != "trojan.example.com" || tls["insecure"] != true {
		t.Fatalf("unexpected trojan tls: %+v", tls)
	}
	transport := outbound["transport"].(map[string]any)
	if transport["type"] != "grpc" || transport["service_name"] != "gs" {
		t.Fatalf("unexpected trojan transport: %+v", transport)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundVMess(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-vmess", "type": "vmess", "server": "vmess.example.com", "port": 443,
		"uuid": "uuid-2", "alterId": 4, "cipher": "auto", "tls": true, "servername": "vmess.example.com",
		"network": "ws", "ws-opts": map[string]any{"path": "/path"},
	})
	if err != nil {
		t.Fatalf("convert vmess: %v", err)
	}
	if outbound["type"] != "vmess" || outbound["uuid"] != "uuid-2" || outbound["alter_id"] != 4 || outbound["security"] != "auto" {
		t.Fatalf("unexpected vmess outbound: %+v", outbound)
	}
	if outbound["tls"].(map[string]any)["server_name"] != "vmess.example.com" {
		t.Fatalf("unexpected vmess tls: %+v", outbound["tls"])
	}
	if outbound["transport"].(map[string]any)["type"] != "ws" {
		t.Fatalf("unexpected vmess transport: %+v", outbound["transport"])
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundHysteria2(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-hy2", "type": "hysteria2", "server": "hy2.example.com", "port": 8443,
		"password": "pw", "sni": "hy2.example.com", "skip-cert-verify": true,
		"obfs": "salamander", "obfs-password": "op",
	})
	if err != nil {
		t.Fatalf("convert hysteria2: %v", err)
	}
	if outbound["type"] != "hysteria2" || outbound["password"] != "pw" {
		t.Fatalf("unexpected hysteria2 outbound: %+v", outbound)
	}
	tls := outbound["tls"].(map[string]any)
	if tls["server_name"] != "hy2.example.com" || tls["insecure"] != true {
		t.Fatalf("unexpected hysteria2 tls: %+v", tls)
	}
	obfs := outbound["obfs"].(map[string]any)
	if obfs["type"] != "salamander" || obfs["password"] != "op" {
		t.Fatalf("unexpected hysteria2 obfs: %+v", obfs)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundAnyTLS(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-anytls", "type": "anytls", "server": "any.example.com", "port": 443,
		"password": "pw", "sni": "any.example.com",
	})
	if err != nil {
		t.Fatalf("convert anytls: %v", err)
	}
	if outbound["type"] != "anytls" || outbound["password"] != "pw" {
		t.Fatalf("unexpected anytls outbound: %+v", outbound)
	}
	tls := outbound["tls"].(map[string]any)
	if tls["enabled"] != true || tls["server_name"] != "any.example.com" {
		t.Fatalf("unexpected anytls tls: %+v", tls)
	}
	if _, has := tls["insecure"]; has {
		t.Fatalf("anytls without skip-cert-verify must verify certificates: %+v", tls)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundSocks5(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-socks", "type": "socks5", "server": "socks.example.com", "port": 1080,
		"username": "u", "password": "p",
	})
	if err != nil {
		t.Fatalf("convert socks5: %v", err)
	}
	if outbound["type"] != "socks" || outbound["server"] != "socks.example.com" || outbound["server_port"] != 1080 ||
		outbound["username"] != "u" || outbound["password"] != "p" {
		t.Fatalf("unexpected socks outbound: %+v", outbound)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundHTTP(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-http", "type": "http", "server": "http.example.com", "port": 8080,
		"username": "u", "password": "p",
	})
	if err != nil {
		t.Fatalf("convert plain http: %v", err)
	}
	if outbound["type"] != "http" || outbound["server"] != "http.example.com" || outbound["server_port"] != 8080 ||
		outbound["username"] != "u" || outbound["password"] != "p" {
		t.Fatalf("unexpected http outbound: %+v", outbound)
	}
	if _, has := outbound["tls"]; has {
		t.Fatalf("plain http proxy must not attach tls: %+v", outbound)
	}
	validateOutbound(t, outbound)

	tlsOutbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-https", "type": "http", "server": "http.example.com", "port": 8443,
		"username": "u", "password": "p", "tls": true, "sni": "http.example.com", "skip-cert-verify": true,
	})
	if err != nil {
		t.Fatalf("convert tls http: %v", err)
	}
	tls := tlsOutbound["tls"].(map[string]any)
	if tls["enabled"] != true || tls["server_name"] != "http.example.com" || tls["insecure"] != true {
		t.Fatalf("unexpected http tls: %+v", tls)
	}
	validateOutbound(t, tlsOutbound)
}

func TestProxyToOutboundNaiveNumericPassword(t *testing.T) {
	cases := []struct {
		name         string
		password     any
		wantPassword string
	}{
		{name: "numeric password", password: 123456, wantPassword: "123456"},
		{name: "string password", password: "123456", wantPassword: "123456"},
		{name: "float password from yaml", password: float64(123456), wantPassword: "123456"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outbound, err := singbox.ProxyToOutbound(map[string]any{
				"name": "ext-naive", "type": "naive", "server": "naive.example.com", "port": 443,
				"username": "user", "password": tc.password, "sni": "cert.example.com",
			})
			if err != nil {
				t.Fatalf("convert naive: %v", err)
			}
			if outbound["type"] != "naive" || outbound["server"] != "naive.example.com" ||
				outbound["server_port"] != int64(443) || outbound["username"] != "user" {
				t.Fatalf("unexpected naive outbound: %+v", outbound)
			}
			if outbound["password"] != tc.wantPassword {
				t.Fatalf("password = %v, want %q", outbound["password"], tc.wantPassword)
			}
			tls := outbound["tls"].(map[string]any)
			if tls["enabled"] != true || tls["server_name"] != "cert.example.com" {
				t.Fatalf("unexpected naive tls: %+v", tls)
			}
			if quic, _ := outbound["quic"].(bool); quic {
				t.Fatalf("tcp naive must not enable quic: %+v", outbound)
			}
		})
	}
}

func TestProxyToOutboundNumericPasswordsAcrossProtocols(t *testing.T) {
	for _, clashType := range []string{"ss", "trojan", "hysteria2", "anytls"} {
		t.Run(clashType, func(t *testing.T) {
			proxy := map[string]any{
				"type": clashType, "server": "a.com", "port": 1, "password": 123456,
			}
			if clashType == "ss" {
				proxy["cipher"] = "aes-128-gcm"
			}
			outbound, err := singbox.ProxyToOutbound(proxy)
			if err != nil {
				t.Fatalf("convert %s: %v", clashType, err)
			}
			if outbound["password"] != "123456" {
				t.Fatalf("%s password = %v, want \"123456\"", clashType, outbound["password"])
			}
		})
	}
}

func TestProxyToOutboundRequiresFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proxy map[string]any
	}{
		{"unknown type", map[string]any{"type": "wireguard", "server": "a.com", "port": 1}},
		{"missing type", map[string]any{"server": "a.com", "port": 1}},
		{"missing server", map[string]any{"type": "ss", "port": 1, "cipher": "aes-128-gcm", "password": "p"}},
		{"bad port", map[string]any{"type": "ss", "server": "a.com", "port": 0, "cipher": "aes-128-gcm", "password": "p"}},
		{"ss missing password", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "aes-128-gcm"}},
		{"vless missing uuid", map[string]any{"type": "vless", "server": "a.com", "port": 1}},
		{"trojan missing password", map[string]any{"type": "trojan", "server": "a.com", "port": 1}},
		{"vmess missing uuid", map[string]any{"type": "vmess", "server": "a.com", "port": 1}},
		{"hysteria2 missing password", map[string]any{"type": "hysteria2", "server": "a.com", "port": 1}},
		{"anytls missing password", map[string]any{"type": "anytls", "server": "a.com", "port": 1}},
		{"vless reality missing public-key", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{}}},
	} {
		if _, err := singbox.ProxyToOutbound(tc.proxy); err == nil {
			t.Fatalf("%s must return an error", tc.name)
		}
	}
}

func TestProxyToOutboundRejectsInvalidProtocolFields(t *testing.T) {
	validRealityKey := "PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8"
	for _, tc := range []struct {
		name  string
		proxy map[string]any
	}{
		{"ss unsupported cipher", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "aes-192-gcm", "password": "p"}},
		{"ss stream cipher", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "rc4-md5", "password": "p"}},
		{"ss2022 aes-128 non-base64 password", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-aes-128-gcm", "password": "not-base64!"}},
		{"ss2022 aes-128 wrong key length", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-aes-128-gcm", "password": base64.StdEncoding.EncodeToString(make([]byte, 32))}},
		{"ss2022 aes-128 empty segment", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-aes-128-gcm", "password": base64.StdEncoding.EncodeToString(make([]byte, 16)) + ":"}},
		{"ss2022 aes-256 wrong key length", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-aes-256-gcm", "password": base64.StdEncoding.EncodeToString(make([]byte, 16))}},
		{"ss2022 chacha20 multi-key rejected", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-chacha20-poly1305", "password": base64.StdEncoding.EncodeToString(make([]byte, 32)) + ":" + base64.StdEncoding.EncodeToString(make([]byte, 32))}},
		{"ss2022 chacha20 wrong key length", map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": "2022-blake3-chacha20-poly1305", "password": base64.StdEncoding.EncodeToString(make([]byte, 16))}},
		{"vmess unknown cipher", map[string]any{"type": "vmess", "server": "a.com", "port": 1, "uuid": "u", "cipher": "aes-256-gcm"}},
		{"vmess bogus cipher", map[string]any{"type": "vmess", "server": "a.com", "port": 1, "uuid": "u", "cipher": "rc4"}},
		{"vless bad flow", map[string]any{"type": "vless", "server": "a.com", "port": 1, "uuid": "u", "flow": "xtls-rprx-direct"}},
		{"vless reality short public-key", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": "PUBKEY"}}},
		{"vless reality non-base64 public-key", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": "!!!!invalid!!!!"}}},
		{"vless reality non-hex short-id", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": validRealityKey, "short-id": "zzzz"}}},
		{"vless reality overlong short-id", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": validRealityKey, "short-id": "0123456789abcdef0"}}},
		{"vless reality bad fingerprint", map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": validRealityKey}, "client-fingerprint": "chrome90"}},
		{"snell short psk", map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "shortpk"}},
		{"snell v6 unsupported mode", map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "version": 6, "mode": "concurrent"}},
		{"snell v6 overlong userkey", map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "version": 6, "userkey": strings.Repeat("k", 256)}},
		{"snell v4 unsupported obfs mode", map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "obfs-opts": map[string]any{"mode": "quic"}}},
		{"vless ws header array value", map[string]any{"type": "vless", "server": "a.com", "port": 1, "uuid": "u", "network": "ws", "ws-opts": map[string]any{"headers": map[string]any{"X-Array": []any{"a"}}}}},
		{"trojan ws header nested map", map[string]any{"type": "trojan", "server": "a.com", "port": 1, "password": "p", "network": "ws", "ws-opts": map[string]any{"headers": map[string]any{"X-Nested": map[string]any{"a": "b"}}}}},
		{"vmess ws header null value", map[string]any{"type": "vmess", "server": "a.com", "port": 1, "uuid": "u", "network": "ws", "ws-opts": map[string]any{"headers": map[string]any{"X-Null": nil}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := singbox.ProxyToOutbound(tc.proxy)
			if !errors.Is(err, singbox.ErrUnrenderable) {
				t.Fatalf("%s must return ErrUnrenderable, got %v", tc.name, err)
			}
		})
	}
}

func TestProxyToOutboundAcceptsValidProtocolFields(t *testing.T) {
	validRealityKey := "PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8"

	key16 := base64.StdEncoding.EncodeToString(make([]byte, 16))
	key32 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		cipher   string
		password string
	}{
		{"aes-128-gcm", "p"},
		{"aes-256-gcm", "p"},
		{"chacha20-ietf-poly1305", "p"},
		{"xchacha20-ietf-poly1305", "p"},
		{"2022-blake3-aes-128-gcm", key16},
		{"2022-blake3-aes-128-gcm", key16 + ":" + key16},
		{"2022-blake3-aes-256-gcm", key32},
		{"2022-blake3-aes-256-gcm", key32 + ":" + key32},
		{"2022-blake3-chacha20-poly1305", key32},
		{"none", "p"},
	} {
		if _, err := singbox.ProxyToOutbound(map[string]any{"type": "ss", "server": "a.com", "port": 1, "cipher": tc.cipher, "password": tc.password}); err != nil {
			t.Fatalf("ss cipher %q password %q must be accepted: %v", tc.cipher, tc.password, err)
		}
	}

	for _, cipher := range []string{"", "auto", "none", "zero", "aes-128-cfb", "aes-128-gcm", "chacha20-poly1305"} {
		proxy := map[string]any{"type": "vmess", "server": "a.com", "port": 1, "uuid": "u"}
		if cipher != "" {
			proxy["cipher"] = cipher
		}
		if _, err := singbox.ProxyToOutbound(proxy); err != nil {
			t.Fatalf("vmess cipher %q must be accepted: %v", cipher, err)
		}
	}

	if _, err := singbox.ProxyToOutbound(map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "version": 6, "userkey": strings.Repeat("k", 255)}); err != nil {
		t.Fatalf("snell v6 255-byte userkey must be accepted: %v", err)
	}

	for _, flow := range []string{"", "xtls-rprx-vision"} {
		if _, err := singbox.ProxyToOutbound(map[string]any{"type": "vless", "server": "a.com", "port": 1, "uuid": "u", "flow": flow}); err != nil {
			t.Fatalf("vless flow %q must be accepted: %v", flow, err)
		}
	}

	for _, shortID := range []string{"", "abcd", "0123456789abcdef"} {
		if _, err := singbox.ProxyToOutbound(map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": validRealityKey, "short-id": shortID}}); err != nil {
			t.Fatalf("vless reality short-id %q must be accepted: %v", shortID, err)
		}
	}

	for _, fingerprint := range []string{"", "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"} {
		proxy := map[string]any{"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true, "reality-opts": map[string]any{"public-key": validRealityKey}}
		if fingerprint != "" {
			proxy["client-fingerprint"] = fingerprint
		}
		outbound, err := singbox.ProxyToOutbound(proxy)
		if err != nil {
			t.Fatalf("client-fingerprint %q must be accepted: %v", fingerprint, err)
		}
		got := outbound["tls"].(map[string]any)["utls"].(map[string]any)["fingerprint"]
		want := fingerprint
		if want == "" {
			want = "chrome"
		}
		if got != want {
			t.Fatalf("uTLS fingerprint = %v, want %v", got, want)
		}
	}

	for _, mode := range []string{"", "default", "unshaped", "unsafe-raw"} {
		proxy := map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "version": 6}
		if mode != "" {
			proxy["mode"] = mode
		}
		outbound, err := singbox.ProxyToOutbound(proxy)
		if err != nil {
			t.Fatalf("snell v6 mode %q must be accepted: %v", mode, err)
		}
		if mode != "" && outbound["mode"] != mode {
			t.Fatalf("snell v6 mode = %v, want %v", outbound["mode"], mode)
		}
	}

	for _, mode := range []string{"", "none", "http", "tls", "HTTP"} {
		obfs := map[string]any{}
		if mode != "" {
			obfs["mode"] = mode
		}
		if _, err := singbox.ProxyToOutbound(map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "valid-psk", "obfs-opts": obfs}); err != nil {
			t.Fatalf("snell v4 obfs mode %q must be accepted: %v", mode, err)
		}
	}

	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"type": "vless", "server": "a.com", "port": 1, "uuid": "u", "network": "ws",
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]any{
			"Host": "h.example.com", "X-Number": 8080, "X-Float": 1.5, "X-Bool": true,
		}},
	})
	if err != nil {
		t.Fatalf("scalar ws headers must be accepted: %v", err)
	}
	headers := outbound["transport"].(map[string]any)["headers"].(map[string]any)
	for key, want := range map[string]any{"Host": "h.example.com", "X-Number": "8080", "X-Float": "1.5", "X-Bool": "true"} {
		if headers[key] != want {
			t.Fatalf("ws header %s = %v, want %v", key, headers[key], want)
		}
	}
}

func TestOutboundSupported(t *testing.T) {
	for _, clashType := range []string{"ss", "vless", "trojan", "vmess", "hysteria2", "anytls", "snell", "socks5", "http"} {
		if !singbox.OutboundSupported(clashType) {
			t.Fatalf("%s must be supported", clashType)
		}
	}
	for _, clashType := range []string{"", "wireguard", "ssh", "socks"} {
		if singbox.OutboundSupported(clashType) {
			t.Fatalf("%s must be unsupported", clashType)
		}
	}
}

func TestProxyToOutboundRejectsUnsupportedTransportAndPluginAndAcceptsNumericScalars(t *testing.T) {
	if _, err := singbox.ProxyToOutbound(map[string]any{
		"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "network": "kcp",
	}); !errors.Is(err, singbox.ErrUnrenderable) {
		t.Fatalf("unsupported transport must be rejected, got %v", err)
	}
	if _, err := singbox.ProxyToOutbound(map[string]any{
		"type": "ss", "server": "a.com", "port": 443, "cipher": "aes-128-gcm", "password": "p", "plugin": "obfs",
	}); !errors.Is(err, singbox.ErrUnrenderable) {
		t.Fatalf("ss proxy with plugin must be rejected, got %v", err)
	}
	realityOut, err := singbox.ProxyToOutbound(map[string]any{
		"type": "vless", "server": "a.com", "port": 443, "uuid": "u", "tls": true,
		"reality-opts": map[string]any{"public-key": "PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8", "short-id": 12345678},
	})
	if err != nil {
		t.Fatalf("numeric short-id must be accepted: %v", err)
	}
	if got := realityOut["tls"].(map[string]any)["reality"].(map[string]any)["short_id"]; got != "12345678" {
		t.Fatalf("short_id = %v, want 12345678", got)
	}
	snellOut, err := singbox.ProxyToOutbound(map[string]any{
		"type": "snell", "server": "a.com", "port": 6160, "psk": 12345678, "version": 6, "userkey": 98765432,
	})
	if err != nil {
		t.Fatalf("numeric snell psk/userkey must be accepted: %v", err)
	}
	if snellOut["psk"] != "12345678" || snellOut["userkey"] != "98765432" {
		t.Fatalf("unexpected snell scalars: %v", snellOut)
	}
}
