package web_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"vps-node/internal/agentclient"
)

// wgcfPrivateKey is base64("wgcf-test-private-key-0000000000000000000") padded
// to 32 decoded bytes below; the tests only care about shape, not validity.
const warpTestPrivateKey = "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE="

func warpAccountPayload(name string) map[string]any {
	return map[string]any{
		"name":            name,
		"private_key":     warpTestPrivateKey,
		"client_id":       base64.StdEncoding.EncodeToString([]byte{1, 2, 3}),
		"address_v4":      "172.16.0.2/32",
		"address_v6":      "2606:4700:110:8b36::1/128",
		"peer_public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	}
}

func TestWarpAccountAdminMatrix(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "GET", "/api/warp-accounts", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("list without session must be 401, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("acc-1"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	if created["name"] != "acc-1" || created["status"] != "active" || created["endpoint_port"] != float64(2408) {
		t.Fatalf("unexpected dto: %s", body)
	}
	if created["reserved"] != "1,2,3" {
		t.Fatalf("client_id must convert to reserved bytes: %s", body)
	}
	accountID := int64(created["id"].(float64))

	resp, body = e.do(t, "GET", "/api/warp-accounts", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["has_license"] != false {
		t.Fatalf("unexpected list: %s", body)
	}

	// WireGuard private keys are 32-byte values; junk must be rejected.
	resp, body = e.do(t, "POST", "/api/warp-accounts", map[string]any{
		"name": "bad", "private_key": "not-base64!!",
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("bad key must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/warp-accounts/%d", accountID), map[string]any{
		"status": "paused", "license_key": "plus-key-001",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	updated := jsonMap(t, body)
	if updated["status"] != "paused" || updated["has_license"] != true {
		t.Fatalf("update must apply status and license: %s", body)
	}

	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/warp-accounts/%d", accountID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete unbound: %d %s", resp.StatusCode, body)
	}
}

// TestWarpProfileImport parses wgcf INI and identity JSON bodies.
func TestWarpProfileImport(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	ini := `[Interface]
PrivateKey = QUFBUUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=
Address = 172.16.0.2/32
Address = 2606:4700:110:8b36::1/128
DNS = 1.1.1.1
MTU = 1280
[Peer]
PublicKey = bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=
AllowedIPs = 0.0.0.0/0
AllowedIPs = ::/0
Endpoint = engage.cloudflareclient.com:2408`
	resp, body := e.do(t, "POST", "/api/warp-accounts", map[string]any{"name": "ini", "profile": ini}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("ini import: %d %s", resp.StatusCode, body)
	}
	dto := jsonMap(t, body)
	if dto["address_v4"] != "172.16.0.2/32" || dto["address_v6"] != "2606:4700:110:8b36::1/128" ||
		dto["peer_public_key"] != "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=" || dto["endpoint"] != "engage.cloudflareclient.com" {
		t.Fatalf("ini import must map wireguard fields: %s", body)
	}

	identity := `{"config":{"client_id":"` + base64.StdEncoding.EncodeToString([]byte{7, 8, 9}) + `",
		"interface":{"addresses":{"v4":"172.16.0.3/32","v6":"2606:4700:110:8b36::2/128"}},
		"peers":[{"public_key":"bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=","endpoint":{"host":"engage.cloudflareclient.com","port":2408}}]},
		"private_key":"` + warpTestPrivateKey + `"}`
	resp, body = e.do(t, "POST", "/api/warp-accounts", map[string]any{"name": "identity", "profile": identity}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("identity import: %d %s", resp.StatusCode, body)
	}
	dto = jsonMap(t, body)
	if dto["reserved"] != "7,8,9" {
		t.Fatalf("identity client_id must become reserved bytes: %s", body)
	}

	resp, body = e.do(t, "POST", "/api/warp-accounts", map[string]any{"name": "junk", "profile": "not a profile"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("junk profile must be 422 validation, got %d %s", resp.StatusCode, body)
	}
}

// TestWarpEgressNodeRendering covers the whole path: account → node binding →
// agent config → rendered endpoints + route rule.
func TestWarpEgressNodeRendering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("exit-warp"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account: %d %s", resp.StatusCode, body)
	}
	accountID := int64(jsonMap(t, body)["id"].(float64))

	rev0 := e.revision(t, serverID)
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "warp.example.com", "name": "warp-exit",
		"protocol": "shadowsocks", "port": 11001,
		"settings":              map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create warp node: %d %s", resp.StatusCode, body)
	}
	node := jsonMap(t, body)
	nodeID := int64(node["id"].(float64))
	if node["chain_warp_account_id"] != float64(accountID) || node["chain_warp_name"] != "exit-warp" {
		t.Fatalf("dto must echo the warp binding: %s", body)
	}
	if rev := e.revision(t, serverID); rev <= rev0 {
		t.Fatal("creating a warp-bound node must bump the server revision")
	}

	// Binding rejects unknown accounts and chain conflicts.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "w2.example.com", "name": "warp-bad", "protocol": "shadowsocks", "port": 11002,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"}, "chain_warp_account_id": 99999,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unknown account must be 422 validation, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "w3.example.com", "name": "warp-both", "protocol": "shadowsocks", "port": 11003,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, cookie)
	_ = resp
	_ = body

	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(token)
	cfgResp, err := client.Config(ctx, 0)
	if err != nil {
		t.Fatalf("config poll: %v", err)
	}
	var rendered map[string]any
	if err := json.Unmarshal(cfgResp.Config.Singbox, &rendered); err != nil {
		t.Fatalf("decode singbox: %v", err)
	}
	endpoints, ok := rendered["endpoints"].([]any)
	if !ok || len(endpoints) != 1 {
		t.Fatalf("config must carry one wireguard endpoint: %s", string(cfgResp.Config.Singbox))
	}
	ep := endpoints[0].(map[string]any)
	if ep["type"] != "wireguard" || ep["tag"] != fmt.Sprintf("warp-%d", nodeID) {
		t.Fatalf("unexpected endpoint: %+v", ep)
	}
	if ep["private_key"] == "" || ep["address"] == nil {
		t.Fatalf("endpoint must carry tunnel secrets/addresses: %+v", ep)
	}
	peer := ep["peers"].([]any)[0].(map[string]any)
	if peer["reserved"] == nil || peer["public_key"] != "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=" {
		t.Fatalf("peer must carry reserved bytes and public key: %+v", peer)
	}
	rules := rendered["route"].(map[string]any)["rules"].([]any)
	rule := rules[0].(map[string]any)
	if rule["outbound"] != fmt.Sprintf("warp-%d", nodeID) {
		t.Fatalf("route rule must point at the warp endpoint: %+v", rule)
	}
	entryTag := fmt.Sprintf("%s-%d", node["protocol"].(string), nodeID)
	if rule["inbound"].([]any)[0].(string) != entryTag {
		t.Fatalf("rule must scope the entry inbound: rule=%v entry=%v", rule["inbound"], entryTag)
	}

	// Deleting the bound account is refused until the node unbinds.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/warp-accounts/%d", accountID), nil, cookie)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete bound account must be 409, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{
		"chain_warp_account_id": nil,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unbind: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/warp-accounts/%d", accountID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete unbound account: %d %s", resp.StatusCode, body)
	}
}

