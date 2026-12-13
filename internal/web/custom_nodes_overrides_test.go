package web_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"
	"vps-node/internal/subscription"
)

func TestCustomNodeEntryOverridesLinksEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	link1 := "vless://11111111-1111-1111-1111-111111111111@orig-hk.example.com:443?security=reality&sni=www.apple.com&pbk=PEmtSVVDt_yrv6Qdcyx3B52_AiG-9da_7olMXDnmDD8&type=tcp#HK-Orig"
	link2 := "ss://aes-128-gcm:secret@orig-jp.example.com:8388#JP-Orig"

	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": "links-ov", "source_type": "links", "content": link1 + "\n" + link2,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	sourceID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(sourceID)+"/nodes", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("nodes: %d %s", resp.StatusCode, body)
	}
	entries := jsonMap(t, body)["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries: %s", body)
	}
	first := entries[0].(map[string]any)
	key1 := first["key"].(string)
	if first["original_name"] != "HK-Orig" || first["original_server"] != "orig-hk.example.com" || first["has_override"] != false {
		t.Fatalf("initial entry metadata: %v", first)
	}

	// Create a user with per-entry whitelist containing only key1.
	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "ov-user"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	userCreated := jsonMap(t, body)
	userID := int64(userCreated["id"].(float64))
	subURL := userCreated["subscription_url"].(string)
	subPath := subURL[strings.Index(subURL, "/s/"):]

	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID)+"/custom-nodes", map[string]any{
		"custom_node_ids": []int64{sourceID},
		"custom_node_entries": []map[string]any{
			{"custom_node_id": sourceID, "entry_keys": []string{key1}},
		},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize user: %d %s", resp.StatusCode, body)
	}

	// Create a managed server + node bound to a ruleset exiting through custom entry key1.
	resp, body = e.do(t, "POST", "/api/servers", map[string]any{"name": "entry-srv"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server: %d %s", resp.StatusCode, body)
	}
	srvCreated := jsonMap(t, body)
	serverID := int64(srvCreated["id"].(float64))
	agentKey := srvCreated["agent_key"].(string)

	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "entry.example.com", "name": "entry-ss",
		"protocol": "shadowsocks", "port": 28388,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create entry node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))
	{
		rules := []any{map[string]any{
			"exit":      map[string]any{"type": "custom", "custom_node_id": sourceID, "entry_key": key1},
			"rule_sets": []any{"cn"},
		}}
		rsResp, rsBody := e.do(t, "POST", "/api/routing-rulesets", map[string]any{
			"name": "override-rs", "enabled": true, "node_ids": []int64{nodeID},
			"default_exit": map[string]any{"type": "direct"}, "rules": rules,
		}, cookie)
		if rsResp.StatusCode != http.StatusCreated {
			t.Fatalf("create ruleset: %d %s", rsResp.StatusCode, rsBody)
		}
	}

	// Pull initial agent config to record revision before override.
	resp, body = e.doWithHeader(t, "GET", "/api/agent/config", nil, "Authorization", "Bearer "+agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial agent config: %d %s", resp.StatusCode, body)
	}
	revBefore := int64(jsonMap(t, body)["revision"].(float64))

	// Override name and server (with bracketed IPv6 to verify normalization).
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+key1, map[string]any{
		"name":   "香港优选 V6",
		"server": "[2001:db8::42]",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put override: %d %s", resp.StatusCode, body)
	}
	updated := jsonMap(t, body)
	if updated["name"] != "香港优选 V6" ||
		updated["original_name"] != "HK-Orig" ||
		updated["server"] != "2001:db8::42" ||
		updated["original_server"] != "orig-hk.example.com" ||
		updated["has_override"] != true ||
		updated["key"] != key1 {
		t.Fatalf("unexpected override response: %s", body)
	}

	// 1. /nodes reflects override and keeps original key.
	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(sourceID)+"/nodes", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("nodes after override: %d %s", resp.StatusCode, body)
	}
	entry0 := jsonMap(t, body)["entries"].([]any)[0].(map[string]any)
	if entry0["name"] != "香港优选 V6" || entry0["server"] != "2001:db8::42" || entry0["has_override"] != true || entry0["key"] != key1 {
		t.Fatalf("nodes list missing override: %v", entry0)
	}

	// 2. /share reflects override in BOTH Clash YAML and plaintext V2 links.
	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(sourceID)+"/share", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("share: %d %s", resp.StatusCode, body)
	}
	share := jsonMap(t, body)
	clashText := share["clash"].(string)
	if !strings.Contains(clashText, "2001:db8::42") || !strings.Contains(clashText, "香港优选 V6") {
		t.Fatalf("share clash missing override: %s", clashText)
	}
	shareLinks := share["links"].([]any)
	parsedShareLink, err := subscription.ParseShareURI(shareLinks[0].(string))
	if err != nil || parsedShareLink["name"] != "香港优选 V6" || parsedShareLink["server"] != "2001:db8::42" {
		t.Fatalf("share link missing override: %v %v", shareLinks[0], err)
	}

	// 3. Public subscription (general) preserves whitelist AND outputs overridden URI.
	resp, body = e.do(t, "GET", subPath+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public general sub: %d %s", resp.StatusCode, body)
	}
	decodedGeneral, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		t.Fatalf("decode general sub: %v", err)
	}
	generalLines := strings.Split(strings.TrimSpace(string(decodedGeneral)), "\n")
	if len(generalLines) != 1 {
		t.Fatalf("whitelist should keep exactly 1 line, got %v", generalLines)
	}
	parsedGeneral, err := subscription.ParseShareURI(generalLines[0])
	if err != nil || parsedGeneral["name"] != "香港优选 V6" || parsedGeneral["server"] != "2001:db8::42" || parsedGeneral["servername"] != "www.apple.com" {
		t.Fatalf("general sub entry mismatch: %v %v", parsedGeneral, err)
	}

	// 4. Public subscription (clash-meta) preserves whitelist AND outputs overridden proxy.
	resp, body = e.do(t, "GET", subPath+"?flag=clash-meta", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public clash sub: %d %s", resp.StatusCode, body)
	}
	var clashDoc map[string]any
	if err := yaml.Unmarshal([]byte(body), &clashDoc); err != nil {
		t.Fatalf("unmarshal clash sub: %v", err)
	}
	clashProxies := clashDoc["proxies"].([]any)
	if len(clashProxies) != 1 {
		t.Fatalf("clash whitelist should keep 1 proxy, got %v", clashProxies)
	}
	p0 := clashProxies[0].(map[string]any)
	if p0["name"] != "香港优选 V6" || p0["server"] != "2001:db8::42" {
		t.Fatalf("clash proxy mismatch: %v", p0)
	}

	// 5. Agent config bumped revision AND sing-box chain outbound dials overridden server.
	resp, body = e.doWithHeader(t, "GET", "/api/agent/config", nil, "Authorization", "Bearer "+agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config after override: %d %s", resp.StatusCode, body)
	}
	cfgPayload := jsonMap(t, body)
	revAfter := int64(cfgPayload["revision"].(float64))
	if revAfter <= revBefore {
		t.Fatalf("expected revision bump: before=%d after=%d", revBefore, revAfter)
	}
	sbConfig := cfgPayload["config"].(map[string]any)["singbox"].(map[string]any)
	outbounds := sbConfig["outbounds"].([]any)
	foundChain := false
	wantTag := "exit-custom-" + formatID(sourceID) + "-" + key1
	for _, raw := range outbounds {
		ob := raw.(map[string]any)
		if ob["tag"] == wantTag {
			if ob["server"] != "2001:db8::42" {
				t.Fatalf("chain outbound server mismatch: %v", ob)
			}
			foundChain = true
		}
	}
	if !foundChain {
		t.Fatalf("chain outbound %s missing: %v", wantTag, outbounds)
	}

	// Resetting by setting original values clears override cleanly.
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+key1, map[string]any{
		"name":   "HK-Orig",
		"server": "orig-hk.example.com",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset via original values: %d %s", resp.StatusCode, body)
	}
	if jsonMap(t, body)["has_override"] != false {
		t.Fatalf("matching original values should clear override: %s", body)
	}

	// Set override again and reset via DELETE.
	resp, _ = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+key1, map[string]any{
		"name": "TempName", "server": "1.2.3.4",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-set override: %d", resp.StatusCode)
	}
	resp, body = e.do(t, "DELETE", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+key1, nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete override: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(sourceID)+"/nodes", nil, cookie)
	entry0 = jsonMap(t, body)["entries"].([]any)[0].(map[string]any)
	if entry0["name"] != "HK-Orig" || entry0["server"] != "orig-hk.example.com" || entry0["has_override"] != false {
		t.Fatalf("entry not restored after delete: %v", entry0)
	}
}

