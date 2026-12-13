package singbox_test

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"vps-node/internal/singbox"
)

func testRealityKey(t *testing.T) (privateB64, publicB64 string) {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("x25519: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(key.Bytes()),
		base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
}

// managedExit builds an ExitOutbound for a managed exit node.
func managedExit(entryServerID int64, exit singbox.Node, dial string) singbox.ExitOutbound {
	return singbox.ExitOutbound{
		Target:        singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: exit.ID},
		EntryServerID: entryServerID,
		Exit:          exit,
		DialAddress:   dial,
	}
}

// rulesetDefault renders one ruleset bound to the given node ids whose default
// exit is the given target.
func rulesetDefault(id int64, nodeIDs []int64, target singbox.ExitTarget) singbox.RuleSetRender {
	tags := make([]string, 0, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		tags = append(tags, "shadowsocks-"+itoa(nodeID))
	}
	return singbox.RuleSetRender{RulesetID: id, InboundTags: tags, DefaultExit: target}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	digits := ""
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}

func TestRelayCredentialDeterministicAndIsolated(t *testing.T) {
	p1, err := singbox.DeriveRelaySSPassword(testAppKey, 7, 3, singbox.SSMethod2022Aes128Gcm)
	if err != nil {
		t.Fatalf("derive relay ss password: %v", err)
	}
	p2, _ := singbox.DeriveRelaySSPassword(testAppKey, 7, 3, singbox.SSMethod2022Aes128Gcm)
	if p1 != p2 {
		t.Fatal("same inputs must derive the same relay password")
	}
	other, _ := singbox.DeriveRelaySSPassword(testAppKey, 7, 4, singbox.SSMethod2022Aes128Gcm)
	if other == p1 {
		t.Fatal("different entry servers must derive different relay passwords")
	}
	otherNode, _ := singbox.DeriveRelaySSPassword(testAppKey, 8, 3, singbox.SSMethod2022Aes128Gcm)
	if otherNode == p1 {
		t.Fatal("different exit nodes must derive different relay passwords")
	}

	u1 := singbox.DeriveRelayUUID(testAppKey, 7, 3)
	if u1 != singbox.DeriveRelayUUID(testAppKey, 7, 3) {
		t.Fatal("relay uuid must be deterministic")
	}
	if u1 == singbox.DeriveRelayUUID(testAppKey, 7, 4) {
		t.Fatal("relay uuid must differ per entry server")
	}
	pw := singbox.DeriveRelayPassword(testAppKey, 7, 3)
	if pw != singbox.DeriveRelayPassword(testAppKey, 7, 3) || len(pw) != 32 {
		t.Fatalf("relay password must be a deterministic 32-char hex, got %q", pw)
	}
}

func TestRenderExitShadowsocks(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolShadowsocks, Port: 20002,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
		Secret:   map[string]any{"password": "exit-server-key"},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	outbounds := config["outbounds"].([]map[string]any)
	if len(outbounds) != 2 {
		t.Fatalf("expected direct + exit outbound, got %d", len(outbounds))
	}
	chain := outbounds[1]
	if chain["type"] != "shadowsocks" || chain["tag"] != "exit-managed-2" ||
		chain["server"] != "exit.example.com" || chain["server_port"] != 20002 ||
		chain["method"] != singbox.SSMethod2022Aes128Gcm {
		t.Fatalf("unexpected exit outbound: %+v", chain)
	}
	relayKey, _ := singbox.DeriveRelaySSPassword(testAppKey, 2, 3, singbox.SSMethod2022Aes128Gcm)
	want := singbox.CombineSSClientPassword(singbox.SSMethod2022Aes128Gcm, "exit-server-key", relayKey)
	if chain["password"] != want {
		t.Fatalf("exit password must be server:relay combined, got %v want %v", chain["password"], want)
	}

	route := config["route"].(map[string]any)
	if route["final"] != "direct" {
		t.Fatalf("route final must stay direct: %+v", route)
	}
	rules := route["rules"].([]map[string]any)
	if len(rules) != 1 {
		t.Fatalf("expected one default exit rule, got %v", rules)
	}
	inboundTags := rules[0]["inbound"].([]string)
	if len(inboundTags) != 1 || inboundTags[0] != "shadowsocks-1" || rules[0]["outbound"] != "exit-managed-2" {
		t.Fatalf("unexpected route rule: %+v", rules[0])
	}
}

