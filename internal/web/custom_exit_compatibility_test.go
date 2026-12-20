package web_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"vps-node/internal/repo"
	"vps-node/internal/subscription"
)

func decodeGeneralSubscription(t *testing.T, body string) string {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		t.Fatalf("decode subscription: %v", err)
	}
	return string(decoded)
}

func routingRules(t *testing.T, body string) []map[string]any {
	t.Helper()
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	rawRules, ok := config["route"].(map[string]any)["rules"].([]any)
	if !ok {
		t.Fatalf("config has no routing rules: %s", body)
	}
	rules := make([]map[string]any, 0, len(rawRules))
	for _, raw := range rawRules {
		rules = append(rules, raw.(map[string]any))
	}
	return rules
}

func TestCustomExitPreviousKeyEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "previous-key-entry")
	entryID := seedSSNode(t, e, cookie, serverID, "previous-key-node", 15001)
	links := []string{
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#Previous",
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#Other",
	}
	sourceID := createLinksCustomNode(t, e, cookie, "previous-key-source", strings.Join(links, "\n"))
	proxy, err := subscription.ParseShareURI(links[0])
	if err != nil {
		t.Fatal(err)
	}
	delete(proxy, "skip-cert-verify")
	previousKey, err := subscription.EntryKey(e.appKey, proxy)
	if err != nil {
		t.Fatal(err)
	}
	entry := customNodeEntry(t, e, cookie, sourceID, "Previous")
	key := entry["key"].(string)
	if entry["previous_key"] != previousKey {
		t.Fatalf("expected previous key %q in %v", previousKey, entry)
	}
	if err := e.repo.UpsertCustomNodeEntryOverride(context.Background(), sourceID, previousKey, "Renamed", "192.0.2.8"); err != nil {
		t.Fatal(err)
	}
	entry = customNodeEntry(t, e, cookie, sourceID, "Renamed")
	if entry["server"] != "192.0.2.8" || entry["has_override"] != true {
		t.Fatalf("previous key override missing: %v", entry)
	}

	userID := e.seedUser(t, "previous-key-user")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create subscription: %d %s", resp.StatusCode, body)
	}
	subPath := extractPath(subscriptionURL(t, body))
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID)+"/custom-nodes", map[string]any{
		"custom_node_ids":     []int64{sourceID},
		"custom_node_entries": []any{map[string]any{"custom_node_id": sourceID, "entry_keys": []string{previousKey}}},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize previous key: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", subPath+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("general subscription: %d %s", resp.StatusCode, body)
	}
	general := decodeGeneralSubscription(t, body)
	if !strings.Contains(general, "Renamed") || !strings.Contains(general, "192.0.2.8") || strings.Contains(general, "node.example") {
		t.Fatalf("previous key whitelist or override failed: %s", general)
	}

	exit := map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": previousKey}
	rulesetID := seedRuleSet(t, e, cookie, "previous-key-policy", []int64{entryID}, exit, []any{
		map[string]any{"exit": exit, "rule_sets": []any{"cn"}},
	})
	agentKey := e.agentKey(t, cookie, serverID)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	if chain := configOutboundByTag(t, body, customExitTag(sourceID, key)); chain == nil || chain["server"] != "192.0.2.8" {
		t.Fatalf("previous key route must use overridden server: %s", body)
	}
	rules := routingRules(t, body)
	if len(rules) != 2 {
		t.Fatalf("expected matching and default routes: %s", body)
	}
	for _, rule := range rules {
		if rule["action"] == "reject" || rule["outbound"] != customExitTag(sourceID, key) {
			t.Fatalf("previous key routes must resolve: %v", rules)
		}
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/custom-nodes/%d/nodes/%s", sourceID, previousKey), map[string]any{
		"name": "Current Name", "server": "192.0.2.9",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update previous override: %d %s", resp.StatusCode, body)
	}
	overrides, err := e.repo.ListCustomNodeEntryOverrides(context.Background(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	currentOverride, ok := overrides[key]
	if len(overrides) != 1 || !ok || currentOverride.ServerOverride != "192.0.2.9" {
		t.Fatalf("override must move to current key: %v", overrides)
	}
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/custom-nodes/%d/nodes/%s", sourceID, previousKey), nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete previous override: %d %s", resp.StatusCode, body)
	}
	overrides, err = e.repo.ListCustomNodeEntryOverrides(context.Background(), sourceID)
	if err != nil || len(overrides) != 0 {
		t.Fatalf("both key overrides must be removed: %v %v", overrides, err)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), map[string]any{
		"name": "previous-key-policy", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": exit, "rules": []any{map[string]any{"exit": exit, "rule_sets": []any{"cn"}}},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("previous key policy update: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get previous key policy: %d %s", resp.StatusCode, body)
	}
	canonicalExit := jsonMap(t, body)["default_exit"].(map[string]any)
	if canonicalExit["entry_key"] != key {
		t.Fatalf("previous key must save canonically: %v", canonicalExit)
	}
}

