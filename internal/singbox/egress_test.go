package singbox

import (
	"encoding/json"
	"strings"
	"testing"
)

func egressNodeWithPolicy(t *testing.T, policy string) (map[string]any, error) {
	t.Helper()
	entry := Node{ID: 7, Protocol: ProtocolShadowsocks, Port: 11001,
		Settings: map[string]any{
			"cipher": SSMethod2022Aes128Gcm,
		}}
	if policy != "" {
		var egress map[string]any
		if err := json.Unmarshal([]byte(policy), &egress); err != nil {
			t.Fatalf("test policy must decode: %v", err)
		}
		entry.Settings["egress"] = egress
	}
	entry.Secret = map[string]any{"password": "pw"}
	return Render([]byte("00000000000000000000000000000000"), []Node{entry}, nil, []WarpExit{{
		EntryNodeID:   7,
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		Reserved:      []int{1, 2, 3},
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
		PeerAddress:   "engage.cloudflareclient.com",
		PeerPort:      2408,
		MTU:           egressDefaultMTU,
	}})
}

func TestRenderEgressOrderedRules(t *testing.T) {
	// cn → direct first, then openai + custom domains + geoip us → warp;
	// everything else follows default_exit = direct.
	config, err := egressNodeWithPolicy(t, `{
		"default_exit": "direct",
		"rules": [
			{"exit": "direct", "rule_sets": ["cn"]},
			{"exit": "warp", "rule_sets": ["openai"], "domains_suffix": ["example.ai"], "geoip": ["us"], "ip_cidr": ["173.245.48.0/20"]}
		]
	}`)
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	ruleSets := config["route"].(map[string]any)["rule_set"].([]map[string]any)
	if len(ruleSets) != 3 {
		t.Fatalf("expected 3 shared rule sets (cn, openai, us), got %d", len(ruleSets))
	}
	tags := map[string]bool{}
	for _, set := range ruleSets {
		tags[set["tag"].(string)] = true
		if set["type"] != "remote" || set["download_detour"] != "direct" {
			t.Fatalf("rule sets must be remote via direct: %+v", set)
		}
	}
	for _, want := range []string{"egress-geosite-cn", "egress-geosite-openai", "egress-geoip-us"} {
		if !tags[want] {
			t.Fatalf("missing rule set %q: %+v", want, ruleSets)
		}
	}

	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 3 {
		t.Fatalf("expected resolve + 2 egress rules (default direct = no catch-all), got %d: %+v", len(rules), rules)
	}
	if rules[0]["action"] != "resolve" || rules[0]["inbound"].([]string)[0] != "shadowsocks-7" {
		t.Fatalf("ip matchers must prepend inbound-scoped resolve rule: %+v", rules[0])
	}
	first := rules[1]
	if first["outbound"] != "direct" || first["rule_set"].([]string)[0] != "egress-geosite-cn" {
		t.Fatalf("cn rule must be first and direct: %+v", first)
	}
	second := rules[2]
	if second["outbound"] != "warp-7" {
		t.Fatalf("openai rule must route to warp: %+v", second)
	}
	setRefs := second["rule_set"].([]string)
	if len(setRefs) != 2 || setRefs[0] != "egress-geosite-openai" || setRefs[1] != "egress-geoip-us" {
		t.Fatalf("openai rule must reference geosite + geoip sets: %+v", second)
	}
	if second["domain_suffix"].([]string)[0] != "example.ai" || second["ip_cidr"].([]string)[0] != "173.245.48.0/20" {
		t.Fatalf("openai rule must carry domain + cidr matchers: %+v", second)
	}

	// IP matchers require a DNS resolver for domain-based connections.
	dns, ok := config["dns"].(map[string]any)
	if !ok {
		t.Fatal("ip matchers must render a dns block")
	}
	servers := dns["servers"].([]map[string]any)
	if servers[0]["type"] != "local" || servers[0]["tag"] != "dns-direct" {
		t.Fatalf("unexpected dns server: %+v", servers)
	}
	if _, hasServer := servers[0]["server"]; hasServer {
		t.Fatalf("local dns server must not hardcode IPv4 server address: %+v", servers[0])
	}
	route := config["route"].(map[string]any)
	if route["default_domain_resolver"].(map[string]any)["server"] != "dns-direct" {
		t.Fatalf("route must carry default_domain_resolver: %+v", route)
	}
}

