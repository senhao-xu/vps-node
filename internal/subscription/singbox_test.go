package subscription

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	singJSON "github.com/sagernet/sing/common/json"

	"vps-node/internal/singbox"
)

func validateSingBoxSchema(t *testing.T, raw []byte) option.Options {
	t.Helper()
	ctx := include.Context(context.Background())
	opts, err := singJSON.UnmarshalExtendedContext[option.Options](ctx, raw)
	if err != nil {
		t.Fatalf("rendered sing-box JSON failed sing-box schema parse: %v\n%s", err, string(raw))
	}
	return opts
}

func TestValidateSingBoxTemplate(t *testing.T) {
	if err := ValidateSingBoxTemplate(DefaultSingBoxTemplate); err != nil {
		t.Fatalf("DefaultSingBoxTemplate must be valid: %v", err)
	}

	invalid := []struct {
		name string
		tmpl string
	}{
		{"invalid json", `{not json`},
		{"empty object", `{}`},
		{"unknown top level", `{"outbounds":[{"type":"direct","tag":"direct"}],"endpoints":[]}`},
		{"clash_api forbidden", `{"outbounds":[{"type":"direct","tag":"direct"}],"experimental":{"clash_api":{"external_controller":"0.0.0.0:9090"}}}`},
		{"v2ray_api forbidden", `{"outbounds":[{"type":"direct","tag":"direct"}],"experimental":{"v2ray_api":{"listen":"127.0.0.1:8080"}}}`},
		{"missing outbounds", `{"log":{"level":"info"}}`},
		{"forbidden outbound type", `{"outbounds":[{"type":"vless","tag":"raw"}]}`},
		{"duplicate tag", `{"outbounds":[{"type":"direct","tag":"d"},{"type":"direct","tag":"d"}]}`},
		{"unknown placeholder", `{"outbounds":[{"type":"selector","tag":"Proxy","outbounds":["__UNKNOWN__"]}]}`},
		{"unknown target", `{"outbounds":[{"type":"selector","tag":"Proxy","outbounds":["missing"]}]}`},
		{"unknown default", `{"outbounds":[{"type":"selector","tag":"Proxy","default":"missing","outbounds":["__ALL_PROXIES__"]}]}`},
	}
	for _, tc := range invalid {
		if err := ValidateSingBoxTemplate(tc.tmpl); err == nil {
			t.Fatalf("%s: expected validation error, got nil", tc.name)
		}
	}
}