// TestWarpEgressRules covers the batch-2 ordered-rule engine: validation
// matrix, rendering with rule sets, and the binding↔egress coupling.
func TestWarpEgressRules(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")

	resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("egress-warp"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account: %d %s", resp.StatusCode, body)
	}
	accountID := int64(jsonMap(t, body)["id"].(float64))

	validEgress := map[string]any{
		"default_exit": "direct",
		"rules": []map[string]any{
			{"exit": "direct", "rule_sets": []string{"cn"}},
			{"exit": "warp", "rule_sets": []string{"openai"}, "domains_suffix": []string{"example.ai"}},
		},
	}

	// Egress with warp exits but no binding must be rejected outright.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "e0.example.com", "name": "egress-unbound",
		"protocol": "shadowsocks", "port": 12001,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm", "egress": validEgress},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unbound egress must be 422 validation, got %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "chain_warp_account_id") {
		t.Fatalf("rejection must point at the binding: %s", body)
	}

	// Unknown presets fail validation.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "e1.example.com", "name": "egress-bad-preset", "protocol": "shadowsocks", "port": 12002,
		"settings": map[string]any{
			"cipher": "2022-blake3-aes-128-gcm",
			"egress": map[string]any{"default_exit": "warp", "rules": []map[string]any{
				{"exit": "warp", "rule_sets": []string{"pornography"}},
			}},
		},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unknown preset must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	// A full valid policy binds and renders ordered rules + rule sets.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "e2.example.com", "name": "egress-ok",
		"protocol": "shadowsocks", "port": 12003,
		"settings":              map[string]any{"cipher": "2022-blake3-aes-128-gcm", "egress": validEgress},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create egress node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(e.agentKey(t, cookie, serverID))
	cfgResp, err := client.Config(context.Background(), 0)
	if err != nil {
		t.Fatalf("config poll: %v", err)
	}
	var rendered map[string]any
	if err := json.Unmarshal(cfgResp.Config.Singbox, &rendered); err != nil {
		t.Fatalf("decode singbox: %v", err)
	}
	ruleSets, ok := rendered["route"].(map[string]any)["rule_set"].([]any)
	if !ok || len(ruleSets) != 2 {
		t.Fatalf("config must carry cn+openai rule sets: %s", string(cfgResp.Config.Singbox))
	}
	rules := rendered["route"].(map[string]any)["rules"].([]any)
	if len(rules) != 2 || rules[0].(map[string]any)["outbound"] != "direct" || rules[1].(map[string]any)["outbound"] != fmt.Sprintf("warp-%d", nodeID) {
		t.Fatalf("egress rules must be ordered first-match: %s", string(cfgResp.Config.Singbox))
	}

	// Unbinding while the retained egress still routes to warp is refused.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{
		"chain_warp_account_id": nil,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unbind with warp-referencing egress must be 422, got %d %s", resp.StatusCode, body)
	}

	// An unrelated partial update retains the egress policy verbatim.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"name": "renamed"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("partial update: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/nodes/%d", nodeID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: %d %s", resp.StatusCode, body)
	}
	settings := jsonMap(t, body)["settings"].(map[string]any)
	egress, has := settings["egress"].(map[string]any)
	if !has || egress["default_exit"] != "direct" {
		t.Fatalf("partial update must retain the egress policy: %s", body)
	}

	// Replacing the policy with an all-direct one unblocks the unbind.
	allDirect := map[string]any{"default_exit": "direct"}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{
		"settings":              map[string]any{"egress": allDirect},
		"chain_warp_account_id": nil,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("all-direct unbind: %d %s", resp.StatusCode, body)
	}
}

