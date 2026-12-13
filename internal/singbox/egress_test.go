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
	if len(rules) != 2 {
		t.Fatalf("expected exactly the 2 egress rules (default direct = no catch-all), got %d", len(rules))
	}
	first := rules[0]
	if first["outbound"] != "direct" || first["rule_set"].([]string)[0] != "egress-geosite-cn" {
		t.Fatalf("cn rule must be first and direct: %+v", first)
	}
	second := rules[1]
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
	if servers[0]["tag"] != "dns-direct" || servers[0]["server"] != "1.1.1.1" {
		t.Fatalf("unexpected dns server: %+v", servers)
	}
	route := config["route"].(map[string]any)
	if route["default_domain_resolver"].(map[string]any)["server"] != "dns-direct" {
		t.Fatalf("route must carry default_domain_resolver: %+v", route)
	}
}

func TestRenderEgressDefaultWarpCatchAll(t *testing.T) {
	config, err := egressNodeWithPolicy(t, `{
		"default_exit": "warp",
		"rules": [{"exit": "direct", "rule_sets": ["cn"], "ip_is_private": true}]
	}`)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rules := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rules) != 2 {
		t.Fatalf("expected cn rule + warp catch-all, got %d", len(rules))
	}
	if rules[0]["ip_is_private"] != true || rules[0]["outbound"] != "direct" {
		t.Fatalf("cn/private rule must be direct: %+v", rules[0])
	}
	if rules[1]["outbound"] != "warp-7" || rules[1]["rule_set"] != nil {
		t.Fatalf("catch-all must route everything else to warp: %+v", rules[1])
	}
	// Domain-only matchers (geosite) must not force a dns block.
	if _, has := config["dns"]; has {
		t.Fatalf("domain-only rules must not render dns: %+v", config["dns"])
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
