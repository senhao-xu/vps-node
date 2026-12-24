package singbox_test

import (
	"encoding/json"
	"strings"
	"testing"

	"vps-node/internal/singbox"
)

// mustExit decodes an ExitTarget literal through the strict parser.
func mustExit(t *testing.T, raw any) singbox.ExitTarget {
	t.Helper()
	target, err := singbox.ParseExitTarget(raw)
	if err != nil {
		t.Fatalf("parse exit %v: %v", raw, err)
	}
	return target
}

func mustRules(t *testing.T, raw any) []singbox.RuleSetRule {
	t.Helper()
	rules, err := singbox.ParseRuleSetRules(raw)
	if err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	return rules
}

func TestParseExitTargetMatrix(t *testing.T) {
	valid := []any{
		map[string]any{"type": "direct"},
		map[string]any{"type": "warp"},
		map[string]any{"type": "reject"},
		map[string]any{"type": "managed", "node_id": 3},
		map[string]any{"type": "custom", "custom_node_id": 1, "entry_key": strings.Repeat("a", 64)},
	}
	for _, raw := range valid {
		if _, err := singbox.ParseExitTarget(raw); err != nil {
			t.Fatalf("exit %v must be valid: %v", raw, err)
		}
	}
	invalid := []any{
		map[string]any{},
		map[string]any{"type": "proxy"},
		map[string]any{"type": "block"},
		map[string]any{"type": "managed"},
		map[string]any{"type": "managed", "node_id": 0},
		map[string]any{"type": "direct", "node_id": 3},
		map[string]any{"type": "warp", "node_id": 1},
		map[string]any{"type": "reject", "node_id": 1},
		map[string]any{"type": "reject", "custom_node_id": 1},
		map[string]any{"type": "reject", "entry_key": strings.Repeat("a", 64)},
		map[string]any{"type": "custom", "custom_node_id": 1},
		map[string]any{"type": "custom", "custom_node_id": 1, "entry_key": "nothex"},
		map[string]any{"type": "direct", "unknown": 1},
	}
	for _, raw := range invalid {
		if _, err := singbox.ParseExitTarget(raw); err == nil {
			t.Fatalf("exit %v must be rejected", raw)
		}
	}
	// The unknown-type message enumerates every accepted kind.
	_, err := singbox.ParseExitTarget(map[string]any{"type": "proxy"})
	if err == nil || !strings.Contains(err.Error(), `"direct", "managed", "custom", "warp" or "reject"`) {
		t.Fatalf("unknown exit type must name all accepted kinds, got %v", err)
	}
}

func TestParseRuleSetRulesMatrix(t *testing.T) {
	valid := []any{
		map[string]any{
			"exit":           map[string]any{"type": "warp"},
			"domains_suffix": []any{"openai.com", "claude.ai"},
			"rule_sets":      []any{"openai", "cn"},
			"geoip":          []any{"cn"},
			"ip_cidr":        []any{"10.0.0.0/8"},
			"ip_is_private":  true,
		},
		map[string]any{"exit": map[string]any{"type": "managed", "node_id": 2}, "domains_suffix": []any{"example.com"}},
		map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": 1, "entry_key": strings.Repeat("b", 64)}, "rule_sets": []any{"NETFLIX"}},
		map[string]any{"exit": map[string]any{"type": "reject"}, "domains_suffix": []any{"ads.example.com"}},
	}
	rules := mustRules(t, valid)
	if len(rules) != 4 {
		t.Fatalf("expected 4 rules, got %d", len(rules))
	}
	if rules[3].Exit.Type != singbox.ExitReject || rules[3].Exit.NodeID != 0 || rules[3].Exit.CustomNodeID != 0 || rules[3].Exit.EntryKey != "" {
		t.Fatalf("reject exit must carry no target fields: %+v", rules[3].Exit)
	}
	// Presets and CIDRs are canonicalized to the storage form.
	if rules[0].IPCIDR[0] != "10.0.0.0/8" {
		t.Fatalf("cidr must be masked: %+v", rules[0])
	}
	if rules[2].RuleSets[0] != "netflix" {
		t.Fatalf("preset names must be lower-cased: %+v", rules[2])
	}

	invalid := []any{
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}}},                                                 // no matcher
		[]any{map[string]any{"domains_suffix": []any{"a.com"}}},                                                         // no exit
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "domains_suffix": []any{"bad_domain!"}}},         // invalid domain
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "ip_cidr": []any{"10.0.0.0"}}},                   // bare IP
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "rule_sets": []any{"unknown-preset"}}},           // unknown preset
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "geoip": []any{"zz"}}},                           // unknown geoip
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "unknown_matcher": []any{"x"}}},                  // unknown field
		[]any{map[string]any{"exit": map[string]any{"type": "direct"}, "ip_is_private": "yes"}},                         // non-bool
		[]any{map[string]any{"exit": map[string]any{"type": "reject"}}},                                                 // reject without matcher
		[]any{map[string]any{"exit": map[string]any{"type": "reject", "node_id": 1}, "domains_suffix": []any{"a.com"}}}, // reject with target
	}
	for _, raw := range invalid {
		if _, err := singbox.ParseRuleSetRules(raw); err == nil {
			t.Fatalf("rules %v must be rejected", raw)
		}
	}
	// More than 32 rules is rejected.
	many := []any{}
	for i := 0; i < 33; i++ {
		many = append(many, map[string]any{
			"exit":           map[string]any{"type": "warp"},
			"domains_suffix": []any{"a.com"},
		})
	}
	if _, err := singbox.ParseRuleSetRules(many); err == nil {
		t.Fatal("33 rules must be rejected")
	}
}

