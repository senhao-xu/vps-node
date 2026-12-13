//go:build integration && with_quic && with_utls && with_wireguard && with_gvisor

package singbox_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"vps-node/internal/kernel/singbox"
)

// TestRuntimeStartsWithWireGuardEndpoint starts an inbound whose route rule
// points at a wireguard endpoint. wireguard-go binds its UDP socket lazily and
// handshakes on first traffic, so the peer here (127.0.0.1:1, unreachable)
// proves only that the with_wireguard build registers the endpoint type and
// the router accepts endpoint tags in route rules — both fail loudly in a
// build without the wireguard tag ("WireGuard is not included in this build").
func TestRuntimeStartsWithWireGuardEndpoint(t *testing.T) {
	localV4 := netip.MustParsePrefix("172.16.0.2/32")
	config := `{
		"log": {"disabled": true},
		"inbounds": [
			{"type": "socks", "tag": "socks-1", "listen": "127.0.0.1", "listen_port": 39001}
		],
		"endpoints": [
			{
				"type": "wireguard",
				"tag": "warp-1",
				"address": ["` + localV4.String() + `"],
				"private_key": "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
				"mtu": 1280,
				"peers": [
					{
						"address": "127.0.0.1",
						"port": 39002,
						"public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
						"allowed_ips": ["0.0.0.0/0", "::/0"],
						"reserved": [1, 2, 3]
					}
				]
			}
		],
		"outbounds": [{"type": "direct", "tag": "direct"}],
		"route": {
			"final": "direct",
			"rules": [{"inbound": ["socks-1"], "outbound": "warp-1"}]
		},
		"experimental": {"cache_file": {"enabled": false}}
	}`
	runtime := singbox.NewRuntime()
	if err := runtime.Start([]byte(config), nil); err != nil {
		t.Fatalf("start embedded sing-box with wireguard endpoint: %v", err)
	}
	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestRuntimeStartsWithWarpResolveAndRejectRules(t *testing.T) {
	config := `{
		"log": {"disabled": true},
		"dns": {
			"servers": [{"type": "local", "tag": "dns-direct"}],
			"final": "dns-direct"
		},
		"inbounds": [
			{"type": "socks", "tag": "socks-1", "listen": "127.0.0.1", "listen_port": 39003}
		],
		"outbounds": [{"type": "direct", "tag": "direct"}],
		"route": {
			"final": "direct",
			"default_domain_resolver": {"server": "dns-direct"},
			"rules": [
				{"inbound": ["socks-1"], "action": "resolve"},
				{"inbound": ["socks-1"], "ip_is_private": true, "outbound": "direct"},
				{"inbound": ["socks-1"], "action": "reject"}
			]
		}
	}`
	runtime := singbox.NewRuntime()
	if err := runtime.Start([]byte(config), nil); err != nil {
		t.Fatalf("start embedded sing-box with resolve/reject rules: %v", err)
	}
	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestStartEphemeralWarpEndpoint(t *testing.T) {
	// Canceled context must abort before starting an instance.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := singbox.StartEphemeralWarpEndpoint(canceledCtx, singbox.WarpProbeEndpoint{
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context must abort early, got %v", err)
	}

	// Empty PeerAddress / zero PeerPort / zero MTU must apply defaults cleanly.
	dial, cleanup, err := singbox.StartEphemeralWarpEndpoint(context.Background(), singbox.WarpProbeEndpoint{
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		Reserved:      []int{1, 2, 3},
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	})
	if err != nil {
		t.Fatalf("start ephemeral warp endpoint with defaults: %v", err)
	}
	if dial == nil || cleanup == nil {
		t.Fatal("dial and cleanup must be non-nil")
	}
	cleanup()
	// Double cleanup must be safe.
	cleanup()
}
