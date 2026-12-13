package singbox_test

import (
	"encoding/json"
	"testing"

	kernelsingbox "vps-node/internal/kernel/singbox"
	"vps-node/internal/singbox"
)

func TestRenderSnellInbound(t *testing.T) {
	node := singbox.Node{
		ID:       81,
		Name:     "hk-snell",
		Protocol: singbox.ProtocolSnell,
		Port:     11080,
		Settings: map[string]any{},
		Secret:   map[string]any{"psk": "snell-shared-psk"},
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}, {ID: 2, UUID: "uuid-2"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "snell" || inbound["tag"] != "snell-81" ||
		inbound["listen"] != "::" || inbound["listen_port"] != 11080 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	if inbound["version"] != 6 {
		t.Fatalf("managed snell must render version 6, got %v", inbound["version"])
	}
	if inbound["psk"] != "snell-shared-psk" {
		t.Fatalf("psk must come from the node secret, got %v", inbound["psk"])
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	if users[0]["name"] != "u-1" || users[0]["userkey"] != "uuid-1" ||
		users[1]["name"] != "u-2" || users[1]["userkey"] != "uuid-2" {
		t.Fatalf("snell users must use u-<id> names and uuids as userkeys, got %+v", users)
	}
	if _, has := inbound["mode"]; has {
		t.Fatalf("mode must be omitted when unset (sing-box default): %+v", inbound)
	}
	if _, has := inbound["tls"]; has {
		t.Fatalf("snell has no TLS layer: %+v", inbound)
	}
}

func TestRenderSnellModeOmissionRules(t *testing.T) {
	node := singbox.Node{
		ID:       82,
		Protocol: singbox.ProtocolSnell,
		Port:     11081,
		Secret:   map[string]any{"psk": "snell-shared-psk"},
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	for _, mode := range []string{"", singbox.SnellModeDefault} {
		node.Settings = map[string]any{"mode": mode}
		config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
		if err != nil {
			t.Fatalf("render mode %q: %v", mode, err)
		}
		if _, has := config["inbounds"].([]map[string]any)[0]["mode"]; has {
			t.Fatalf("mode %q must not be rendered: %+v", mode, node.Settings)
		}
	}
	node.Settings = map[string]any{"mode": singbox.SnellModeUnshaped}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if got := config["inbounds"].([]map[string]any)[0]["mode"]; got != singbox.SnellModeUnshaped {
		t.Fatalf("non-default mode must be rendered, got %v", got)
	}
}

func TestRenderSnellWithoutUsersSkipped(t *testing.T) {
	node := singbox.Node{
		ID:       83,
		Protocol: singbox.ProtocolSnell,
		Port:     11082,
		Secret:   map[string]any{"psk": "snell-shared-psk"},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if inbounds := config["inbounds"].([]map[string]any); len(inbounds) != 0 {
		t.Fatalf("a snell node without users/relays must be skipped (fail-closed), got %+v", inbounds)
	}

	node.Users = []singbox.User{{ID: 1, UUID: "uuid-1"}}
	config, err = singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render with users: %v", err)
	}
	inbounds := config["inbounds"].([]map[string]any)
	if len(inbounds) != 1 {
		t.Fatalf("a snell node with users must render, got %+v", inbounds)
	}
	if _, has := inbounds[0]["users"]; !has {
		t.Fatalf("rendered snell inbound must carry its users: %+v", inbounds[0])
	}

	noPSK := singbox.Node{
		ID: 84, Protocol: singbox.ProtocolSnell, Port: 11083,
		Users: []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	if _, err := singbox.Render(testAppKey, []singbox.Node{noPSK}, nil, nil, nil); err == nil {
		t.Fatal("expected error for missing snell psk")
	}
}

func TestDeriveRelayUserkeyDeterministicAndDisjoint(t *testing.T) {
	k1 := singbox.DeriveRelayUserkey(testAppKey, 7, 3)
	if k1 != singbox.DeriveRelayUserkey(testAppKey, 7, 3) {
		t.Fatal("same inputs must derive the same relay userkey")
	}
	if len(k1) != 32 {
		t.Fatalf("relay userkey must be 32 hex characters, got %q", k1)
	}
	if k1 == singbox.DeriveRelayUserkey(testAppKey, 7, 4) {
		t.Fatal("different entry servers must derive different relay userkeys")
	}
	if k1 == singbox.DeriveRelayUserkey(testAppKey, 8, 3) {
		t.Fatal("different exit nodes must derive different relay userkeys")
	}
	if k1 == singbox.DeriveRelayPassword(testAppKey, 7, 3) {
		t.Fatal("userkey and password domains must never collide for the same pair")
	}
	if k1 == singbox.DeriveRelayUUID(testAppKey, 7, 3) {
		t.Fatal("userkey and uuid domains must never collide for the same pair")
	}
}

func TestRenderSnellRelayUser(t *testing.T) {
	node := singbox.Node{
		ID:       85,
		Protocol: singbox.ProtocolSnell,
		Port:     11084,
		Secret:   map[string]any{"psk": "snell-shared-psk"},
		Relays:   []singbox.Relay{{EntryServerID: 3}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	users := config["inbounds"].([]map[string]any)[0]["users"].([]map[string]any)
	if len(users) != 1 {
		t.Fatalf("expected the relay pseudo user only, got %+v", users)
	}
	if users[0]["name"] != singbox.RelayUserName(3) || users[0]["userkey"] != singbox.DeriveRelayUserkey(testAppKey, 85, 3) {
		t.Fatalf("snell relay user mismatch: %+v", users[0])
	}
}

func TestRenderChainSnell(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolSnell, Port: 11080,
		Settings: map[string]any{"mode": singbox.SnellModeUnsafeRaw},
		Secret:   map[string]any{"psk": "exit-snell-psk"},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry}, []singbox.ExitOutbound{{Target: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}, EntryServerID: 3, Exit: exit, DialAddress: "exit.example.com"}}, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	chain := config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "snell" || chain["tag"] != "exit-managed-2" ||
		chain["server"] != "exit.example.com" || chain["server_port"] != 11080 {
		t.Fatalf("unexpected snell chain outbound: %+v", chain)
	}
	if chain["version"] != 6 || chain["psk"] != "exit-snell-psk" {
		t.Fatalf("snell chain must speak v6 with the exit psk: %+v", chain)
	}
	if chain["userkey"] != singbox.DeriveRelayUserkey(testAppKey, 2, 3) {
		t.Fatalf("snell chain userkey mismatch: %+v", chain)
	}
	if chain["mode"] != singbox.SnellModeUnsafeRaw {
		t.Fatalf("snell chain must mirror the exit mode: %+v", chain)
	}
	if _, has := chain["tls"]; has {
		t.Fatalf("snell chain must not carry a tls block: %+v", chain)
	}

	exit.Settings = map[string]any{}
	config, err = singbox.Render(testAppKey, []singbox.Node{entry}, []singbox.ExitOutbound{{Target: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}, EntryServerID: 3, Exit: exit, DialAddress: "exit.example.com"}}, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}}})
	if err != nil {
		t.Fatalf("render default-mode chain: %v", err)
	}
	chain = config["outbounds"].([]map[string]any)[1]
	if _, has := chain["mode"]; has {
		t.Fatalf("default mode must be omitted on the chain outbound: %+v", chain)
	}

	broken := exit
	broken.Secret = map[string]any{}
	if _, err := singbox.Render(testAppKey, []singbox.Node{entry}, []singbox.ExitOutbound{{Target: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}, EntryServerID: 3, Exit: broken, DialAddress: "exit.example.com"}}, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}}}); err == nil {
		t.Fatal("expected error for a snell exit without psk")
	}
}

func TestRenderedSnellOutboundParses(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolSnell, Port: 11080,
		Settings: map[string]any{"mode": singbox.SnellModeUnshaped},
		Secret:   map[string]any{"psk": "exit-snell-psk"},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry}, []singbox.ExitOutbound{{Target: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}, EntryServerID: 3, Exit: exit, DialAddress: "203.0.113.77"}}, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2}}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := kernelsingbox.Validate(body); err != nil {
		t.Fatalf("embedded sing-box rejected the snell chain config: %v", err)
	}
}