func TestParseRuleSetRulesCanonicalJSON(t *testing.T) {
	rules := mustRules(t, []any{
		map[string]any{
			"exit":      map[string]any{"type": "warp"},
			"rule_sets": []any{"openai"},
		},
	})
	body, err := json.Marshal(rules)
	if err != nil {
		t.Fatalf("marshal rules: %v", err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal canonical rules: %v", err)
	}
	if len(decoded) != 1 {
		t.Fatalf("expected one canonical rule, got %s", body)
	}
	rule := decoded[0]
	for _, field := range []string{"domains_suffix", "geoip", "ip_cidr"} {
		value, ok := rule[field]
		if !ok {
			t.Fatalf("canonical rule must include %s: %s", field, body)
		}
		items, ok := value.([]any)
		if !ok || len(items) != 0 {
			t.Fatalf("canonical rule %s must be an empty array: %s", field, body)
		}
	}
	if value, ok := rule["ip_is_private"]; !ok || value != false {
		t.Fatalf("canonical rule must include ip_is_private=false: %s", body)
	}
	sets, ok := rule["rule_sets"].([]any)
	if !ok || len(sets) != 1 || sets[0] != "openai" {
		t.Fatalf("canonical rule must keep rule_sets: %s", body)
	}

	empty, err := singbox.ParseRuleSetRules(nil)
	if err != nil {
		t.Fatalf("parse nil rules: %v", err)
	}
	emptyBody, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("marshal nil rules: %v", err)
	}
	if string(emptyBody) != "[]" {
		t.Fatalf("nil rules must marshal as [], got %s", emptyBody)
	}
}