func TestCustomNodeEntryOverridesSurviveSubscriptionRefresh(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	var version atomic.Int32
	version.Store(1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=500; download=500; total=10000")
		name := "Upstream-V1"
		if version.Load() == 2 {
			name = "Upstream-V2"
		}
		yamlDoc := "proxies:\n  - {name: " + name + ", type: trojan, server: up.example.com, port: 443, password: pw}\n"
		_, _ = w.Write([]byte(yamlDoc))
	}))
	defer upstream.Close()

	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": "sub-ov", "source_type": "subscription", "content": upstream.URL,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sub: %d %s", resp.StatusCode, body)
	}
	sourceID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/custom-nodes/"+formatID(sourceID)+"/refresh", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first refresh: %d %s", resp.StatusCode, body)
	}
	key := jsonMap(t, body)["entries"].([]any)[0].(map[string]any)["key"].(string)

	// Override ONLY server, keeping name empty so upstream renames still shine through.
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+key, map[string]any{
		"name":   "Upstream-V1",
		"server": "198.51.100.25",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put server override: %d %s", resp.StatusCode, body)
	}

	// Upstream renames the node; refresh must preserve server override while adopting new upstream name!
	version.Store(2)
	resp, body = e.do(t, "POST", "/api/custom-nodes/"+formatID(sourceID)+"/refresh", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second refresh: %d %s", resp.StatusCode, body)
	}
	entry := jsonMap(t, body)["entries"].([]any)[0].(map[string]any)
	if entry["name"] != "Upstream-V2" || entry["original_name"] != "Upstream-V2" || entry["server"] != "198.51.100.25" || entry["original_server"] != "up.example.com" || entry["has_override"] != true {
		t.Fatalf("unexpected entry after refresh: %v", entry)
	}
}

