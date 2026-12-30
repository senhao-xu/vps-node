package singbox_test

import (
	"maps"
	"testing"

	"vps-node/internal/singbox"
)

func TestCustomExitWebSocketHost(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, server, network string
		tls                             bool
		headers, want                   map[string]any
	}{
		{"different SNI", "vless", "203.0.113.1", "ws", true,
			nil, map[string]any{"Host": "203.0.113.1:8443"}},
		{"IPv6", "vmess", "2001:db8::1", "ws", true,
			map[string]any{"X-Trace": "keep"}, map[string]any{"X-Trace": "keep", "Host": "[2001:db8::1]:8443"}},
		{"implicit TLS", "trojan", "edge.example.com", "ws", false,
			nil, map[string]any{"Host": "edge.example.com:8443"}},
		{"explicit", "vless", "edge.example.com", "ws", true,
			map[string]any{"hOsT": "cdn.example.com"}, map[string]any{"hOsT": "cdn.example.com"}},
		{"empty", "vless", "edge.example.com", "ws", true,
			map[string]any{"host": ""}, map[string]any{"host": "edge.example.com:8443"}},
		{"plain", "vmess", "edge.example.com", "ws", false, nil, nil},
		{"upgrade", "vless", "edge.example.com", "httpupgrade", true, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outbound, err := singbox.ProxyToOutbound(map[string]any{
				"type": tc.protocol, "server": tc.server, "port": 8443,
				"uuid": "11111111-2222-3333-4444-555555555555", "password": "test",
				"tls": tc.tls, "servername": "sni.example.com", "network": tc.network,
				"ws-opts": map[string]any{"path": "/ws", "headers": tc.headers},
			})
			if err != nil {
				t.Fatal(err)
			}
			exit := singbox.ExitOutbound{
				Target:   singbox.ExitTarget{Type: singbox.ExitCustom, CustomNodeID: 1, EntryKey: "a"},
				Outbound: outbound,
			}
			cfg, err := singbox.Render(nil, nil, []singbox.ExitOutbound{exit}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			original := singbox.SettingMap(outbound, "transport")
			if !maps.Equal(singbox.SettingMap(original, "headers"), tc.headers) {
				t.Fatal("rendering an exit mutated the original headers")
			}
			rendered := cfg["outbounds"].([]map[string]any)[1]
			validateOutbound(t, rendered)
			got := singbox.SettingMap(singbox.SettingMap(rendered, "transport"), "headers")
			if !maps.Equal(got, tc.want) {
				t.Fatalf("got headers %v, want %v", got, tc.want)
			}
		})
	}
}

func TestProxyToOutboundHTTPUpgradeHostIsCaseInsensitive(t *testing.T) {
	for _, hostHeader := range []string{"Host", "host", "HOST", "hOsT"} {
		t.Run(hostHeader, func(t *testing.T) {
			outbound, err := singbox.ProxyToOutbound(map[string]any{
				"type": "vless", "server": "edge.example.com", "port": 443,
				"uuid": "11111111-2222-3333-4444-555555555555",
				"tls":  true, "servername": "edge.example.com",
				"network": "httpupgrade",
				"ws-opts": map[string]any{"path": "/upgrade", "headers": map[string]any{
					hostHeader: "cdn.example.com", "X-Trace": "keep",
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			transport := outbound["transport"].(map[string]any)
			if transport["type"] != "httpupgrade" || transport["host"] != "cdn.example.com" {
				t.Fatalf("HTTPUpgrade host not extracted: %+v", transport)
			}
			headers := transport["headers"].(map[string]any)
			if len(headers) != 1 || headers["X-Trace"] != "keep" {
				t.Fatalf("expected only the remaining headers, got %+v", headers)
			}
		})
	}
}

func TestProxyToOutboundWebSocketKeepsHostHeader(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"type": "vless", "server": "edge.example.com", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555",
		"tls":  true, "servername": "edge.example.com",
		"network": "ws",
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]any{
			"host": "cdn.example.com", "X-Trace": "keep",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	transport := outbound["transport"].(map[string]any)
	if transport["type"] != "ws" || transport["host"] != nil {
		t.Fatalf("WebSocket transport changed: %+v", transport)
	}
	headers := transport["headers"].(map[string]any)
	if len(headers) != 2 || headers["host"] != "cdn.example.com" || headers["X-Trace"] != "keep" {
		t.Fatalf("WebSocket must keep the original header map: %+v", headers)
	}
}