func TestRenderRuleOrderWithRuleSetsAndDNS(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolShadowsocks, Port: 20002,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	rules := mustRules(t, []any{
		map[string]any{
			"exit":           map[string]any{"type": "managed", "node_id": 2},
			"rule_sets":      []any{"openai"},
			"geoip":          []any{"us"},
			"domains_suffix": []any{"openai.com"},
		},
		map[string]any{
			"exit":          map[string]any{"type": "direct"},
			"rule_sets":     []any{"cn"},
			"geoip":         []any{"cn"},
			"ip_is_private": true,
		},
	})
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")},
		&singbox.WarpExit{ServerID: 1, Address: []string{"172.16.0.2/32"}},
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "warp"}), Rules: rules}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	// IP matchers require DNS resolution.
	if _, has := config["dns"]; !has {
		t.Fatal("IP-based matchers must render the dns block")
	}
	if _, has := config["experimental"]; !has {
		t.Fatal("rule sets require the cache_file block")
	}
	route := config["route"].(map[string]any)
	ruleSet := route["rule_set"].([]map[string]any)
	tags := map[string]bool{}
	for _, set := range ruleSet {
		tags[set["tag"].(string)] = true
	}
	want := []string{"ruleset-geosite-openai", "ruleset-geoip-us", "ruleset-geosite-cn", "ruleset-geoip-cn"}
	if len(tags) != len(want) {
		t.Fatalf("expected shared rule-set defs %v, got %v", want, tags)
	}
	for _, tag := range want {
		if !tags[tag] {
			t.Fatalf("missing rule-set def %s in %v", tag, tags)
		}
	}
	rulesRendered := route["rules"].([]map[string]any)
	if len(rulesRendered) != 4 {
		t.Fatalf("expected resolve + 2 rules + default catch-all, got %+v", rulesRendered)
	}
	// Resolve rule precedes IP-matching rules so domain destinations populate DestinationAddresses.
	if rulesRendered[0]["action"] != "resolve" {
		t.Fatalf("expected resolve action before IP matchers, got %+v", rulesRendered[0])
	}
	// First rule: matched traffic exits via the managed node.
	first := rulesRendered[1]
	if first["outbound"] != "exit-managed-2" {
		t.Fatalf("first rule must exit managed, got %+v", first)
	}
	if sets := first["rule_set"].([]string); len(sets) != 2 || sets[0] != "ruleset-geosite-openai" || sets[1] != "ruleset-geoip-us" {
		t.Fatalf("first rule rule_set mismatch: %+v", first)
	}
	// Second rule: CN traffic stays direct.
	second := rulesRendered[2]
	if second["outbound"] != "direct" || second["ip_is_private"] != true {
		t.Fatalf("second rule mismatch: %+v", second)
	}
	// Unmatched traffic follows the warp default.
	last := rulesRendered[3]
	if last["outbound"] != "warp-1" {
		t.Fatalf("default exit must be warp, got %+v", last)
	}
	if inbounds := last["inbound"].([]string); len(inbounds) != 1 || inbounds[0] != "shadowsocks-1" {
		t.Fatalf("default rule must be inbound-scoped: %+v", last)
	}
	if _, has := route["rules"]; has && route["final"] != "direct" {
		t.Fatalf("route final must stay direct: %+v", route)
	}
}

func TestRenderWarpUnavailableFailsClosed(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	rules := mustRules(t, []any{
		map[string]any{"exit": map[string]any{"type": "warp"}, "rule_sets": []any{"openai"}},
		map[string]any{"exit": map[string]any{"type": "direct"}, "domains_suffix": []any{"example.com"}},
	})
	// nil warp (no account bound to the server) + warp default: warp rules
	// reject, direct rules stay active, and the default catch-all rejects too.
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry}, nil, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "warp"}), Rules: rules}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, has := config["endpoints"]; has {
		t.Fatal("no endpoint must render without an account")
	}
	rendered := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rendered) != 3 {
		t.Fatalf("expected rule + direct rule + default catch-all, got %+v", rendered)
	}
	if rendered[0]["action"] != "reject" {
		t.Fatalf("warp rule must fail closed, got %+v", rendered[0])
	}
	if rendered[1]["outbound"] != "direct" {
		t.Fatalf("direct rule must stay active, got %+v", rendered[1])
	}
	if rendered[2]["action"] != "reject" {
		t.Fatalf("warp default must fail closed, got %+v", rendered[2])
	}
}

func TestRenderWarpAvailableWithoutDNS(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	rules := mustRules(t, []any{
		map[string]any{"exit": map[string]any{"type": "warp"}, "domains_suffix": []any{"openai.com"}},
	})
	warp := singbox.WarpExit{
		ServerID: 7,
		Address:  []string{"172.16.0.2/32"},
	}
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry}, nil, &warp,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "direct"}), Rules: rules}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	endpoints := config["endpoints"].([]map[string]any)
	if len(endpoints) != 1 || endpoints[0]["tag"] != "warp-7" {
		t.Fatalf("warp endpoint must carry the server tag, got %+v", endpoints)
	}
	// Domain-only matchers do not need the dns block.
	if _, has := config["dns"]; has {
		t.Fatal("domain-only rules must not render dns")
	}
	rendered := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rendered) != 1 || rendered[0]["outbound"] != "warp-7" {
		t.Fatalf("unexpected rules: %+v", rendered)
	}
	if config["route"].(map[string]any)["final"] != "direct" {
		t.Fatal("direct default must not render a catch-all rule")
	}
}

