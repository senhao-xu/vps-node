package singbox_test

import (
	"testing"

	"vps-node/internal/singbox"
)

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