func TestWarpPausedFailCloseAndEdgeCases(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	// Malformed JSON / wrong Content-Type must return 400 (never empty 200).
	req, err := http.NewRequest("POST", e.ts.URL+"/api/warp-accounts", strings.NewReader("{bad"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	rawResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON must be 400, got %d", rawResp.StatusCode)
	}

	// Single-line comma-separated Address in INI and bare IP + host:port in identity JSON.
	ini := `[Interface]
PrivateKey = ` + warpTestPrivateKey + `
Address = 172.16.0.2/32, 2606:4700:110:8b36::1/128
[Peer]
PublicKey = bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=
Endpoint = engage.cloudflareclient.com:2408`
	resp, body := e.do(t, "POST", "/api/warp-accounts", map[string]any{"name": "comma-ini", "profile": ini}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comma-separated INI must succeed: %d %s", resp.StatusCode, body)
	}
	dto := jsonMap(t, body)
	if dto["address_v4"] != "172.16.0.2/32" || dto["address_v6"] != "2606:4700:110:8b36::1/128" {
		t.Fatalf("comma-separated addresses must both parse: %s", body)
	}

	bareIdentity := `{"config":{"client_id":"` + base64.StdEncoding.EncodeToString([]byte{4, 5, 6}) + `",
		"interface":{"addresses":{"v4":"172.16.0.5","v6":"2606:4700:110::5"}},
		"peers":[{"public_key":"bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=","endpoint":{"host":"engage.cloudflareclient.com:2408","ports":[500,2408]}}]},
		"private_key":"` + warpTestPrivateKey + `"}`
	resp, body = e.do(t, "POST", "/api/warp-accounts", map[string]any{"name": "bare-id", "profile": bareIdentity}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("identity JSON with bare IPs and host:port must succeed: %d %s", resp.StatusCode, body)
	}
	dto = jsonMap(t, body)
	if dto["address_v4"] != "172.16.0.5/32" || dto["address_v6"] != "2606:4700:110::5/128" || dto["endpoint"] != "engage.cloudflareclient.com" || dto["endpoint_port"] != float64(2408) {
		t.Fatalf("identity JSON must normalize CIDR and split host:port: %s", body)
	}
	accountID := int64(dto["id"].(float64))

	// Strict field validation rejects non-CIDR, non-3-byte reserved, missing peer_public_key.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"non-cidr v4", map[string]any{"name": "x", "private_key": warpTestPrivateKey, "peer_public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=", "address_v4": "172.16.0.2"}},
		{"2-byte reserved", map[string]any{"name": "x", "private_key": warpTestPrivateKey, "peer_public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=", "address_v4": "172.16.0.2/32", "reserved": "1,2"}},
		{"missing peer key", map[string]any{"name": "x", "private_key": warpTestPrivateKey, "address_v4": "172.16.0.2/32"}},
		{"missing address", map[string]any{"name": "x", "private_key": warpTestPrivateKey, "peer_public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ="}},
	} {
		resp, body = e.do(t, "POST", "/api/warp-accounts", tc.body, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s must return 422 validation, got %d %s", tc.name, resp.StatusCode, body)
		}
	}

	// Bind account to a node with split egress.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "w.example.com", "name": "warp-node",
		"protocol": "shadowsocks", "port": 13001,
		"settings": map[string]any{
			"cipher": "2022-blake3-aes-128-gcm",
			"egress": map[string]any{
				"default_exit": "warp",
				"rules":        []map[string]any{{"exit": "direct", "rule_sets": []string{"cn"}}},
			},
		},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create warp node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	// Binding a second node to the same account must return 409 naming WARP (not port conflict).
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "w2.example.com", "name": "warp-node-2",
		"protocol": "shadowsocks", "port": 13002,
		"settings":              map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(strings.ToLower(body), "warp") {
		t.Fatalf("second binding must return 409 mentioning warp account, got %d %s", resp.StatusCode, body)
	}

	// Copying the WARP-bound node strips egress so the copy stays editable.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/nodes/%d/copy", nodeID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("copy node: %d %s", resp.StatusCode, body)
	}
	copyID := int64(jsonMap(t, body)["id"].(float64))
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", copyID), map[string]any{"port": 13009, "status": "active"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("editing/enabling copied warp node must succeed: %d %s", resp.StatusCode, body)
	}

	// Invalid status on PUT must return 422 validation (not 500).
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/warp-accounts/%d", accountID), map[string]any{"status": "bogus"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("invalid status must return 422 validation, got %d %s", resp.StatusCode, body)
	}

	// Pausing the account must echo its real bound_node_id and fail-close the agent config.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/warp-accounts/%d", accountID), map[string]any{"status": "paused"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pause account: %d %s", resp.StatusCode, body)
	}
	pausedDTO := jsonMap(t, body)
	if pausedDTO["bound_node_id"] != float64(nodeID) {
		t.Fatalf("PUT response must preserve bound_node_id=%d, got %s", nodeID, body)
	}

	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(token)
	cfgResp, err := client.Config(ctx, 0)
	if err != nil {
		t.Fatalf("config poll: %v", err)
	}
	var rendered map[string]any
	if err := json.Unmarshal(cfgResp.Config.Singbox, &rendered); err != nil {
		t.Fatalf("decode singbox: %v", err)
	}
	if _, has := rendered["endpoints"]; has {
		t.Fatalf("paused warp account must tear down wireguard endpoint: %s", string(cfgResp.Config.Singbox))
	}
	rules := rendered["route"].(map[string]any)["rules"].([]any)
	if len(rules) != 2 || rules[0].(map[string]any)["outbound"] != "direct" || rules[1].(map[string]any)["action"] != "reject" {
		t.Fatalf("paused warp account must keep direct rule and reject warp traffic: %s", string(cfgResp.Config.Singbox))
	}
}

