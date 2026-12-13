package web_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
)

const snellTestPSK = "snell-panel-psk-123"

func TestSnellCreateValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "snell")

	cases := []struct {
		name     string
		settings map[string]any
	}{
		{"missing psk", map[string]any{}},
		{"short psk", map[string]any{"psk": "tooshort"}},
		{"long psk", map[string]any{"psk": strings.Repeat("a", 256)}},
		{"bad mode", map[string]any{"psk": snellTestPSK, "mode": "turbo"}},
		{"unknown key", map[string]any{"psk": snellTestPSK, "obfs": map[string]any{"open": true}}},
		{"psk not a string", map[string]any{"psk": 12345678}},
	}
	for i, tc := range cases {
		resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
			"server_id": serverID, "address": "node.example.com", "name": fmt.Sprintf("bad-%d", i), "protocol": "snell",
			"port": 30000 + i, "settings": tc.settings,
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: expected 422 validation, got %d %s", tc.name, resp.StatusCode, body)
		}
	}

	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "node.example.com", "name": "good", "protocol": "snell", "port": 30100,
		"settings": map[string]any{"psk": snellTestPSK, "mode": "unshaped"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	if created["protocol"] != "snell" {
		t.Fatalf("unexpected protocol: %s", body)
	}
	assertNoSecrets(t, body, snellTestPSK)
}

func TestSnellUpdatePreservesPSKAndRendersAgentConfig(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "snell")

	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "node.example.com", "name": "snell", "protocol": "snell", "port": 31000,
		"settings": map[string]any{"psk": snellTestPSK},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	// An empty patch keeps the encrypted psk and an omitted mode stays unset.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"settings": map[string]any{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retain: %d %s", resp.StatusCode, body)
	}
	node, err := e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	storedSecret := decodeStoredSecret(t, e.appKey, node.SecretEnc)
	if storedSecret["psk"] != snellTestPSK {
		t.Fatalf("partial update must preserve the encrypted psk, got %v", storedSecret)
	}
	if strings.Contains(node.ProtocolSettings, "psk") {
		t.Fatalf("psk must never be stored in plain protocol_settings: %s", node.ProtocolSettings)
	}

	// A mode-only patch keeps the psk.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"settings": map[string]any{"mode": "unshaped"}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mode patch: %d %s", resp.StatusCode, body)
	}
	node, err = e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if storedSecret = decodeStoredSecret(t, e.appKey, node.SecretEnc); storedSecret["psk"] != snellTestPSK {
		t.Fatalf("mode patch must preserve the encrypted psk, got %v", storedSecret)
	}
	if !strings.Contains(node.ProtocolSettings, `"mode":"unshaped"`) {
		t.Fatalf("mode must be stored as a plain setting, got %s", node.ProtocolSettings)
	}

	// Agent config renders the snell v6 multi-user inbound with uuid userkeys.
	userID := e.seedUser(t, "snell-user")
	if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	token := e.agentKey(t, cookie, serverID)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	inbound := m["config"].(map[string]any)["singbox"].(map[string]any)["inbounds"].([]any)[0].(map[string]any)
	if inbound["type"] != "snell" || inbound["tag"] != fmt.Sprintf("snell-%d", nodeID) {
		t.Fatalf("unexpected inbound: %s", body)
	}
	if inbound["version"].(float64) != 6 || inbound["psk"] != snellTestPSK || inbound["mode"] != "unshaped" {
		t.Fatalf("unexpected snell inbound fields: %s", body)
	}
	users := inbound["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("expected 1 user, got %s", body)
	}
	snellUser := users[0].(map[string]any)
	u, _ := e.repo.GetUser(ctx, userID)
	if snellUser["name"] != fmt.Sprintf("u-%d", userID) || snellUser["userkey"] != u.UUID {
		t.Fatalf("snell user must authenticate with the panel uuid, got %v", snellUser)
	}
	userDTO := agentUserByUUID(t, m, u.UUID)
	if userDTO == nil {
		t.Fatalf("expected user in payload: %s", body)
	}
	credential := userDTO["nodes"].([]any)[0].(map[string]any)["credential"].(map[string]any)
	if credential["contract"] != "snell-v1" || credential["userkey"] != u.UUID {
		t.Fatalf("snell credential must follow snell-v1, got %v", credential)
	}
}