func TestRenderSingBoxAllProtocolsAndCustomSources(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	user := User{ID: 7, UUID: "11111111-2222-3333-4444-555555555555"}

	privKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privB64 := base64.RawURLEncoding.EncodeToString(privKey.Bytes())

	nodes := []Node{
		{
			ID: 1, Name: "HK-SS", Protocol: singbox.ProtocolShadowsocks, Address: "hk.example.com", IPv6Address: "2001:db8::1", Port: 8388,
			Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
		},
		{
			ID: 2, Name: "JP-VLESS-Reality", Protocol: singbox.ProtocolVLESS, Address: "jp.example.com", Port: 443,
			Settings: map[string]any{
				"tls":              2,
				"reality_settings": map[string]any{"server_name": "www.apple.com", "short_id": "aabbccdd"},
			},
			Secret: map[string]any{"private_key": privB64},
		},
		{
			ID: 3, Name: "US-VLESS-WS", Protocol: singbox.ProtocolVLESS, Address: "us.example.com", Port: 443,
			Settings: map[string]any{
				"tls":              1,
				"network":          "ws",
				"network_settings": map[string]any{"path": "/ws", "host": "cdn.example.com"},
				"tls_settings":     map[string]any{"server_name": "us.example.com", "allow_insecure": true},
			},
		},
		{
			ID: 4, Name: "SG-Trojan-gRPC", Protocol: singbox.ProtocolTrojan, Address: "sg.example.com", Port: 443,
			Settings: map[string]any{
				"network":          "grpc",
				"network_settings": map[string]any{"service_name": "grpcSvc"},
				"tls":              map[string]any{"server_name": "sg.example.com"},
			},
		},
		{
			ID: 5, Name: "DE-VMess", Protocol: singbox.ProtocolVMess, Address: "de.example.com", Port: 80,
			Settings: map[string]any{
				"network":          "ws",
				"network_settings": map[string]any{"path": "/vm"},
			},
		},
		{
			ID: 6, Name: "UK-Naive-H2", Protocol: singbox.ProtocolNaive, Address: "uk.example.com", Port: 443,
			Settings: map[string]any{
				"network": "tcp",
				"tls":     map[string]any{"server_name": "uk.example.com"},
			},
		},
		{
			ID: 7, Name: "UK-Naive-QUIC", Protocol: singbox.ProtocolNaive, Address: "uk-q.example.com", Port: 443,
			Settings: map[string]any{
				"network": "udp",
				"tls":     map[string]any{"server_name": "uk-q.example.com"},
			},
		},
		{
			ID: 8, Name: "TW-Hy2", Protocol: singbox.ProtocolHysteria2, Address: "tw.example.com", Port: 443,
			Settings: map[string]any{
				"tls":          map[string]any{"server_name": "tw.example.com", "allow_insecure": true},
				"obfs":         map[string]any{"open": true, "type": "salamander", "password": "secret"},
				"hop_interval": "30000-40000",
			},
		},
		{
			ID: 9, Name: "KR-AnyTLS", Protocol: singbox.ProtocolAnyTLS, Address: "kr.example.com", Port: 443,
			Settings: map[string]any{"tls": map[string]any{"server_name": "kr.example.com"}},
		},
		{
			ID: 10, Name: "NL-Snell", Protocol: singbox.ProtocolSnell, Address: "nl.example.com", Port: 6160,
			Settings: map[string]any{"mode": singbox.SnellModeUnshaped},
			Secret:   map[string]any{"psk": "super-secret-psk-123"},
		},
		{
			ID: 11, Name: "CA-SOCKS", Protocol: singbox.ProtocolSocks, Address: "ca.example.com", Port: 1080,
		},
		{
			ID: 12, Name: "FR-HTTPS", Protocol: singbox.ProtocolHTTP, Address: "fr.example.com", Port: 8443,
			Settings: map[string]any{"tls": map[string]any{"server_name": "fr.example.com"}},
		},
	}

	custom := []CustomSource{
		{
			ID:   99,
			Name: "ext",
			Links: []string{
				"naive+https://extuser:extpass@ext-naive.example.com:443?sni=ext-naive.example.com#Ext-Naive",
			},
			Proxies: []map[string]any{
				{
					"name":     "Ext-Hy2",
					"type":     "hysteria2",
					"server":   "ext-hy2.example.com",
					"port":     443,
					"password": "pw",
					"sni":      "ext-hy2.example.com",
					"ports":    "20000-21000",
				},
			},
		},
	}

	var skippedNodes int
	var skippedCustom int
	rendered, err := RenderSingBoxFilteredMerged(appKey, user, DefaultSingBoxTemplate, nodes, custom,
		func(Node, error) { skippedNodes++ },
		func(int64, string, error) { skippedCustom++ },
	)
	if err != nil {
		t.Fatalf("render sing-box: %v", err)
	}
	if skippedNodes != 0 || skippedCustom != 0 {
		t.Fatalf("unexpected skips: nodes=%d custom=%d", skippedNodes, skippedCustom)
	}

	// Verify the rendered JSON parses cleanly under sing-box's own strict schema!
	opts := validateSingBoxSchema(t, rendered)

	var doc map[string]any
	if err := json.Unmarshal(rendered, &doc); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	outboundsByTag := map[string]map[string]any{}
	for _, raw := range doc["outbounds"].([]any) {
		m := raw.(map[string]any)
		outboundsByTag[m["tag"].(string)] = m
	}

	// Verify NaiveProxy nodes (both TCP and QUIC, plus custom link) are present!
	for _, tag := range []string{"HK-SS", "HK-SS-v6", "JP-VLESS-Reality", "UK-Naive-H2", "UK-Naive-QUIC", "TW-Hy2", "Ext-Naive", "Ext-Hy2"} {
		if _, ok := outboundsByTag[tag]; !ok {
			t.Fatalf("missing expected outbound %q in rendered sing-box config (total outbounds=%d)", tag, len(opts.Outbounds))
		}
	}
	if quic, _ := outboundsByTag["UK-Naive-QUIC"]["quic"].(bool); !quic {
		t.Fatalf("expected quic=true on UK-Naive-QUIC, got %+v", outboundsByTag["UK-Naive-QUIC"])
	}
	hy2Ports, _ := outboundsByTag["TW-Hy2"]["server_ports"].([]any)
	if len(hy2Ports) != 1 || hy2Ports[0] != "30000:40000" {
		t.Fatalf("expected TW-Hy2 server_ports=[30000:40000], got %+v", outboundsByTag["TW-Hy2"]["server_ports"])
	}
	extHy2Ports, _ := outboundsByTag["Ext-Hy2"]["server_ports"].([]any)
	if len(extHy2Ports) != 1 || extHy2Ports[0] != "20000:21000" {
		t.Fatalf("expected Ext-Hy2 server_ports=[20000:21000], got %+v", outboundsByTag["Ext-Hy2"]["server_ports"])
	}

	// Verify Proxy selector contains expanded node tags.
	proxyGroup := outboundsByTag["Proxy"]
	members := proxyGroup["outbounds"].([]any)
	foundNaive := false
	for _, member := range members {
		if member == "UK-Naive-H2" {
			foundNaive = true
			break
		}
	}
	if !foundNaive {
		t.Fatalf("Proxy group must contain UK-Naive-H2, got %v", members)
	}
}

func TestRenderSingBoxEmptyNodesStillValid(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	user := User{ID: 1, UUID: "11111111-2222-3333-4444-555555555555"}

	rendered, err := RenderSingBoxFilteredMerged(appKey, user, DefaultSingBoxTemplate, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("render empty sing-box: %v", err)
	}
	validateSingBoxSchema(t, rendered)
	if !strings.Contains(string(rendered), `"direct"`) {
		t.Fatalf("empty profile should fall back to direct: %s", string(rendered))
	}
}