func TestRenderExitVLESS(t *testing.T) {
	privateKey, publicKey := testRealityKey(t)
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolVLESS, Port: 443,
		Settings: map[string]any{"reality_settings": map[string]any{"server_name": "a.com"}},
		Secret:   map[string]any{"private_key": privateKey},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolVLESS, Port: 443,
		Settings: map[string]any{"reality_settings": map[string]any{"server_name": "exit.com", "short_id": "abcd1234"}},
		Secret:   map[string]any{"private_key": privateKey},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	chain := config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "vless" || chain["flow"] != "xtls-rprx-vision" {
		t.Fatalf("unexpected vless outbound: %+v", chain)
	}
	if chain["uuid"] != singbox.DeriveRelayUUID(testAppKey, 2, 3) {
		t.Fatalf("relay uuid mismatch: %+v", chain)
	}
	tlsMap := chain["tls"].(map[string]any)
	if tlsMap["server_name"] != "exit.com" {
		t.Fatalf("tls server_name must come from the exit node, got %+v", tlsMap)
	}
	reality := tlsMap["reality"].(map[string]any)
	if reality["public_key"] != publicKey {
		t.Fatalf("public key must be derived from the exit private key: %v != %s", reality["public_key"], publicKey)
	}
	if reality["short_id"] != "abcd1234" {
		t.Fatalf("short id mismatch: %+v", reality)
	}
	utls := tlsMap["utls"].(map[string]any)
	if utls["enabled"] != true || utls["fingerprint"] != "chrome" {
		t.Fatalf("reality client outbound requires tls.utls, got %+v", tlsMap["utls"])
	}
}

func TestRenderExitHysteria2AndAnyTLS(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	hy2Exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolHysteria2, Port: 8443,
		Settings: map[string]any{
			"tls":  map[string]any{"server_name": "hy2.example.com"},
			"obfs": map[string]any{"open": true, "type": "salamander", "password": "obfs-secret"},
		},
		Secret: map[string]any{"certificate": "-----BEGIN CERTIFICATE-----\nc1\n-----END CERTIFICATE-----"},
	}
	anyExit := singbox.Node{
		ID: 3, Protocol: singbox.ProtocolAnyTLS, Port: 9443,
		Settings: map[string]any{"tls": map[string]any{"server_name": "any.example.com"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, hy2Exit, "hy2.exit.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render hy2 exit: %v", err)
	}
	chain := config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "hysteria2" || chain["password"] != singbox.DeriveRelayPassword(testAppKey, 2, 3) {
		t.Fatalf("unexpected hy2 exit outbound: %+v", chain)
	}
	tlsMap := chain["tls"].(map[string]any)
	if tlsMap["server_name"] != "hy2.example.com" {
		t.Fatalf("hy2 exit tls mismatch: %+v", tlsMap)
	}
	if cert, ok := tlsMap["certificate"].([]string); !ok || len(cert) != 3 {
		t.Fatalf("exit certificate must be pinned for the relay client, got %+v", tlsMap)
	}
	obfs := chain["obfs"].(map[string]any)
	if obfs["type"] != "salamander" || obfs["password"] != "obfs-secret" {
		t.Fatalf("hy2 exit must carry obfs, got %+v", chain)
	}
	for _, key := range []string{"hop_ports", "mport", "ports"} {
		if _, has := chain[key]; has {
			t.Fatalf("port hopping must not enter exit outbounds: %+v", chain)
		}
	}

	config, err = singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, anyExit, "any.exit.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 3})})
	if err != nil {
		t.Fatalf("render anytls exit: %v", err)
	}
	chain = config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "anytls" || chain["password"] != singbox.DeriveRelayPassword(testAppKey, 3, 3) {
		t.Fatalf("unexpected anytls exit outbound: %+v", chain)
	}
	tlsMap = chain["tls"].(map[string]any)
	if tlsMap["insecure"] != true {
		t.Fatalf("anytls exit without a stored certificate must fall back to insecure, got %+v", tlsMap)
	}
}

func TestRenderExitSocks(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{ID: 2, Protocol: singbox.ProtocolSocks, Port: 1080}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	chain := config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "socks" || chain["tag"] != "exit-managed-2" ||
		chain["server"] != "exit.example.com" || chain["server_port"] != 1080 ||
		chain["username"] != singbox.RelayUserName(3) || chain["password"] != singbox.DeriveRelayPassword(testAppKey, 2, 3) {
		t.Fatalf("unexpected socks exit outbound: %+v", chain)
	}
}

