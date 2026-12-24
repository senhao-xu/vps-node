package web_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const testExternalSSLink = "ss://aes-128-gcm:ext-secret@203.0.113.9:8388#EXT-SS"

func createLinksCustomNode(t *testing.T, e *testEnv, cookie *http.Cookie, name, content string) int64 {
	t.Helper()
	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": name, "source_type": "links", "content": content,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create custom node %s: %d %s", name, resp.StatusCode, body)
	}
	return int64(jsonMap(t, body)["id"].(float64))
}

func customNodeEntry(t *testing.T, e *testEnv, cookie *http.Cookie, id int64, name string) map[string]any {
	t.Helper()
	resp, body := e.do(t, "GET", "/api/custom-nodes/"+formatID(id)+"/nodes", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("custom entries: %d %s", resp.StatusCode, body)
	}
	for _, raw := range jsonMap(t, body)["entries"].([]any) {
		entry := raw.(map[string]any)
		if entry["name"] == name {
			return entry
		}
	}
	t.Fatalf("entry %q not found: %s", name, body)
	return nil
}

// configOutboundByTag returns the rendered outbound with the given tag, or nil.
func configOutboundByTag(t *testing.T, body, tag string) map[string]any {
	t.Helper()
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	for _, raw := range config["outbounds"].([]any) {
		ob := raw.(map[string]any)
		if ob["tag"] == tag {
			return ob
		}
	}
	return nil
}

// customExitTag is the deterministic outbound tag of a custom exit target.
func customExitTag(sourceID int64, key string) string {
	return fmt.Sprintf("exit-custom-%d-%s", sourceID, key)
}

func seedCustomExitRuleSet(t *testing.T, e *testEnv, cookie *http.Cookie, name string, entryID, sourceID int64, key string) int64 {
	t.Helper()
	rules := []any{map[string]any{
		"exit":      map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": key},
		"rule_sets": []any{"cn"},
	}}
	return seedRuleSet(t, e, cookie, name, []int64{entryID}, directExitBody(), rules)
}

func TestAgentConfigCustomExitRendering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "external-entry")

	sourceID := createLinksCustomNode(t, e, cookie, "external-links", testExternalSSLink+"\n"+
		"trojan://tpass@203.0.113.10:443?sni=t.example.com#EXT-TROJAN")
	ssEntry := customNodeEntry(t, e, cookie, sourceID, "EXT-SS")
	if ssEntry["chain_supported"] != true {
		t.Fatalf("ss entry must be chain_supported: %v", ssEntry)
	}
	key := ssEntry["key"].(string)

	entryID := seedSSNode(t, e, cookie, serverID, "entry-ext", 10001)
	seedCustomExitRuleSet(t, e, cookie, "ext-exit", entryID, sourceID, key)

	agentKey := e.agentKey(t, cookie, serverID)
	resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	tag := customExitTag(sourceID, key)
	chain := configOutboundByTag(t, body, tag)
	if chain == nil {
		t.Fatalf("entry config must render the custom exit outbound: %s", body)
	}
	if chain["type"] != "shadowsocks" || chain["server"] != "203.0.113.9" || int64(chain["server_port"].(float64)) != 8388 {
		t.Fatalf("custom outbound must dial the upstream server/port, got %v", chain)
	}
	if chain["method"] != "aes-128-gcm" || chain["password"] != "ext-secret" {
		t.Fatalf("custom outbound must carry the upstream credentials, got %v", chain)
	}
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	rules := config["route"].(map[string]any)["rules"].([]any)
	if len(rules) != 1 || rules[0].(map[string]any)["outbound"] != tag {
		t.Fatalf("route rule must point at the custom exit outbound: %s", body)
	}

	// Custom exits are not panel agents: no relay pseudo user is injected, and
	// an SS-2022 inbound with neither direct users nor relay users is omitted
	// so sing-box cannot fall back to single-user mode.
	if inbounds := config["inbounds"].([]any); len(inbounds) != 0 {
		t.Fatalf("custom exit must not inject relay users or emit empty ss inbound, got %s", body)
	}
}