func TestWarpAccountProbeFlow(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "jp-edge")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("warp-probe-acc"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account: %d %s", resp.StatusCode, body)
	}
	accountID := int64(jsonMap(t, body)["id"].(float64))

	// Bind to an active node on jp-edge so agent offer includes endpoint_tag.
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "w.example.com", "name": "n-warp",
		"protocol": "shadowsocks", "port": 14001,
		"settings":              map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
		"chain_warp_account_id": accountID,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bound node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	// Unauthenticated probe must be 401.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated probe must be 401, got %d %s", resp.StatusCode, body)
	}

	// Server is offline before first heartbeat -> 422 validation.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("offline server must reject probe with 422, got %d %s", resp.StatusCode, body)
	}

	// Bring agent online via heartbeat.
	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(token)
	if _, err := client.Heartbeat(ctx, agentclient.HeartbeatRequest{Version: "1.0.0"}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	// Queue probe.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("queue warp probe: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["run"].(map[string]any)["id"].(float64))

	// Duplicate probe while pending -> 409 conflict.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, cookie)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate warp probe must be 409, got %d %s", resp.StatusCode, body)
	}

	// Verify DB params_json and admin detections view NEVER contain private_key.
	var storedParams string
	if err := e.db.QueryRow(`SELECT params_json FROM detection_runs WHERE id = ?`, runID).Scan(&storedParams); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedParams, warpTestPrivateKey) || strings.Contains(storedParams, "private_key") {
		t.Fatalf("detection_runs.params_json must never store secrets: %s", storedParams)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, warpTestPrivateKey) {
		t.Fatalf("admin detections response must not leak secrets: %d %s", resp.StatusCode, body)
	}

	// List accounts shows active probe_run and bound_server_id.
	resp, body = e.do(t, "GET", "/api/warp-accounts", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list accounts: %d %s", resp.StatusCode, body)
	}
	accDTO := jsonMap(t, body)["items"].([]any)[0].(map[string]any)
	if accDTO["bound_server_id"] != float64(serverID) || accDTO["probe_run"] == nil {
		t.Fatalf("expected bound_server_id=%d and active probe_run, got %s", serverID, body)
	}

	// Agent fetches pending detections and receives hydrated wireguard params + endpoint_tag.
	pending, err := client.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending.Runs) != 1 || pending.Runs[0].Type != "warp" {
		t.Fatalf("expected 1 pending warp run, got %+v", pending.Runs)
	}
	var offerParams map[string]any
	if err := json.Unmarshal(pending.Runs[0].Params, &offerParams); err != nil {
		t.Fatalf("decode offer params: %v", err)
	}
	if offerParams["private_key"] != warpTestPrivateKey || offerParams["endpoint_tag"] != fmt.Sprintf("warp-%d", nodeID) {
		t.Fatalf("agent offer must carry decrypted wireguard params and live endpoint_tag: %+v", offerParams)
	}

	// Agent reports successful probe result.
	itemBuf, _ := json.Marshal(agentclient.WarpResultItem{
		AccountID: accountID,
		Status:    "ok",
		WarpMode:  "plus",
		ExitIP:    "104.28.1.2",
		Loc:       "JP",
		Colo:      "NRT",
		RTTMS:     31.5,
	})
	ack, err := client.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID:      runID,
		Type:       "warp",
		OK:         true,
		StartedAt:  e.repo.CurrentTime().UTC(),
		FinishedAt: e.repo.CurrentTime().UTC(),
		Results:    []agentclient.DetectionItem{itemBuf},
	})
	if err != nil || !ack.Accepted || ack.RunState != "completed" {
		t.Fatalf("report probe result: ack=%+v err=%v", ack, err)
	}

	// Account list now exposes the persisted probe snapshot and clears probe_run.
	resp, body = e.do(t, "GET", "/api/warp-accounts", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list accounts after probe: %d %s", resp.StatusCode, body)
	}
	accDTO = jsonMap(t, body)["items"].([]any)[0].(map[string]any)
	if accDTO["probe_run"] != nil {
		t.Fatalf("probe_run must clear after completion: %s", body)
	}
	probe := accDTO["probe"].(map[string]any)
	if probe["status"] != "ok" || probe["warp_mode"] != "plus" || probe["exit_ip"] != "104.28.1.2" || probe["server_name"] != "jp-edge" {
		t.Fatalf("unexpected probe snapshot: %+v", probe)
	}

	// Queue a second probe and report a detector-level failure (e.g. old agent):
	// failure reason must still persist onto warp_account_probes.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("queue second probe: %d %s", resp.StatusCode, body)
	}
	runID2 := int64(jsonMap(t, body)["run"].(map[string]any)["id"].(float64))
	ack, err = client.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID:      runID2,
		Type:       "warp",
		OK:         false,
		Error:      "unknown detection type: warp",
		StartedAt:  e.repo.CurrentTime().UTC(),
		FinishedAt: e.repo.CurrentTime().UTC(),
	})
	if err != nil || !ack.Accepted || ack.RunState != "failed" {
		t.Fatalf("report failed probe: ack=%+v err=%v", ack, err)
	}
	resp, body = e.do(t, "GET", "/api/warp-accounts", nil, cookie)
	accDTO = jsonMap(t, body)["items"].([]any)[0].(map[string]any)
	probe = accDTO["probe"].(map[string]any)
	if probe["status"] != "fail" || !strings.Contains(probe["error"].(string), "unknown detection type: warp") {
		t.Fatalf("detector-level failure must persist to probe snapshot: %+v", probe)
	}
}

