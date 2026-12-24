package singbox_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	kernelsingbox "vps-node/internal/kernel/singbox"
	"vps-node/internal/singbox"
)

func TestRenderOmitsUnauthorizedHTTPAndSOCKS(t *testing.T) {
	nodes := []singbox.Node{
		{ID: 1, Protocol: singbox.ProtocolHTTP, Port: 10001},
		{ID: 2, Protocol: singbox.ProtocolSocks, Port: 10002},
		{ID: 3, Protocol: singbox.ProtocolHTTP, Port: 10003, Users: []singbox.User{{ID: 1, UUID: "p1"}}},
		{ID: 4, Protocol: singbox.ProtocolSocks, Port: 10004, Relays: []singbox.Relay{{EntryServerID: 8}}},
		{ID: 5, Protocol: singbox.ProtocolShadowsocks, Port: 10005, Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm}},
		{ID: 6, Protocol: singbox.ProtocolShadowsocks, Port: 10006, Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm}, Users: []singbox.User{{ID: 1, UUID: "u1"}}},
	}
	config, err := singbox.Render(testAppKey, nodes, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbounds := config["inbounds"].([]map[string]any)
	if len(inbounds) != 3 {
		t.Fatalf("expected authorized HTTP, relay-only SOCKS and authorized SS (omitting empty SS), got %+v", inbounds)
	}
	for i, tag := range []string{"http-3", "socks-4", "shadowsocks-6"} {
		if inbounds[i]["tag"] != tag {
			t.Fatalf("inbound %d tag = %v, want %s", i, inbounds[i]["tag"], tag)
		}
	}
	outbounds := config["outbounds"].([]map[string]any)
	if len(outbounds) != 1 || outbounds[0]["tag"] != "direct" {
		t.Fatalf("unauthorized inbounds must contribute nothing beyond direct, got %+v", outbounds)
	}
	if _, has := config["route"].(map[string]any)["rules"]; has {
		t.Fatal("no route rules must render without rulesets")
	}
}

func TestRenderRejectsManagedShadowsocksChaChaWithoutChangingNode(t *testing.T) {
	for _, credentials := range []string{"empty", "user", "relay"} {
		t.Run(credentials, func(t *testing.T) {
			node := singbox.Node{ID: 13, Protocol: singbox.ProtocolShadowsocks, Port: 8390, Settings: map[string]any{"cipher": singbox.SSMethod2022Chacha20}, Secret: map[string]any{"password": "original-key"}}
			if credentials == "user" {
				node.Users = []singbox.User{{ID: 1, UUID: "uuid-1"}}
			} else if credentials == "relay" {
				node.Relays = []singbox.Relay{{EntryServerID: 3}}
			}
			_, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
			if !errors.Is(err, singbox.ErrUnrenderable) || !strings.Contains(err.Error(), "node 13") || !strings.Contains(err.Error(), singbox.SSMethod2022Chacha20) {
				t.Fatalf("unsupported managed cipher must fail clearly, got %v", err)
			}
			if node.Settings["cipher"] != singbox.SSMethod2022Chacha20 || node.Secret["password"] != "original-key" {
				t.Fatal("rendering must not replace the stored cipher or server credential")
			}
		})
	}
}

func TestSupportedManagedShadowsocksMethodsStartMultiUserRuntime(t *testing.T) {
	for _, cipher := range []string{singbox.SSMethod2022Aes128Gcm, singbox.SSMethod2022Aes256Gcm} {
		t.Run(cipher, func(t *testing.T) {
			node := singbox.Node{ID: 11, Protocol: singbox.ProtocolShadowsocks, Settings: map[string]any{"cipher": cipher}, Users: []singbox.User{{ID: 1, UUID: "uuid-1"}, {ID: 2, UUID: "uuid-2"}}, Relays: []singbox.Relay{{EntryServerID: 3}}}
			config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
			if err != nil {
				t.Fatalf("render supported cipher: %v", err)
			}
			config["log"] = map[string]any{"disabled": true}
			body, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			runtime := kernelsingbox.NewRuntime()
			if err := runtime.Start(body, nil); err != nil {
				t.Fatalf("embedded multi-user runtime rejected %s: %v", cipher, err)
			}
			if err := runtime.Stop(); err != nil {
				t.Fatalf("stop: %v", err)
			}
		})
	}
}

func TestExternalShadowsocksChaChaOutboundStillStarts(t *testing.T) {
	password, err := singbox.DeriveSSPassword(testAppKey, 7, "external", singbox.SSMethod2022Chacha20)
	if err != nil {
		t.Fatalf("external credential derivation: %v", err)
	}
	outbound, err := singbox.ProxyToOutbound(map[string]any{"type": "ss", "server": "127.0.0.1", "port": 8388, "cipher": singbox.SSMethod2022Chacha20, "password": password})
	if err != nil {
		t.Fatalf("convert external ChaCha: %v", err)
	}
	body, err := json.Marshal(map[string]any{"log": map[string]any{"disabled": true}, "outbounds": []any{outbound}})
	if err != nil {
		t.Fatal(err)
	}
	runtime := kernelsingbox.NewRuntime()
	if err := runtime.Start(body, nil); err != nil {
		t.Fatalf("external ChaCha client must remain supported: %v", err)
	}
	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