func TestRenderEgressDefaultWarpCatchAll(t *testing.T) {
	// ip_is_private requires resolve + dns so domain-based connections to
	// private targets can match.
	config, err := egressNodeWithPolicy(t, `{
		"default_exit": "warp",
		"rules": [{"exit": "direct", "rule_sets": ["cn"], "ip_is_private": true}]
	}`)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 3 {
		t.Fatalf("expected resolve + cn/private rule + warp catch-all, got %d: %+v", len(rules), rules)
	}
	if rules[0]["action"] != "resolve" {
		t.Fatalf("ip_is_private must prepend resolve rule: %+v", rules[0])
	}
	if rules[1]["ip_is_private"] != true || rules[1]["outbound"] != "direct" {
		t.Fatalf("cn/private rule must be direct: %+v", rules[1])
	}
	if rules[2]["outbound"] != "warp-7" || rules[2]["rule_set"] != nil {
		t.Fatalf("catch-all must route everything else to warp: %+v", rules[2])
	}
	if _, has := config["dns"]; !has {
		t.Fatal("ip_is_private must render dns")
	}

	// Domain-only matchers (geosite) must not force a dns block or resolve rule.
	domainOnly, err := egressNodeWithPolicy(t, `{
		"default_exit": "warp",
		"rules": [{"exit": "direct", "rule_sets": ["cn"]}]
	}`)
	if err != nil {
		t.Fatalf("render domain-only: %v", err)
	}
	if _, has := domainOnly["dns"]; has {
		t.Fatalf("domain-only rules must not render dns: %+v", domainOnly["dns"])
	}
	domainRules := domainOnly["route"].(map[string]any)["rules"].([]map[string]any)
	if len(domainRules) != 2 || domainRules[0]["action"] == "resolve" {
		t.Fatalf("domain-only rules must not emit resolve: %+v", domainRules)
	}
}

func TestRenderEgressEmptyRulesDefaultDirect(t *testing.T) {
	config, err := egressNodeWithPolicy(t, `{"default_exit": "direct", "rules": []}`)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	route := config["route"].(map[string]any)
	if rules, has := route["rules"]; has {
		t.Fatalf("explicit default_exit=direct with empty rules must not emit warp catch-all: %+v", rules)
	}
}