func TestRenderDefaultExitWarpFullTunnelWhenNoRules(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry}, nil, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "warp"})}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rendered := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rendered) != 1 || rendered[0]["action"] != "reject" {
		t.Fatalf("unavailable warp default must reject all traffic, got %+v", rendered)
	}
	var raw map[string]any
	body, _ := json.Marshal(config["route"])
	_ = json.Unmarshal(body, &raw)
}

func TestRenderRejectRuleEmitsActionWithoutOutbound(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	exit := singbox.Node{
		ID: 2, Protocol: singbox.ProtocolShadowsocks, Port: 20002,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	rules := mustRules(t, []any{
		map[string]any{"exit": map[string]any{"type": "managed", "node_id": 2}, "rule_sets": []any{"openai"}},
		map[string]any{"exit": map[string]any{"type": "reject"}, "domains_suffix": []any{"ads.example.com"}},
		map[string]any{"exit": map[string]any{"type": "direct"}, "rule_sets": []any{"cn"}},
	})
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry},
		[]singbox.ExitOutbound{managedExit(3, exit, "exit.example.com")}, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "direct"}), Rules: rules}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rendered := config["route"].(map[string]any)["rules"].([]map[string]any)
	if len(rendered) != 3 {
		t.Fatalf("reject rules must keep their position, got %+v", rendered)
	}
	// Order is preserved: managed rule, reject rule, direct rule.
	if rendered[0]["outbound"] != "exit-managed-2" {
		t.Fatalf("first rule must stay managed, got %+v", rendered[0])
	}
	reject := rendered[1]
	if reject["action"] != "reject" {
		t.Fatalf("reject rule must render action reject, got %+v", reject)
	}
	if _, has := reject["outbound"]; has {
		t.Fatalf("reject rule must never render an outbound, got %+v", reject)
	}
	if suffixes, ok := reject["domain_suffix"].([]string); !ok || len(suffixes) != 1 || suffixes[0] != "ads.example.com" {
		t.Fatalf("reject rule must keep its matchers, got %+v", reject)
	}
	if inbounds := reject["inbound"].([]string); len(inbounds) != 1 || inbounds[0] != "shadowsocks-1" {
		t.Fatalf("reject rule must be inbound-scoped, got %+v", reject)
	}
	if rendered[2]["outbound"] != "direct" {
		t.Fatalf("rules after a reject rule must stay active, got %+v", rendered[2])
	}
	// Reject contributes no outbound: only direct + the managed exit remain.
	outbounds := config["outbounds"].([]map[string]any)
	if len(outbounds) != 2 || outbounds[0]["tag"] != "direct" || outbounds[1]["tag"] != "exit-managed-2" {
		t.Fatalf("reject must not add an outbound, got %+v", outbounds)
	}
	if _, has := config["endpoints"]; has {
		t.Fatal("reject must not render an endpoint")
	}
}

func TestRenderRejectDefaultExitRendersNoCatchAll(t *testing.T) {
	entry := singbox.Node{
		ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
	}
	rules := mustRules(t, []any{
		map[string]any{"exit": map[string]any{"type": "reject"}, "domains_suffix": []any{"ads.example.com"}},
	})
	// A stored reject default is rejected at save time; if one ever reaches
	// the renderer it degrades to direct instead of blackholing the node.
	config, err := singbox.Render([]byte("00000000000000000000000000000000"), []singbox.Node{entry}, nil, nil,
		[]singbox.RuleSetRender{{RulesetID: 1, InboundTags: []string{"shadowsocks-1"}, DefaultExit: mustExit(t, map[string]any{"type": "reject"}), Rules: rules}})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	route := config["route"].(map[string]any)
	rendered := route["rules"].([]map[string]any)
	if len(rendered) != 1 {
		t.Fatalf("reject default must not render a catch-all, got %+v", rendered)
	}
	if rendered[0]["action"] != "reject" || rendered[0]["domain_suffix"] == nil {
		t.Fatalf("only the reject rule must render, got %+v", rendered[0])
	}
	if route["final"] != "direct" {
		t.Fatalf("unmatched traffic must stay direct, got %+v", route)
	}
}
