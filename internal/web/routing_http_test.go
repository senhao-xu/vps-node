package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func seedSSNode(t *testing.T, e *testEnv, cookie *http.Cookie, serverID int64, name string, port int) int64 {
	t.Helper()
	body := map[string]any{
		"server_id": serverID, "address": name + ".example.com", "name": name,
		"protocol": "shadowsocks", "port": port,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}
	resp, raw := e.do(t, "POST", "/api/nodes", body, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create node %s: %d %s", name, resp.StatusCode, raw)
	}
	return int64(jsonMap(t, raw)["id"].(float64))
}

func seedRuleSet(t *testing.T, e *testEnv, cookie *http.Cookie, name string, nodeIDs []int64, defaultExit map[string]any, rules []any) int64 {
	t.Helper()
	body := map[string]any{
		"name": name, "enabled": true, "node_ids": nodeIDs,
		"default_exit": defaultExit, "rules": rules,
	}
	resp, raw := e.do(t, "POST", "/api/routing-rulesets", body, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ruleset %s: %d %s", name, resp.StatusCode, raw)
	}
	return int64(jsonMap(t, raw)["id"].(float64))
}

func managedExitBody(nodeID int64) map[string]any {
	return map[string]any{"type": "managed", "node_id": nodeID}
}

func warpExitBody() map[string]any {
	return map[string]any{"type": "warp"}
}

func directExitBody() map[string]any {
	return map[string]any{"type": "direct"}
}

func TestRuleSetLifecycleHTTP(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	serverB := e.seedServer(t, "exit-server")

	exitID := seedSSNode(t, e, cookie, serverB, "exit", 20001)
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)

	revEntry1 := e.revision(t, serverA)
	revExit1 := e.revision(t, serverB)

	rulesetID := seedRuleSet(t, e, cookie, "split", []int64{entryID}, managedExitBody(exitID), nil)

	// Creating a bound ruleset bumps the bound server and the exit server.
	if e.revision(t, serverA) == revEntry1 || e.revision(t, serverB) == revExit1 {
		t.Fatal("ruleset create must bump the bound and exit servers")
	}

	// Detail echoes the canonical payload and bindings.
	resp, body := e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get ruleset: %d %s", resp.StatusCode, body)
	}
	detail := jsonMap(t, body)
	if detail["name"] != "split" || detail["enabled"] != true {
		t.Fatalf("unexpected ruleset detail: %s", body)
	}
	if exit := detail["default_exit"].(map[string]any); int64(exit["node_id"].(float64)) != exitID {
		t.Fatalf("default_exit must echo the managed target: %s", body)
	}
	nodeIDs := detail["node_ids"].([]any)
	if len(nodeIDs) != 1 || int64(nodeIDs[0].(float64)) != entryID {
		t.Fatalf("bindings must echo: %s", body)
	}

	// Cycle: a ruleset binding the exit node and targeting the entry closes A→B→A.
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "cycle", "enabled": true, "node_ids": []int64{exitID},
		"default_exit": managedExitBody(entryID), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("cycle must be 422 validation, got %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "cycle") {
		t.Fatalf("cycle error must be readable, got %s", body)
	}

	// Missing/disabled exit targets are rejected.
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "missing", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": managedExitBody(99999), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("missing exit target must be 422, got %d %s", resp.StatusCode, body)
	}
	disabledID := seedSSNode(t, e, cookie, serverB, "disabled-exit", 20002)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", disabledID), map[string]any{"status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable node: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "disabled-target", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": managedExitBody(disabledID), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("disabled exit target must be 422, got %d %s", resp.StatusCode, body)
	}

	// Matcher validation errors surface as 422.
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "bad-rules", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": directExitBody(),
		"rules":        []any{map[string]any{"exit": directExitBody()}},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "matcher") {
		t.Fatalf("matcher-less rule must be 422, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "bad-preset", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": directExitBody(),
		"rules":        []any{map[string]any{"exit": warpExitBody(), "rule_sets": []any{"nope"}}},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "preset") {
		t.Fatalf("unknown preset must be 422, got %d %s", resp.StatusCode, body)
	}

	// Deleting a referenced exit node is blocked.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/nodes/%d", exitID), nil, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("referenced exit delete must be 409, got %d %s", resp.StatusCode, body)
	}

	// Deleting the ruleset unbinds the node (falls back to direct) and frees
	// the exit node for deletion.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete ruleset: %d %s", resp.StatusCode, body)
	}
	if e.revision(t, serverA) == revEntry1 {
		t.Fatal("ruleset deletion must bump the previously bound server")
	}
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/nodes/%d", exitID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete freed exit: %d %s", resp.StatusCode, body)
	}

	// A node DTO without any ruleset reports direct (no routing_ruleset key).
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/nodes/%d", entryID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get node: %d %s", resp.StatusCode, body)
	}
	if _, has := jsonMap(t, body)["routing_ruleset"]; has {
		t.Fatalf("unbound node must not carry a routing_ruleset, got %s", body)
	}
}