func TestRenderWarpDisabledFailClose(t *testing.T) {
	entryFull := Node{ID: 7, Protocol: ProtocolShadowsocks, Port: 11001,
		Settings: map[string]any{"cipher": SSMethod2022Aes128Gcm},
		Secret:   map[string]any{"password": "pw"}}
	entrySplit := Node{ID: 8, Protocol: ProtocolShadowsocks, Port: 11002,
		Settings: map[string]any{
			"cipher": SSMethod2022Aes128Gcm,
			"egress": map[string]any{
				"default_exit": "warp",
				"rules":        []any{map[string]any{"exit": "direct", "rule_sets": []any{"cn"}}},
			},
		},
		Secret: map[string]any{"password": "pw"}}

	config, err := Render([]byte("00000000000000000000000000000000"), []Node{entryFull, entrySplit}, nil, []WarpExit{
		{EntryNodeID: 7, Disabled: true},
		{EntryNodeID: 8, Disabled: true},
	})
	if err != nil {
		t.Fatalf("render disabled warp: %v", err)
	}
	if _, has := config["endpoints"]; has {
		t.Fatalf("disabled warp must not emit wireguard endpoints: %+v", config["endpoints"])
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 3 {
		t.Fatalf("expected full-reject + cn-direct + split-reject, got %d: %+v", len(rules), rules)
	}
	if rules[0]["action"] != "reject" || rules[0]["outbound"] != nil {
		t.Fatalf("full-tunnel disabled warp must reject: %+v", rules[0])
	}
	if rules[1]["outbound"] != "direct" {
		t.Fatalf("explicit direct rule must remain direct: %+v", rules[1])
	}
	if rules[2]["action"] != "reject" || rules[2]["outbound"] != nil {
		t.Fatalf("split-tunnel warp catch-all must reject when disabled: %+v", rules[2])
	}
}

func TestRenderMultipleWarpNodesDeduplicatesRuleSets(t *testing.T) {
	mkNode := func(id int64, port int) Node {
		return Node{
			ID: id, Protocol: ProtocolShadowsocks, Port: port,
			Settings: map[string]any{
				"cipher": SSMethod2022Aes128Gcm,
				"egress": map[string]any{
					"default_exit": "direct",
					"rules": []any{
						map[string]any{"exit": "direct", "rule_sets": []any{"cn"}},
						map[string]any{"exit": "warp", "rule_sets": []any{"openai"}},
					},
				},
			},
			Secret: map[string]any{"password": "pw"},
		}
	}
	mkWarp := func(id int64) WarpExit {
		return WarpExit{
			EntryNodeID:   id,
			Address:       []string{"172.16.0.2/32"},
			PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
			Reserved:      []int{1, 2, 3},
			PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
			PeerAddress:   "engage.cloudflareclient.com",
			PeerPort:      2408,
			MTU:           egressDefaultMTU,
		}
	}
	config, err := Render(
		[]byte("00000000000000000000000000000000"),
		[]Node{mkNode(7, 11001), mkNode(8, 11002)},
		nil,
		[]WarpExit{mkWarp(7), mkWarp(8)},
	)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	ruleSets := config["route"].(map[string]any)["rule_set"].([]map[string]any)
	if len(ruleSets) != 2 {
		t.Fatalf("overlapping rule sets across nodes must be deduplicated, got %d: %+v", len(ruleSets), ruleSets)
	}
}

// Without an egress policy the binding is a full tunnel: exactly one
// catch-all rule, no rule sets, no dns.
func TestRenderWarpFullTunnelFallback(t *testing.T) {
	config, err := egressNodeWithPolicy(t, "")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, has := config["route"].(map[string]any)["rule_set"]; has {
		t.Fatalf("full tunnel must not carry rule sets: %+v", config["route"].(map[string]any)["rule_set"])
	}
	if _, has := config["dns"]; has {
		t.Fatalf("full tunnel must not carry dns: %+v", config["dns"])
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 1 || rules[0]["outbound"] != "warp-7" {
		t.Fatalf("full tunnel must be a single catch-all: %+v", rules)
	}
}

func TestParseEgressValidation(t *testing.T) {
	bad := []struct {
		name   string
		policy string
	}{
		{"unknown preset", `{"rules":[{"exit":"warp","rule_sets":[" pornography"]}]}`},
		{"unknown geoip", `{"rules":[{"exit":"warp","geoip":["mars"]}]}`},
		{"bad exit", `{"rules":[{"exit":"proxy"}]}`},
		{"bad default", `{"default_exit":"proxy"}`},
		{"no matcher", `{"rules":[{"exit":"warp"}]}`},
		{"not object", `["nope"]`},
	}
	for _, tc := range bad {
		var raw any
		if err := json.Unmarshal([]byte(tc.policy), &raw); err != nil {
			t.Fatalf("%s: fixture must decode: %v", tc.name, err)
		}
		if _, err := ParseEgress(raw); err == nil {
			t.Fatalf("%s: must be rejected", tc.name)
		}
	}

	// A valid policy normalizes presets and round-trips through Normalize.
	var raw any
	_ = json.Unmarshal([]byte(`{
		"default_exit": "warp",
		"rules": [{"exit": "direct", "rule_sets": ["CN"], "ip_is_private": true}]
	}`), &raw)
	egress, err := ParseEgress(raw)
	if err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	if egress.Rules[0].RuleSets[0] != "cn" {
		t.Fatalf("presets must normalize to lowercase: %+v", egress)
	}
	normalized := egress.Normalize()
	buf, _ := json.Marshal(normalized)
	if !strings.Contains(string(buf), `"rule_sets":["cn"]`) {
		t.Fatalf("normalize must emit canonical storage form: %s", buf)
	}
	if !egress.ReferencesWarp() {
		t.Fatal("default warp must count as a warp reference")
	}
	if (Egress{Rules: []EgressRule{{Exit: egressExitDirect, RuleSets: []string{"cn"}}}}).ReferencesWarp() {
		t.Fatal("all-direct egress must not reference warp")
	}
}

func TestRenderWarpEndpointDefaults(t *testing.T) {
	entry := Node{
		ID: 7, Protocol: ProtocolShadowsocks, Port: 11001,
		Settings: map[string]any{"cipher": SSMethod2022Aes128Gcm},
		Secret:   map[string]any{"password": "pw"},
	}
	config, err := Render([]byte("00000000000000000000000000000000"), []Node{entry}, nil, []WarpExit{{
		EntryNodeID:   7,
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	endpoints := config["endpoints"].([]map[string]any)
	if len(endpoints) != 1 {
		t.Fatalf("expected 1 endpoint, got %d", len(endpoints))
	}
	if endpoints[0]["mtu"] != 1280 {
		t.Fatalf("default mtu = %v, want 1280", endpoints[0]["mtu"])
	}
	peers := endpoints[0]["peers"].([]map[string]any)
	if peers[0]["address"] != "engage.cloudflareclient.com" || peers[0]["port"] != 2408 {
		t.Fatalf("default peer = %+v, want engage.cloudflareclient.com:2408", peers[0])
	}
}

func TestRenderRejectsDuplicateAndConflictingEntryNodeIDs(t *testing.T) {
	appKey := []byte("00000000000000000000000000000000")
	entry := Node{
		ID: 7, Protocol: ProtocolShadowsocks, Port: 11001,
		Settings: map[string]any{"cipher": SSMethod2022Aes128Gcm},
		Secret:   map[string]any{"password": "pw"},
	}
	chain := ChainExit{
		EntryNodeID: 7,
		Outbound:    map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1080},
	}
	warp := WarpExit{
		EntryNodeID:   7,
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	}

	if _, err := Render(appKey, []Node{entry}, []ChainExit{chain, chain}, nil); err == nil {
		t.Fatal("duplicate chain EntryNodeID must fail")
	}
	if _, err := Render(appKey, []Node{entry}, nil, []WarpExit{warp, warp}); err == nil {
		t.Fatal("duplicate warp EntryNodeID must fail")
	}
	if _, err := Render(appKey, []Node{entry}, []ChainExit{chain}, []WarpExit{warp}); err == nil {
		t.Fatal("conflicting chain and warp on same EntryNodeID must fail")
	}
}