func TestRenderExitHTTP(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	plainExit := singbox.Node{ID: 2, Protocol: singbox.ProtocolHTTP, Port: 8080}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, plainExit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render plain http exit: %v", err)
	}
	chain := config["outbounds"].([]map[string]any)[1]
	if chain["type"] != "http" || chain["tag"] != "exit-managed-2" ||
		chain["server"] != "exit.example.com" || chain["server_port"] != 8080 ||
		chain["username"] != singbox.RelayUserName(3) || chain["password"] != singbox.DeriveRelayPassword(testAppKey, 2, 3) {
		t.Fatalf("unexpected http exit outbound: %+v", chain)
	}
	if _, has := chain["tls"]; has {
		t.Fatalf("a plaintext http exit must not attach tls: %+v", chain)
	}

	tlsExit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolHTTP, Port: 8443,
		Settings: map[string]any{"tls": map[string]any{"server_name": "http.exit.com"}},
		Secret: map[string]any{
			"certificate": "-----BEGIN CERTIFICATE-----\nc1\n-----END CERTIFICATE-----",
			"private_key": "-----BEGIN PRIVATE KEY-----\nk1\n-----END PRIVATE KEY-----",
		},
	}
	config, err = singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, tlsExit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
	if err != nil {
		t.Fatalf("render tls http exit: %v", err)
	}
	chain = config["outbounds"].([]map[string]any)[1]
	tlsMap, ok := chain["tls"].(map[string]any)
	if !ok || tlsMap["enabled"] != true || tlsMap["server_name"] != "http.exit.com" {
		t.Fatalf("tls http exit must carry tls, got %+v", chain)
	}
	if cert, ok := tlsMap["certificate"].([]string); !ok || len(cert) != 3 {
		t.Fatalf("stored exit certificate must be pinned, got %+v", tlsMap)
	}

	// Partial TLS on an HTTP exit (missing private_key or certificate or server_name)
	// stays plaintext on the server side, so the exit outbound must match and omit tls.
	for _, partial := range []singbox.Node{
		{ID: 2, Protocol: singbox.ProtocolHTTP, Port: 8443, Settings: map[string]any{"tls": map[string]any{"server_name": "http.exit.com"}}},
		{ID: 2, Protocol: singbox.ProtocolHTTP, Port: 8443, Settings: map[string]any{"tls": map[string]any{"server_name": "http.exit.com"}}, Secret: map[string]any{"certificate": "cert"}},
		{ID: 2, Protocol: singbox.ProtocolHTTP, Port: 8443, Secret: map[string]any{"certificate": "cert", "private_key": "key"}},
	} {
		config, err = singbox.Render(testAppKey, []singbox.Node{entry},
			[]singbox.ExitOutbound{managedExit(3, partial, "exit.example.com")}, nil,
			[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
		if err != nil {
			t.Fatalf("render partial tls http exit: %v", err)
		}
		chain = config["outbounds"].([]map[string]any)[1]
		if _, has := chain["tls"]; has {
			t.Fatalf("partial tls http exit must omit outbound tls to match server plaintext, got %+v", chain)
		}
	}
}

func TestRenderRelayUsersInjected(t *testing.T) {
	// Exit-side: the inbound carries one relay pseudo user per entry server,
	// and the credential matches what the entry-side outbound derives.
	for _, protocol := range []string{singbox.ProtocolShadowsocks, singbox.ProtocolVLESS, singbox.ProtocolHysteria2, singbox.ProtocolAnyTLS, singbox.ProtocolSocks, singbox.ProtocolHTTP} {
		node := singbox.Node{ID: 9, Protocol: protocol, Port: 9000, Relays: []singbox.Relay{{EntryServerID: 3}}}
		switch protocol {
		case singbox.ProtocolShadowsocks:
			node.Settings = map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm}
		case singbox.ProtocolVLESS:
			privateKey, _ := testRealityKey(t)
			node.Settings = map[string]any{"reality_settings": map[string]any{"server_name": "a.com"}}
			node.Secret = map[string]any{"private_key": privateKey}
		case singbox.ProtocolHysteria2, singbox.ProtocolAnyTLS:
			node.Settings = map[string]any{"tls": map[string]any{"server_name": "a.com"}}
			node.Secret = testTLSSecret
		case singbox.ProtocolSocks, singbox.ProtocolHTTP:
			node.Settings = map[string]any{"tls": map[string]any{"server_name": "a.com"}}
		}
		config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
		if err != nil {
			t.Fatalf("render %s with relay: %v", protocol, err)
		}
		users := config["inbounds"].([]map[string]any)[0]["users"].([]map[string]any)
		if len(users) != 1 {
			t.Fatalf("%s must carry the relay pseudo user, got %+v", protocol, users)
		}
		nameKey := "name"
		if protocol == singbox.ProtocolSocks || protocol == singbox.ProtocolHTTP {
			nameKey = "username"
		}
		if users[0][nameKey] != singbox.RelayUserName(3) {
			t.Fatalf("%s must carry the relay pseudo user, got %+v", protocol, users)
		}
		switch protocol {
		case singbox.ProtocolShadowsocks:
			want, _ := singbox.DeriveRelaySSPassword(testAppKey, 9, 3, singbox.SSMethod2022Aes128Gcm)
			if users[0]["password"] != want {
				t.Fatalf("ss relay password mismatch: %v", users[0])
			}
		case singbox.ProtocolVLESS:
			if users[0]["uuid"] != singbox.DeriveRelayUUID(testAppKey, 9, 3) {
				t.Fatalf("vless relay uuid mismatch: %v", users[0])
			}
		default:
			if users[0]["password"] != singbox.DeriveRelayPassword(testAppKey, 9, 3) {
				t.Fatalf("%s relay password mismatch: %v", protocol, users[0])
			}
		}
	}
}