func TestCustomNodeEntryOverrideValidationAndErrors(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": "val-ov", "source_type": "links", "content": "ss://aes-128-gcm:secret@1.2.3.4:8388#HK-1",
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	sourceID := int64(jsonMap(t, body)["id"].(float64))
	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(sourceID)+"/nodes", nil, cookie)
	validKey := jsonMap(t, body)["entries"].([]any)[0].(map[string]any)["key"].(string)
	missingKey := strings.Repeat("a", 64)

	// Unauthenticated
	resp, _ = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+validKey, map[string]any{"name": "x"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth put: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "DELETE", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+validKey, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth delete: %d", resp.StatusCode)
	}

	// Unknown source / unknown entry key
	resp, body = e.do(t, "PUT", "/api/custom-nodes/9999/nodes/"+validKey, map[string]any{"name": "x"}, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("unknown source: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+missingKey, map[string]any{"name": "x"}, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("unknown key: %d %s", resp.StatusCode, body)
	}

	// Invalid key format
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/not-hex", map[string]any{"name": "x"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("bad key put: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "DELETE", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/not-hex", nil, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("bad key delete: %d %s", resp.StatusCode, body)
	}

	// Invalid name / server payloads
	badPayloads := []map[string]any{
		{"name": strings.Repeat("a", 129)},
		{"name": "bad\nname"},
		{"server": "1.2.3.4:443"},
		{"server": "https://1.2.3.4"},
		{"server": "example.com/path"},
		{"server": "bad host"},
		{"server": "[example.com]"},
		{"server": "[2001:db8::1]:443"},
		{"server": "fe80::1%eth0"},
		{"server": strings.Repeat("a", 256)},
	}
	for _, payload := range badPayloads {
		resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(sourceID)+"/nodes/"+validKey, payload, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("expected 422 for %v, got %d %s", payload, resp.StatusCode, body)
		}
	}
}
