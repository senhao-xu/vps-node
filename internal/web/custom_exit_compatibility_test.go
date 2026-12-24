package web_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"vps-node/internal/repo"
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