func TestAgentConfigCustomExitFallbacks(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "fallback-entry")

	// A subscription source without a fetch cache contributes no entries.
	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(testExternalSSLink + "\n"))))
	}))
	defer upstream.Close()
	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": "no-cache", "source_type": "subscription", "content": upstream.URL,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create subscription source: %d %s", resp.StatusCode, body)
	}
	noCacheID := int64(jsonMap(t, body)["id"].(float64))

	entryID := seedSSNode(t, e, cookie, serverID, "no-cache-entry", 11001)
	seedCustomExitRuleSet(t, e, cookie, "no-cache-rs", entryID, noCacheID, strings.Repeat("a", 64))

	agentKey := e.agentKey(t, cookie, serverID)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	// The unresolvable rule is skipped entirely: only the default direct renders.
	if chain := configOutboundByTag(t, body, customExitTag(noCacheID, strings.Repeat("a", 64))); chain != nil {
		t.Fatalf("no-cache source must fall back to direct: %s", body)
	}
	if hits.Load() != 0 {
		t.Fatalf("config build must not fetch upstream, hits=%d", hits.Load())
	}

	// A links source with a resolvable entry renders the exit. A second node
	// is used because the no-cache ruleset already binds the first one and
	// would win by position.
	sourceID := createLinksCustomNode(t, e, cookie, "live-links", testExternalSSLink)
	key := customNodeEntry(t, e, cookie, sourceID, "EXT-SS")["key"].(string)
	liveEntryID := seedSSNode(t, e, cookie, serverID, "live-entry", 11002)
	rsID := seedCustomExitRuleSet(t, e, cookie, "live-rs", liveEntryID, sourceID, key)

	chainTag := customExitTag(sourceID, key)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if chain := configOutboundByTag(t, body, chainTag); chain == nil {
		t.Fatalf("resolvable entry must render the exit: %s", body)
	}

	// Retargeting the ruleset to a mismatched key → direct fallback.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/routing-rulesets/%d", rsID), map[string]any{
		"name": "live-rs", "enabled": true, "node_ids": []int64{liveEntryID},
		"default_exit": directExitBody(),
		"rules": []any{map[string]any{
			"exit":      map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": strings.Repeat("0", 64)},
			"rule_sets": []any{"cn"},
		}},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retarget key: %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if chain := configOutboundByTag(t, body, chainTag); chain != nil {
		t.Fatalf("mismatched key must fall back to direct: %s", body)
	}

	// Restore the key, then disable the source → fallback.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/routing-rulesets/%d", rsID), map[string]any{
		"name": "live-rs", "enabled": true, "node_ids": []int64{liveEntryID},
		"default_exit": directExitBody(),
		"rules": []any{map[string]any{
			"exit":      map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": key},
			"rule_sets": []any{"cn"},
		}},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore key: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID), map[string]any{"status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable source: %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if chain := configOutboundByTag(t, body, chainTag); chain != nil {
		t.Fatalf("disabled source must fall back to direct: %s", body)
	}

	// Re-enabling the source restores the exit, but removing the line by
	// changing the content changes its key → fallback again.
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID), map[string]any{"status": "active"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable source: %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if chain := configOutboundByTag(t, body, chainTag); chain == nil {
		t.Fatalf("re-enabled source must render the exit: %s", body)
	}
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID), map[string]any{
		"content": "ss://aes-128-gcm:other-secret@203.0.113.11:8388#EXT-SS-MOVED",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replace content: %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if chain := configOutboundByTag(t, body, chainTag); chain != nil {
		t.Fatalf("removed line must fall back to direct: %s", body)
	}
}

func TestRuleSetCustomExitValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "validation-entry")

	sourceID := createLinksCustomNode(t, e, cookie, "validation-links", testExternalSSLink)
	key := customNodeEntry(t, e, cookie, sourceID, "EXT-SS")["key"].(string)

	disabledID := createLinksCustomNode(t, e, cookie, "disabled-links", testExternalSSLink)
	resp, body := e.do(t, "PUT", "/api/custom-nodes/"+formatID(disabledID), map[string]any{"status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable source: %d %s", resp.StatusCode, body)
	}

	entryID := seedSSNode(t, e, cookie, serverID, "v-node", 13000)
	badRules := []any{
		map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": 99999, "entry_key": key}, "rule_sets": []any{"cn"}},
		map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": disabledID, "entry_key": key}, "rule_sets": []any{"cn"}},
		map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": "not-a-key"}, "rule_sets": []any{"cn"}},
		map[string]any{"exit": map[string]any{"type": "custom", "custom_node_id": sourceID}, "rule_sets": []any{"cn"}},
	}
	for i, rule := range badRules {
		resp, body := e.do(t, "POST", "/api/routing-rulesets", map[string]any{
			"name": fmt.Sprintf("bad-%d", i), "enabled": true, "node_ids": []int64{entryID},
			"default_exit": directExitBody(), "rules": []any{rule},
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("bad custom rule %d must be 422 validation, got %d %s", i, resp.StatusCode, body)
		}
	}

	// The valid target saves and echoes.
	rulesetID := seedCustomExitRuleSet(t, e, cookie, "good", entryID, sourceID, key)
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get ruleset: %d %s", resp.StatusCode, body)
	}
	detail := jsonMap(t, body)
	rule := detail["rules"].([]any)[0].(map[string]any)
	exit := rule["exit"].(map[string]any)
	if int64(exit["custom_node_id"].(float64)) != sourceID || exit["entry_key"] != key {
		t.Fatalf("custom exit must echo canonically: %s", body)
	}

	// The referenced source is delete-protected while referenced.
	resp, body = e.do(t, "DELETE", "/api/custom-nodes/"+formatID(sourceID), nil, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("referenced source delete must be 409, got %d %s", resp.StatusCode, body)
	}

	// Deleting the ruleset frees the source.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete ruleset: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "DELETE", "/api/custom-nodes/"+formatID(sourceID), nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("freed source delete: %d %s", resp.StatusCode, body)
	}
}