func TestAmbiguousPreviousKeyDoesNotRoute(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "ambiguous-key-entry")
	entryID := seedSSNode(t, e, cookie, serverID, "ambiguous-key-node", 15002)
	base := "vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&type=httpupgrade&path="
	sourceID := createLinksCustomNode(t, e, cookie, "ambiguous-key-source", base+"/one#One\n"+base+"/two#Two")
	proxy, err := subscription.ParseShareURI(base + "/one#One")
	if err != nil {
		t.Fatal(err)
	}
	proxy["network"] = "httpupgrade"
	delete(proxy, "ws-opts")
	previousKey, err := subscription.EntryKey(e.appKey, proxy)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "ambiguous", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": directExitBody(),
		"rules":        []any{map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": previousKey}, "rule_sets": []any{"cn"}}},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("ambiguous key must not save: %d %s", resp.StatusCode, body)
	}
	storedRules := fmt.Sprintf(`[{"exit":{"type":"custom","custom_node_id":%d,"entry_key":%q},"rule_sets":["cn"]}]`, sourceID, previousKey)
	if _, err := e.repo.CreateRuleSetAndBump(context.Background(), repo.NewRuleSet{
		Name: "stored-ambiguous", Enabled: true, DefaultExit: `{"type":"direct"}`, Rules: storedRules, NodeIDs: []int64{entryID},
	}); err != nil {
		t.Fatal(err)
	}
	agentKey := e.agentKey(t, cookie, serverID)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	rules := routingRules(t, body)
	if len(rules) != 1 || rules[0]["action"] != "reject" || rules[0]["outbound"] != nil {
		t.Fatalf("ambiguous route must reject: %v", rules)
	}
}

func TestUnsupportedNaiveCustomExit(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "naive-entry")
	entryID := seedSSNode(t, e, cookie, serverID, "naive-node", 15003)
	const validNaive = "naive+https://demo:fixture@node.example:443#Naive-Valid"
	const insecureNaive = "naive+quic://demo:fixture@node.example:443?insecure=1#Naive-Insecure"
	sourceID := createLinksCustomNode(t, e, cookie, "naive-source", validNaive+"\n"+insecureNaive)
	valid := customNodeEntry(t, e, cookie, sourceID, "Naive-Valid")
	invalid := customNodeEntry(t, e, cookie, sourceID, "Naive-Insecure")
	if valid["chain_supported"] != true || invalid["chain_supported"] != false {
		t.Fatalf("unexpected Naive support flags: %v %v", valid, invalid)
	}
	invalidKey := invalid["key"].(string)
	validKey := valid["key"].(string)
	exit := map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": invalidKey}
	placeholderID := seedRuleSet(t, e, cookie, "naive-placeholder", []int64{entryID}, directExitBody(), []any{})
	for _, request := range []struct {
		method string
		path   string
		body   map[string]any
	}{
		{"POST", "/api/routing-rulesets", map[string]any{
			"name": "invalid-default", "enabled": true, "node_ids": []int64{entryID}, "default_exit": exit, "rules": []any{},
		}},
		{"PUT", fmt.Sprintf("/api/routing-rulesets/%d", placeholderID), map[string]any{
			"name": "invalid-rule", "enabled": true, "node_ids": []int64{entryID}, "default_exit": directExitBody(),
			"rules": []any{map[string]any{"exit": exit, "rule_sets": []any{"cn"}}},
		}},
	} {
		resp, body := e.do(t, request.method, request.path, request.body, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("unsupported Naive exit must return 422: %d %s", resp.StatusCode, body)
		}
	}
	validExit := map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": validKey}
	resp, body := e.do(t, "DELETE", fmt.Sprintf("/api/routing-rulesets/%d", placeholderID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove placeholder policy: %d %s", resp.StatusCode, body)
	}
	seedRuleSet(t, e, cookie, "valid-naive-default", []int64{entryID}, validExit, []any{})
	agentKey := e.agentKey(t, cookie, serverID)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid Naive config: %d %s", resp.StatusCode, body)
	}
	if chain := configOutboundByTag(t, body, customExitTag(sourceID, validKey)); chain == nil || chain["quic"] != false {
		t.Fatalf("valid Naive route must render: %s", body)
	}
	rules := routingRules(t, body)
	if len(rules) != 1 || rules[0]["action"] == "reject" {
		t.Fatalf("valid Naive default must route: %v", rules)
	}
}

func TestStoredUnsupportedNaiveCustomExitRejects(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "stored-naive-entry")
	entryID := seedSSNode(t, e, cookie, serverID, "stored-naive-node", 15004)
	const link = "naive+https://demo:fixture@node.example:443?allowInsecure=1#Naive-Insecure"
	sourceID := createLinksCustomNode(t, e, cookie, "stored-naive-source", link)
	key := customNodeEntry(t, e, cookie, sourceID, "Naive-Insecure")["key"].(string)
	rulesJSON := fmt.Sprintf(`[{"exit":{"type":"custom","custom_node_id":%d,"entry_key":%q},"rule_sets":["cn"]}]`, sourceID, key)
	defaultJSON := fmt.Sprintf(`{"type":"custom","custom_node_id":%d,"entry_key":%q}`, sourceID, key)
	if _, err := e.repo.CreateRuleSetAndBump(context.Background(), repo.NewRuleSet{
		Name: "stored-invalid-naive", Enabled: true, DefaultExit: defaultJSON, Rules: rulesJSON, NodeIDs: []int64{entryID},
	}); err != nil {
		t.Fatal(err)
	}
	agentKey := e.agentKey(t, cookie, serverID)
	resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	if chain := configOutboundByTag(t, body, customExitTag(sourceID, key)); chain != nil {
		t.Fatalf("unsupported Naive outbound must not render: %s", body)
	}
	rules := routingRules(t, body)
	if len(rules) != 2 {
		t.Fatalf("expected matching and default reject rules: %s", body)
	}
	for _, rule := range rules {
		if rule["action"] != "reject" || rule["outbound"] != nil {
			t.Fatalf("stored invalid Naive routes must reject: %v", rules)
		}
	}
	if config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any); config["route"].(map[string]any)["final"] != "direct" {
		t.Fatalf("reject must stay scoped to the configured policy: %s", body)
	}
}