func TestRenderUnresolvedExitSkipsRule(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	// The ruleset references a managed exit that never resolved (inactive or
	// missing): the rule must be skipped so traffic stays direct.
	config, err := singbox.Render(testAppKey, []singbox.Node{entry}, nil, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 99})})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, has := config["route"].(map[string]any)["rules"]; has {
		t.Fatal("no route rule must be rendered for an unresolved exit target")
	}
}

func TestRenderExitUsesPrebuiltOutbound(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	external := map[string]any{
		"type": "trojan", "server": "ext.example.com", "server_port": 443, "password": "pw",
	}
	target := singbox.ExitTarget{Type: singbox.ExitCustom, CustomNodeID: 1, EntryKey: "abc"}
	config, err := singbox.Render(testAppKey, []singbox.Node{entry},
		[]singbox.ExitOutbound{{Target: target, Outbound: external}}, nil,
		[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, target)})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	outbounds := config["outbounds"].([]map[string]any)
	if len(outbounds) != 2 {
		t.Fatalf("expected direct + exit outbound, got %d", len(outbounds))
	}
	chain := outbounds[1]
	wantTag := "exit-custom-1-abc"
	if chain["type"] != "trojan" || chain["server"] != "ext.example.com" || chain["server_port"] != 443 ||
		chain["password"] != "pw" || chain["tag"] != wantTag {
		t.Fatalf("prebuilt outbound must be used verbatim with an injected tag, got %+v", chain)
	}
	if _, has := external["tag"]; has {
		t.Fatalf("Render must not mutate the caller's outbound map: %+v", external)
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 1 || rules[0]["outbound"] != wantTag {
		t.Fatalf("unexpected route rules: %+v", rules)
	}
	if inboundTags := rules[0]["inbound"].([]string); len(inboundTags) != 1 || inboundTags[0] != "shadowsocks-1" {
		t.Fatalf("unexpected route inbound: %+v", rules[0])
	}
}

func TestRenderSharedExitAcrossRulesets(t *testing.T) {
	// Two rulesets referencing the same managed exit must render exactly one
	// outbound; both default rules point at the shared tag.
	entryA := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	entryB := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolShadowsocks, Port: 10002,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{
		ID: 5, Protocol: singbox.ProtocolShadowsocks, Port: 20002,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{entryA, entryB},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{
			{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 5}},
			{RulesetID: 2, InboundTags: []string{"shadowsocks-2"}, DefaultExit: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 5}},
		})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	outbounds := config["outbounds"].([]map[string]any)
	if len(outbounds) != 2 {
		t.Fatalf("shared exit must dedupe to one outbound, got %d", len(outbounds))
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 2 {
		t.Fatalf("expected one default rule per ruleset, got %+v", rules)
	}
	if rules[0]["outbound"] != "exit-managed-5" || rules[1]["outbound"] != "exit-managed-5" {
		t.Fatalf("both rulesets must reference the shared tag: %+v", rules)
	}
}