func TestRuleSetRulesCanonicalDTOHTTP(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "entry-server")
	entryID := seedSSNode(t, e, cookie, serverID, "entry", 10001)

	resp, body := e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "no-rules", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": directExitBody(),
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ruleset without rules: %d %s", resp.StatusCode, body)
	}
	emptyID := int64(jsonMap(t, body)["id"].(float64))
	rules, ok := jsonMap(t, body)["rules"].([]any)
	if !ok || len(rules) != 0 {
		t.Fatalf("omitted rules must echo []: %s", body)
	}

	sparseID := seedRuleSet(t, e, cookie, "sparse", []int64{entryID}, directExitBody(), []any{
		map[string]any{"exit": warpExitBody(), "rule_sets": []any{"openai"}},
	})
	assertSparseRules := func(value any, raw string) {
		t.Helper()
		rules, ok := value.([]any)
		if !ok || len(rules) != 1 {
			t.Fatalf("expected one canonical rule: %s", raw)
		}
		rule := rules[0].(map[string]any)
		for _, field := range []string{"domains_suffix", "geoip", "ip_cidr"} {
			value, ok := rule[field]
			if !ok {
				t.Fatalf("rule missing %s: %s", field, raw)
			}
			items, ok := value.([]any)
			if !ok || len(items) != 0 {
				t.Fatalf("rule %s must be []: %s", field, raw)
			}
		}
		if value, ok := rule["ip_is_private"]; !ok || value != false {
			t.Fatalf("rule must carry ip_is_private=false: %s", raw)
		}
		sets, ok := rule["rule_sets"].([]any)
		if !ok || len(sets) != 1 || sets[0] != "openai" {
			t.Fatalf("rule must keep rule_sets: %s", raw)
		}
	}

	resp, body = e.do(t, "GET", "/api/routing-rulesets", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list rulesets: %d %s", resp.StatusCode, body)
	}
	var listed any
	for _, item := range jsonMap(t, body)["items"].([]any) {
		rs := item.(map[string]any)
		if int64(rs["id"].(float64)) == sparseID {
			listed = rs["rules"]
		}
	}
	assertSparseRules(listed, string(body))

	if _, err := e.db.Exec(`UPDATE routing_rulesets SET rules = ? WHERE id = ?`,
		`[{"exit":{"type":"warp"},"rule_sets":["openai"]}]`, sparseID); err != nil {
		t.Fatalf("seed legacy sparse rules: %v", err)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", sparseID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get legacy sparse ruleset: %d %s", resp.StatusCode, body)
	}
	assertSparseRules(jsonMap(t, body)["rules"], string(body))

	if _, err := e.db.Exec(`UPDATE routing_rulesets SET rules = ? WHERE id = ?`, `null`, emptyID); err != nil {
		t.Fatalf("seed legacy null rules: %v", err)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", emptyID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get legacy null ruleset: %d %s", resp.StatusCode, body)
	}
	rules, ok = jsonMap(t, body)["rules"].([]any)
	if !ok || len(rules) != 0 {
		t.Fatalf("legacy null rules must echo []: %s", body)
	}
}

