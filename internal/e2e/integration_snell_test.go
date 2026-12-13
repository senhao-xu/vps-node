//go:build integration && with_quic && with_utls

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"vps-node/internal/agentclient"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

func startEntryConfig(t *testing.T, env *panelEnv, agentKey string, label string) {
	t.Helper()
	client, err := agentclient.New(env.ts.URL)
	if err != nil {
		t.Fatalf("agent client: %v", err)
	}
	client.SetKey(agentKey)
	cfgResp, err := client.Config(context.Background(), 0)
	if err != nil {
		t.Fatalf("%s config poll: %v", label, err)
	}
	if cfgResp.Config == nil {
		t.Fatalf("expected config for %s: %+v", label, cfgResp)
	}
	runtime := kernelsingbox.NewRuntime()
	if err := runtime.Start(cfgResp.Config.Singbox, userRefs(cfgResp.Users)); err != nil {
		if strings.Contains(err.Error(), "address already in use") {
			t.Skipf("%s listen ports already in use in this environment: %v", label, err)
		}
		t.Fatalf("start embedded sing-box for %s: %v", label, err)
	}
	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop embedded sing-box: %v", err)
	}
}

// TestEmbeddedSingBoxRuntimeStartsSnellChain proves the panel-rendered snell
// v6 multi-user inbound (users + relay pseudo user) and the matching chain
// outbound parse and start in the embedded sing-box runtime.
func TestEmbeddedSingBoxRuntimeStartsSnellChain(t *testing.T) {
	env := newPanelEnv(t)
	admin := env.login()

	_, out := env.do("POST", "/api/servers", map[string]string{"name": "SNELL-EXIT"}, admin)
	exitServerID := int64(out["id"].(float64))
	_, out = env.do("POST", fmt.Sprintf("/api/servers/%d/agent-key", exitServerID), nil, admin)
	exitKey, _ := out["agent_key"].(string)

	_, out = env.do("POST", "/api/nodes", map[string]any{
		"server_id": exitServerID, "address": "exit.example.com", "name": "snell-exit",
		"protocol": "snell", "port": 34000,
		"settings": map[string]any{"psk": "e2e-snell-shared-psk", "mode": "unshaped"},
	}, admin)
	if len(out) == 0 {
		t.Fatal("create snell exit failed")
	}
	exitID := int64(out["id"].(float64))

	in30 := time.Now().AddDate(0, 0, 30).UTC().Format(time.RFC3339)
	_, out = env.do("POST", "/api/users", map[string]any{
		"username": "snell-user", "transfer_enable": 1 << 30,
		"started_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		"expires_at": in30, "node_ids": []int64{exitID},
	}, admin)

	// The exit config must carry the snell inbound with the user and parse+start.
	startEntryConfig(t, env, exitKey, "snell exit")

	_, out = env.do("POST", "/api/servers", map[string]string{"name": "SNELL-ENTRY"}, admin)
	entryServerID := int64(out["id"].(float64))
	_, out = env.do("POST", fmt.Sprintf("/api/servers/%d/agent-key", entryServerID), nil, admin)
	entryKey, _ := out["agent_key"].(string)

	resp, created := env.do("POST", "/api/nodes", map[string]any{
		"server_id": entryServerID, "address": "entry.example.com", "name": "snell-entry",
		"protocol": "shadowsocks", "port": 34001,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create chained entry: %v %v", resp.StatusCode, created)
	}
	entryID := int64(created["id"].(float64))
	exitJSON, _ := json.Marshal(map[string]any{"type": "managed", "node_id": exitID})
	resp, created = env.do("POST", "/api/routing-rulesets", map[string]any{
		"name": "snell-chain", "enabled": true, "node_ids": []int64{entryID},
		"default_exit": json.RawMessage(exitJSON), "rules": []any{},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create snell chain ruleset: %v %v", resp.StatusCode, created)
	}
	startEntryConfig(t, env, entryKey, "snell chain entry")
}

// TestEmbeddedSingBoxRuntimeStartsExternalSnellExit proves a custom Clash
// {type: snell} line from a subscription source can serve as an external chain
// exit: the converted outbound is accepted by the embedded runtime.
func TestEmbeddedSingBoxRuntimeStartsExternalSnellExit(t *testing.T) {
	env := newPanelEnv(t)
	admin := env.login()

	_, out := env.do("POST", "/api/servers", map[string]string{"name": "SNELL-EXT-ENTRY"}, admin)
	entryServerID := int64(out["id"].(float64))
	_, out = env.do("POST", fmt.Sprintf("/api/servers/%d/agent-key", entryServerID), nil, admin)
	entryKey, _ := out["agent_key"].(string)

	clashYAML := "proxies:\n  - name: EXT-SNELL\n    type: snell\n    server: 203.0.113.55\n    port: 34002\n" +
		"    psk: ext-snell-psk-123\n    version: 6\n    mode: unshaped\n    udp: true\n"
	_, out = env.do("POST", "/api/custom-nodes", map[string]any{
		"name": "e2e-snell-external", "source_type": "subscription", "content": "http://127.0.0.1:1/sub",
	}, admin)
	sourceID := int64(out["id"].(float64))
	if err := env.repo.UpdateCustomNodeCache(context.Background(), sourceID, clashYAML, "", time.Now().Unix()); err != nil {
		t.Fatalf("seed clash cache: %v", err)
	}

	_, out = env.do("GET", fmt.Sprintf("/api/custom-nodes/%d/nodes", sourceID), nil, admin)
	entries := out["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("expected the snell external entry, got %v", out)
	}
	entry := entries[0].(map[string]any)
	if entry["type"] != "snell" || entry["chain_supported"] != true {
		t.Fatalf("snell external entry must be chain_supported: %v", entry)
	}

	resp, created := env.do("POST", "/api/nodes", map[string]any{
		"server_id": entryServerID, "address": "ext-entry.example.com", "name": "ext-snell-entry",
		"protocol": "shadowsocks", "port": 34003,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create external snell entry: %v %v", resp.StatusCode, created)
	}
	extNodeID := int64(created["id"].(float64))
	extExitJSON, _ := json.Marshal(map[string]any{
		"type": "custom", "custom_node_id": sourceID, "entry_key": entry["key"].(string),
	})
	resp, created = env.do("POST", "/api/routing-rulesets", map[string]any{
		"name": "ext-snell-chain", "enabled": true, "node_ids": []int64{extNodeID},
		"default_exit": json.RawMessage(extExitJSON), "rules": []any{},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create external snell ruleset: %v %v", resp.StatusCode, created)
	}
	startEntryConfig(t, env, entryKey, "external snell exit")
}