func TestSnellChainExitRendering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	exitServer := e.seedServer(t, "snell-exit")
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": exitServer, "address": "exit.example.com", "name": "snell-exit", "protocol": "snell", "port": 31100,
		"settings": map[string]any{"psk": snellTestPSK, "mode": "unsafe-raw"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create exit: %d %s", resp.StatusCode, body)
	}
	exitID := int64(jsonMap(t, body)["id"].(float64))

	entryServer := e.seedServer(t, "entry")
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": entryServer, "address": "entry.example.com", "name": "entry", "protocol": "shadowsocks", "port": 31101,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create entry: %d %s", resp.StatusCode, body)
	}
	entryID := int64(jsonMap(t, body)["id"].(float64))
	seedRuleSet(t, e, cookie, "snell-exit-rs", []int64{entryID},
		map[string]any{"type": "managed", "node_id": exitID}, nil)

	// Exit side: the inbound carries the relay pseudo user with the derived userkey.
	token := e.agentKey(t, cookie, exitServer)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exit config: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	inbound := m["config"].(map[string]any)["singbox"].(map[string]any)["inbounds"].([]any)[0].(map[string]any)
	users := inbound["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("expected the relay pseudo user only, got %s", body)
	}
	relay := users[0].(map[string]any)
	// The entry server id is the second seeded server; resolve it from the repo.
	servers, err := e.repo.ListServers(ctx)
	if err != nil {
		t.Fatalf("list servers: %v", err)
	}
	var entryServerID int64
	for _, s := range servers {
		if s.Name == "entry" {
			entryServerID = s.ID
		}
	}
	if relay["name"] != singbox.RelayUserName(entryServerID) ||
		relay["userkey"] != singbox.DeriveRelayUserkey(e.appKey, exitID, entryServerID) {
		t.Fatalf("snell relay user mismatch: %v", relay)
	}

	// Entry side: the chain outbound mirrors psk + mode with the derived userkey, no TLS.
	token = e.agentKey(t, cookie, entryServer)
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("entry config: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	outbounds := m["config"].(map[string]any)["singbox"].(map[string]any)["outbounds"].([]any)
	var chain map[string]any
	for _, raw := range outbounds {
		if ob := raw.(map[string]any); ob["tag"] == fmt.Sprintf("exit-managed-%d", exitID) {
			chain = ob
		}
	}
	if chain == nil {
		t.Fatalf("expected a snell chain outbound: %s", body)
	}
	if chain["version"].(float64) != 6 || chain["psk"] != snellTestPSK || chain["mode"] != "unsafe-raw" ||
		chain["userkey"] != singbox.DeriveRelayUserkey(e.appKey, exitID, entryServerID) {
		t.Fatalf("unexpected snell chain outbound: %v", chain)
	}
	if _, has := chain["tls"]; has {
		t.Fatalf("snell chain outbound must not carry tls: %v", chain)
	}
}

func decodeStoredSecret(t *testing.T, appKey []byte, secretEnc []byte) map[string]any {
	t.Helper()
	if len(secretEnc) == 0 {
		t.Fatal("expected stored secret material")
	}
	plain, err := secrets.Decrypt(appKey, secretEnc)
	if err != nil {
		t.Fatalf("decrypt secret: %v", err)
	}
	stored := map[string]any{}
	if err := json.Unmarshal(plain, &stored); err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	return stored
}

func TestSnellSubscriptionOutput(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "sub")

	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "snell.example.com", "name": "snell", "protocol": "snell", "port": 31200,
		"settings": map[string]any{"psk": snellTestPSK, "mode": "unshaped"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	userID := e.seedUser(t, "snell-sub-user")
	if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/users/%d/subscription", userID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscription: %d %s", resp.StatusCode, body)
	}
	link := subscriptionURL(t, body)

	resp, body = e.do(t, "GET", extractPath(link)+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("general subscription: %d %s", resp.StatusCode, body)
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("general subscription is not base64: %v", err)
	}
	text := string(decoded)
	u, _ := e.repo.GetUser(ctx, userID)
	want := "snell://" + snellTestPSK + "@snell.example.com:31200?mode=unshaped&userkey=" + u.UUID + "&version=6#snell"
	if !strings.Contains(text, want) {
		t.Fatalf("general subscription must carry the snell link, got %q", text)
	}
	if strings.Contains(text, snellTestPSK) && !strings.Contains(text, "snell://") {
		t.Fatalf("psk leaked outside the snell link: %q", text)
	}

	resp, body = e.do(t, "GET", extractPath(link)+"?flag=clash-meta", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clash subscription: %d %s", resp.StatusCode, body)
	}
	var clash map[string]any
	if err := yaml.Unmarshal([]byte(body), &clash); err != nil {
		t.Fatalf("clash output is not yaml: %v", err)
	}
	proxies, _ := clash["proxies"].([]any)
	if len(proxies) != 1 {
		t.Fatalf("expected exactly the snell proxy, got %v", proxies)
	}
	proxy := proxies[0].(map[string]any)
	if proxy["type"] != "snell" || proxy["psk"] != snellTestPSK || proxy["version"] != 6 ||
		proxy["userkey"] != u.UUID || proxy["mode"] != "unshaped" || proxy["udp"] != true {
		t.Fatalf("unexpected snell clash proxy: %v", proxy)
	}
}