func TestRuleSetLegacyPayloadDTOHTTP(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "entry-server")
	entryID := seedSSNode(t, e, cookie, serverID, "entry", 10001)
	id := seedRuleSet(t, e, cookie, "legacy", []int64{entryID}, directExitBody(), []any{
		map[string]any{"exit": warpExitBody(), "rule_sets": []any{"openai"}},
	})

	exitCases := []struct {
		name     string
		raw      string
		wantType string
	}{
		{name: "null", raw: `null`, wantType: "direct"},
		{name: "empty", raw: ``, wantType: "direct"},
		{name: "invalid json", raw: `not-json`, wantType: "direct"},
		{name: "array", raw: `[]`, wantType: "direct"},
		{name: "reject", raw: `{"type":"reject"}`, wantType: "direct"},
		{name: "partial managed", raw: `{"type":"managed"}`, wantType: "managed"},
	}
	for _, tc := range exitCases {
		if _, err := e.db.Exec(`UPDATE routing_rulesets SET default_exit = ? WHERE id = ?`, tc.raw, id); err != nil {
			t.Fatalf("seed %s default_exit: %v", tc.name, err)
		}
		resp, body := e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", id), nil, cookie)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s default_exit: %d %s", tc.name, resp.StatusCode, body)
		}
		exit, ok := jsonMap(t, body)["default_exit"].(map[string]any)
		if !ok || exit["type"] != tc.wantType {
			t.Fatalf("%s default_exit must be object type %q: %s", tc.name, tc.wantType, body)
		}
	}

	// A malformed row must not break JSON encoding for the whole list.
	if _, err := e.db.Exec(`UPDATE routing_rulesets SET default_exit = ? WHERE id = ?`, `not-json`, id); err != nil {
		t.Fatalf("seed list default_exit: %v", err)
	}
	resp, body := e.do(t, "GET", "/api/routing-rulesets", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list malformed rulesets: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list must keep the ruleset: %s", body)
	}
	if exit, ok := items[0].(map[string]any)["default_exit"].(map[string]any); !ok || exit["type"] != "direct" {
		t.Fatalf("listed malformed default_exit must degrade to direct: %s", body)
	}

	ruleCases := []struct {
		name    string
		raw     string
		wantLen int
	}{
		{name: "invalid json", raw: `not-json`, wantLen: 0},
		{name: "object", raw: `{"exit":{"type":"direct"}}`, wantLen: 0},
		{name: "null", raw: `null`, wantLen: 0},
		{name: "sparse legacy", raw: `[{"exit":{"type":"warp"},"rule_sets":["openai"]}]`, wantLen: 1},
		{name: "malformed element", raw: `[null]`, wantLen: 1},
	}
	for _, tc := range ruleCases {
		if _, err := e.db.Exec(`UPDATE routing_rulesets SET rules = ? WHERE id = ?`, tc.raw, id); err != nil {
			t.Fatalf("seed %s rules: %v", tc.name, err)
		}
		resp, body := e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", id), nil, cookie)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s rules: %d %s", tc.name, resp.StatusCode, body)
		}
		rules, ok := jsonMap(t, body)["rules"].([]any)
		if !ok || len(rules) != tc.wantLen {
			t.Fatalf("%s rules must be an array of %d: %s", tc.name, tc.wantLen, body)
		}
	}
}