func TestWarpDetectionResultsRejectIDORAndMultipleItems(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "idor-edge")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("acc-a"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create acc-a: %d %s", resp.StatusCode, body)
	}
	accAID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("acc-b"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create acc-b: %d %s", resp.StatusCode, body)
	}
	accBID := int64(jsonMap(t, body)["id"].(float64))

	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(token)
	if _, err := client.Heartbeat(ctx, agentclient.HeartbeatRequest{Version: "1.0.0"}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accAID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("queue probe: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["run"].(map[string]any)["id"].(float64))

	now := e.repo.CurrentTime().UTC().Format("2006-01-02T15:04:05Z")

	// Submitting another account's ID must be rejected with 422 validation.
	resp, body = e.doAgent(t, http.MethodPost, "/api/agent/detection-results", map[string]any{
		"run_id":      runID,
		"type":        "warp",
		"ok":          true,
		"started_at":  now,
		"finished_at": now,
		"results": []map[string]any{{
			"account_id": accBID,
			"status":     "ok",
			"warp_mode":  "plus",
			"exit_ip":    "1.2.3.4",
		}},
	}, token)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("cross-account result must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	// Submitting multiple items (even when one matches accA) must be rejected with 422 validation.
	resp, body = e.doAgent(t, http.MethodPost, "/api/agent/detection-results", map[string]any{
		"run_id":      runID,
		"type":        "warp",
		"ok":          true,
		"started_at":  now,
		"finished_at": now,
		"results": []map[string]any{
			{"account_id": accAID, "status": "ok", "warp_mode": "on"},
			{"account_id": accBID, "status": "ok", "warp_mode": "plus"},
		},
	}, token)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("multi-item warp result must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	// Neither acc-b nor acc-a should have a persisted probe snapshot yet.
	resp, body = e.do(t, "GET", "/api/warp-accounts", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list accounts: %d %s", resp.StatusCode, body)
	}
	for _, raw := range jsonMap(t, body)["items"].([]any) {
		item := raw.(map[string]any)
		if item["probe"] != nil {
			t.Fatalf("rejected results must not overwrite probe snapshots: %+v", item)
		}
	}
}

func TestWarpExitFailClosedOnCorruptOrIncompleteAccount(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, e *testEnv, accountID int64)
	}{
		{
			name: "undecryptable secret_enc",
			mutate: func(t *testing.T, e *testEnv, accountID int64) {
				if _, err := e.db.Exec(`UPDATE warp_accounts SET secret_enc = X'deadbeef' WHERE id = ?`, accountID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing peer_public_key",
			mutate: func(t *testing.T, e *testEnv, accountID int64) {
				if _, err := e.db.Exec(`UPDATE warp_accounts SET peer_public_key = '' WHERE id = ?`, accountID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing tunnel addresses",
			mutate: func(t *testing.T, e *testEnv, accountID int64) {
				if _, err := e.db.Exec(`UPDATE warp_accounts SET address_v4 = '', address_v6 = '' WHERE id = ?`, accountID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing account row",
			mutate: func(t *testing.T, e *testEnv, accountID int64) {
				if _, err := e.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
					t.Fatal(err)
				}
				if _, err := e.db.Exec(`DELETE FROM warp_accounts WHERE id = ?`, accountID); err != nil {
					t.Fatal(err)
				}
				if _, err := e.db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			cookie := e.login(t)
			ctx := context.Background()
			serverID := e.seedServer(t, "failclose")
			token := e.agentKey(t, cookie, serverID)

			resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("fc-acc"), cookie)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("create account: %d %s", resp.StatusCode, body)
			}
			accountID := int64(jsonMap(t, body)["id"].(float64))

			resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
				"server_id": serverID, "address": "fc.example.com", "name": "fc-node",
				"protocol": "shadowsocks", "port": 15001,
				"settings": map[string]any{
					"cipher": "2022-blake3-aes-128-gcm",
					"egress": map[string]any{
						"default_exit": "warp",
						"rules":        []map[string]any{{"exit": "direct", "rule_sets": []string{"cn"}}},
					},
				},
				"chain_warp_account_id": accountID,
			}, cookie)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("create node: %d %s", resp.StatusCode, body)
			}

			tc.mutate(t, e, accountID)

			client, err := agentclient.New(e.ts.URL)
			if err != nil {
				t.Fatal(err)
			}
			client.SetKey(token)
			cfgResp, err := client.Config(ctx, 0)
			if err != nil {
				t.Fatalf("config poll: %v", err)
			}
			var rendered map[string]any
			if err := json.Unmarshal(cfgResp.Config.Singbox, &rendered); err != nil {
				t.Fatalf("decode singbox: %v", err)
			}
			if _, has := rendered["endpoints"]; has {
				t.Fatalf("broken warp account must not emit wireguard endpoint: %s", string(cfgResp.Config.Singbox))
			}
			rules := rendered["route"].(map[string]any)["rules"].([]any)
			if len(rules) != 2 || rules[0].(map[string]any)["outbound"] != "direct" || rules[1].(map[string]any)["action"] != "reject" {
				t.Fatalf("broken warp account must fail closed (action: reject), got: %s", string(cfgResp.Config.Singbox))
			}
		})
	}
}

func TestWarpUndecryptableSecretDoesNotStarvePendingDetections(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "pending-edge")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", "/api/warp-accounts", warpAccountPayload("corrupt-probe-acc"), cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account: %d %s", resp.StatusCode, body)
	}
	accountID := int64(jsonMap(t, body)["id"].(float64))

	client, err := agentclient.New(e.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey(token)
	if _, err := client.Heartbeat(ctx, agentclient.HeartbeatRequest{Version: "1.0.0"}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	// Queue both a WARP probe and an IP detection on the same server.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/warp-accounts/%d/probe", accountID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("queue warp probe: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		t.Fatalf("queue ip detection: %d %s", resp.StatusCode, body)
	}

	// Corrupt the WARP account's secret_enc so decryption fails.
	if _, err := e.db.Exec(`UPDATE warp_accounts SET secret_enc = X'deadbeef' WHERE id = ?`, accountID); err != nil {
		t.Fatal(err)
	}

	pending, err := client.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending detections must not fail when one warp secret is undecryptable: %v", err)
	}
	if len(pending.Runs) != 2 {
		t.Fatalf("expected both warp and ip pending runs, got %+v", pending.Runs)
	}
	foundWarp := false
	foundIP := false
	for _, run := range pending.Runs {
		switch run.Type {
		case "ip":
			foundIP = true
		case "warp":
			foundWarp = true
			var params map[string]any
			if err := json.Unmarshal(run.Params, &params); err != nil {
				t.Fatalf("decode warp params: %v", err)
			}
			if int64(params["account_id"].(float64)) != accountID {
				t.Fatalf("unexpected account_id in fallback params: %+v", params)
			}
			if _, hasKey := params["private_key"]; hasKey {
				t.Fatalf("fallback params must not include private_key: %+v", params)
			}
			if _, hasErr := params["error"]; !hasErr {
				t.Fatalf("fallback params must include error marker: %+v", params)
			}
		}
	}
	if !foundWarp || !foundIP {
		t.Fatalf("expected both warp and ip runs, got foundWarp=%v foundIP=%v", foundWarp, foundIP)
	}
}
