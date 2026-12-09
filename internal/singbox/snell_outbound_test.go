package singbox_test

import (
	"testing"

	"vps-node/internal/singbox"
)

func TestProxyToOutboundSnellV6(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-snell", "type": "snell", "server": "snell.example.com", "port": 11080,
		"psk": "ext-snell-psk", "version": 6, "userkey": "11111111-2222-3333-4444-555555555555",
		"mode": "unshaped", "reuse": true,
	})
	if err != nil {
		t.Fatalf("convert snell v6: %v", err)
	}
	if outbound["type"] != "snell" || outbound["server"] != "snell.example.com" ||
		outbound["server_port"] != 11080 || outbound["version"] != 6 || outbound["psk"] != "ext-snell-psk" {
		t.Fatalf("unexpected snell outbound: %+v", outbound)
	}
	if outbound["userkey"] != "11111111-2222-3333-4444-555555555555" || outbound["mode"] != "unshaped" || outbound["reuse"] != true {
		t.Fatalf("snell v6 must carry userkey/mode/reuse: %+v", outbound)
	}
	if _, has := outbound["obfs_mode"]; has {
		t.Fatalf("v6 must not carry v4 obfs options: %+v", outbound)
	}
	if _, has := outbound["tag"]; has {
		t.Fatalf("converter must not set a tag: %+v", outbound)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundSnellV4Obfs(t *testing.T) {
	outbound, err := singbox.ProxyToOutbound(map[string]any{
		"name": "ext-snell", "type": "snell", "server": "snell.example.com", "port": 12345,
		"psk":       "ext-snell-psk",
		"obfs-opts": map[string]any{"mode": "http", "host": "obfs.example.com"},
	})
	if err != nil {
		t.Fatalf("convert snell v4: %v", err)
	}
	if outbound["version"] != 4 {
		t.Fatalf("missing version must default to 4 (mihomo default), got %v", outbound["version"])
	}
	if outbound["obfs_mode"] != "http" || outbound["obfs_host"] != "obfs.example.com" {
		t.Fatalf("v4 obfs-opts must map to obfs_mode/obfs_host: %+v", outbound)
	}
	if _, has := outbound["mode"]; has {
		t.Fatalf("v4 must not carry a mode field: %+v", outbound)
	}
	validateOutbound(t, outbound)
}

func TestProxyToOutboundSnellRequiresFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proxy map[string]any
	}{
		{"missing psk", map[string]any{"type": "snell", "server": "a.com", "port": 1}},
		{"bad version", map[string]any{"type": "snell", "server": "a.com", "port": 1, "psk": "p", "version": 5}},
	} {
		if _, err := singbox.ProxyToOutbound(tc.proxy); err == nil {
			t.Fatalf("%s must return an error", tc.name)
		}
	}
}