func TestAgentConfigRuleSetRendering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	serverB := e.seedServer(t, "exit-server")

	exitID := seedSSNode(t, e, cookie, serverB, "exit", 20001)
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)

	rules := []any{
		map[string]any{"exit": warpExitBody(), "rule_sets": []any{"openai"}},
		map[string]any{"exit": directExitBody(), "rule_sets": []any{"cn"}},
	}
	seedRuleSet(t, e, cookie, "split", []int64{entryID}, managedExitBody(exitID), rules)

	// Entry server config: exit outbound + ordered rules + warp absent (no
	// account bound to the entry server) → the warp rule fails closed.
	keyA := e.agentKey(t, cookie, serverA)
	resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("entry config: %d %s", resp.StatusCode, body)
	}
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	var exitOutbound map[string]any
	for _, raw := range config["outbounds"].([]any) {
		ob := raw.(map[string]any)
		if ob["tag"] == fmt.Sprintf("exit-managed-%d", exitID) {
			exitOutbound = ob
		}
	}
	if exitOutbound == nil {
		t.Fatalf("entry config must render the exit outbound: %s", body)
	}
	if exitOutbound["server"] != "exit.example.com" || int64(exitOutbound["server_port"].(float64)) != 20001 {
		t.Fatalf("exit outbound must dial the exit node, got %v", exitOutbound)
	}
	rendered := config["route"].(map[string]any)["rules"].([]any)
	if len(rendered) != 3 {
		t.Fatalf("expected 2 rules + default catch-all, got %+v", rendered)
	}
	first := rendered[0].(map[string]any)
	if first["action"] != "reject" {
		t.Fatalf("warp rule must fail closed without a bound account, got %v", first)
	}
	second := rendered[1].(map[string]any)
	if second["outbound"] != "direct" {
		t.Fatalf("cn rule must stay direct, got %v", second)
	}
	last := rendered[2].(map[string]any)
	if last["outbound"] != fmt.Sprintf("exit-managed-%d", exitID) {
		t.Fatalf("default exit must be the managed node, got %v", last)
	}
	if inbounds := last["inbound"].([]any); len(inbounds) != 1 || inbounds[0] != fmt.Sprintf("shadowsocks-%d", entryID) {
		t.Fatalf("rules must be inbound-scoped: %v", last)
	}
	ruleSetDefs := config["route"].(map[string]any)["rule_set"].([]any)
	if len(ruleSetDefs) != 2 {
		t.Fatalf("expected shared rule-set definitions, got %+v", ruleSetDefs)
	}

	// Exit server config: relay pseudo user on the inbound.
	keyB := e.agentKey(t, cookie, serverB)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyB)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exit config: %d %s", resp.StatusCode, body)
	}
	config = jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	users := config["inbounds"].([]any)[0].(map[string]any)["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("exit inbound must carry exactly the relay user, got %s", body)
	}
	relayUser := users[0].(map[string]any)
	wantName := fmt.Sprintf("relay-%d", serverA)
	if relayUser["name"] != wantName {
		t.Fatalf("relay user must be named %s, got %v", wantName, relayUser)
	}
	// The relay user never appears in the panel's user payload.
	if strings.Contains(body, "relay-") && agentUserByUUID(t, jsonMap(t, body), "relay-"+fmt.Sprint(serverA)) != nil {
		t.Fatal("relay pseudo users must not leak into the user payload")
	}

	_ = body
}

func TestAgentConfigRuleSetOrderAndTeardown(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	serverB := e.seedServer(t, "exit-server")

	exitID := seedSSNode(t, e, cookie, serverB, "exit", 20001)
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)

	rsA := seedRuleSet(t, e, cookie, "first", []int64{entryID}, managedExitBody(exitID), nil)
	rsB := seedRuleSet(t, e, cookie, "second", []int64{entryID}, directExitBody(), nil)

	keyA := e.agentKey(t, cookie, serverA)
	fetchRules := func() []any {
		resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("entry config: %d %s", resp.StatusCode, body)
		}
		config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
		route := config["route"].(map[string]any)
		rules, _ := route["rules"].([]any)
		return rules
	}

	// Position order: rsA (managed exit) wins for the shared node.
	rules := fetchRules()
	if len(rules) != 1 || rules[0].(map[string]any)["outbound"] != fmt.Sprintf("exit-managed-%d", exitID) {
		t.Fatalf("first-position ruleset must win, got %+v", rules)
	}

	// Reorder: the direct-exit ruleset becomes effective, which renders no
	// rule at all (route.final=direct covers it).
	resp, body := e.do(t, "PUT", "/api/routing-rulesets/order", map[string]any{"ids": []int64{rsB, rsA}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reorder: %d %s", resp.StatusCode, body)
	}
	if rules := fetchRules(); len(rules) != 0 {
		t.Fatalf("reordered direct ruleset must render no rules, got %+v", rules)
	}

	// Disabling the effective ruleset falls through to the next one.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/routing-rulesets/%d", rsB), map[string]any{
		"name": "second", "enabled": false, "node_ids": []int64{entryID},
		"default_exit": directExitBody(), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable second: %d %s", resp.StatusCode, body)
	}
	rules = fetchRules()
	if len(rules) != 1 || rules[0].(map[string]any)["outbound"] != fmt.Sprintf("exit-managed-%d", exitID) {
		t.Fatalf("disabled effective ruleset must fall through, got %+v", rules)
	}

	// Tearing everything down returns the config to direct-only.
	for _, id := range []int64{rsA, rsB} {
		resp, body := e.do(t, "DELETE", fmt.Sprintf("/api/routing-rulesets/%d", id), nil, cookie)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete ruleset %d: %d %s", id, resp.StatusCode, body)
		}
	}
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("entry config: %d %s", resp.StatusCode, body)
	}
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	if len(config["outbounds"].([]any)) != 1 {
		t.Fatalf("unbound server must render only the direct outbound: %s", body)
	}
	if _, has := config["route"].(map[string]any)["rules"]; has {
		t.Fatal("no rules must render without rulesets")
	}
}

func TestRuleSetExitStillServesDirectUsers(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	serverB := e.seedServer(t, "exit-server")

	exitID := seedSSNode(t, e, cookie, serverB, "exit", 20001)
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)
	seedRuleSet(t, e, cookie, "split", []int64{entryID}, managedExitBody(exitID), nil)

	// A direct user on the exit node still gets normal credentials alongside
	// the relay pseudo user.
	userID := e.seedUser(t, "direct-user")
	if err := e.repo.AuthorizeUserNode(t.Context(), userID, exitID); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	keyB := e.agentKey(t, cookie, serverB)
	resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyB)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exit config: %d %s", resp.StatusCode, body)
	}
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	users := config["inbounds"].([]any)[0].(map[string]any)["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("exit inbound must serve the direct user plus the relay user, got %s", body)
	}
	names := []string{users[0].(map[string]any)["name"].(string), users[1].(map[string]any)["name"].(string)}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, fmt.Sprintf("u-%d", userID)) || !strings.Contains(joined, fmt.Sprintf("relay-%d", serverA)) {
		t.Fatalf("unexpected inbound users: %v", names)
	}
}

func TestRuleSetReorderValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	e.seedServer(t, "s1")

	resp, body := e.do(t, "PUT", "/api/routing-rulesets/order", map[string]any{"ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty reorder must be 422, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/routing-rulesets/order", map[string]any{"ids": []int64{99999}}, cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown ruleset reorder must be 404, got %d %s", resp.StatusCode, body)
	}
}

func rejectExitBody() map[string]any {
	return map[string]any{"type": "reject"}
}

func TestRuleSetRejectExitLifecycleHTTP(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	serverB := e.seedServer(t, "exit-server")

	exitID := seedSSNode(t, e, cookie, serverB, "exit", 20001)
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)

	revEntry0 := e.revision(t, serverA)
	revExit0 := e.revision(t, serverB)

	rules := []any{
		map[string]any{"exit": rejectExitBody(), "domains_suffix": []any{"ads.example.com"}},
		map[string]any{"exit": directExitBody(), "rule_sets": []any{"cn"}},
	}
	rulesetID := seedRuleSet(t, e, cookie, "reject", []int64{entryID}, directExitBody(), rules)

	// Reject references no node, so only the bound server resyncs.
	if e.revision(t, serverA) == revEntry0 {
		t.Fatal("creating a reject ruleset must bump the bound server")
	}
	if e.revision(t, serverB) != revExit0 {
		t.Fatal("a reject rule must not bump an exit target server")
	}

	// Detail and list echo {"type":"reject"} verbatim.
	resp, body := e.do(t, "GET", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get ruleset: %d %s", resp.StatusCode, body)
	}
	detail := jsonMap(t, body)
	stored := detail["rules"].([]any)[0].(map[string]any)["exit"].(map[string]any)
	if len(stored) != 1 || stored["type"] != "reject" {
		t.Fatalf("detail must echo the reject exit without target fields: %s", body)
	}
	resp, body = e.do(t, "GET", "/api/routing-rulesets", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list rulesets: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one ruleset, got %s", body)
	}
	listed := items[0].(map[string]any)["rules"].([]any)[0].(map[string]any)["exit"].(map[string]any)
	if len(listed) != 1 || listed["type"] != "reject" {
		t.Fatalf("list must echo the reject exit: %s", body)
	}

	// Rendered config: an action-only rule, in the configured order, with no
	// extra outbound.
	keyA := e.agentKey(t, cookie, serverA)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, keyA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("entry config: %d %s", resp.StatusCode, body)
	}
	config := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)
	if outbounds := config["outbounds"].([]any); len(outbounds) != 1 {
		t.Fatalf("reject must not add an outbound, got %s", body)
	}
	rendered := config["route"].(map[string]any)["rules"].([]any)
	if len(rendered) != 2 {
		t.Fatalf("expected the reject rule and the direct rule, got %+v", rendered)
	}
	first := rendered[0].(map[string]any)
	if first["action"] != "reject" {
		t.Fatalf("reject rule must render action reject, got %v", first)
	}
	if _, has := first["outbound"]; has {
		t.Fatalf("reject rule must never render an outbound, got %v", first)
	}
	if suffixes := first["domain_suffix"].([]any); len(suffixes) != 1 || suffixes[0] != "ads.example.com" {
		t.Fatalf("reject rule must keep its matchers, got %v", first)
	}
	if inbounds := first["inbound"].([]any); len(inbounds) != 1 || inbounds[0] != fmt.Sprintf("shadowsocks-%d", entryID) {
		t.Fatalf("reject rule must be inbound-scoped, got %v", first)
	}
	if second := rendered[1].(map[string]any); second["outbound"] != "direct" {
		t.Fatalf("rules after a reject rule must stay active, got %v", second)
	}

	// The reject rule never blocks deleting the unrelated exit node.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/nodes/%d", exitID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject rules must not protect nodes: %d %s", resp.StatusCode, body)
	}
}

func TestRuleSetRejectExitValidationHTTP(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "entry-server")
	entryID := seedSSNode(t, e, cookie, serverA, "entry", 10001)

	// The default exit may not reject.
	resp, body := e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "reject-default", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": rejectExitBody(), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("reject default_exit must be 422 validation, got %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "reject") {
		t.Fatalf("reject default_exit error must be readable, got %s", body)
	}

	// Reject carries no target fields.
	for _, exit := range []map[string]any{
		{"type": "reject", "node_id": entryID},
		{"type": "reject", "custom_node_id": 1},
		{"type": "reject", "entry_key": strings.Repeat("a", 64)},
	} {
		resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
			"name": "reject-target", "enabled": true, "node_ids": []int64{entryID},
			"default_exit": directExitBody(),
			"rules":        []any{map[string]any{"exit": exit, "domains_suffix": []any{"ads.example.com"}}},
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("reject exit %v must be 422 validation, got %d %s", exit, resp.StatusCode, body)
		}
	}

	// Matcher constraints apply to reject rules exactly like the others.
	resp, body = e.do(t, "POST", "/api/routing-rulesets", map[string]any{
		"name": "reject-no-matcher", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": directExitBody(),
		"rules":        []any{map[string]any{"exit": rejectExitBody()}},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "matcher") {
		t.Fatalf("matcher-less reject rule must be 422, got %d %s", resp.StatusCode, body)
	}

	// An update that switches an existing ruleset to a reject default is 422 too.
	rulesetID := seedRuleSet(t, e, cookie, "split", []int64{entryID}, directExitBody(), nil)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/routing-rulesets/%d", rulesetID), map[string]any{
		"name": "split", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": rejectExitBody(), "rules": []any{},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("reject default_exit on update must be 422 validation, got %d %s", resp.StatusCode, body)
	}
}
