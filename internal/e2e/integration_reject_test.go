//go:build integration

package e2e

import (
	"context"
	"encoding/json"
	"testing"

	"vps-node/internal/agentclient"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

// TestEmbeddedSingBoxValidatesRejectRulePayload proves the panel-rendered
// configuration of a ruleset carrying a reject rule loads in the embedded
// sing-box runtime: the rule renders action "reject" with no outbound, keeps
// its configured position, and adds no outbound of its own.
func TestEmbeddedSingBoxValidatesRejectRulePayload(t *testing.T) {
	env, cookie, agentKey := seedProtocols(t)

	_, out := env.do("GET", "/api/nodes?page_size=100", nil, cookie)
	items, _ := out["items"].([]any)
	if len(items) == 0 {
		t.Fatal("seedProtocols must seed at least one node")
	}
	entryNodeID := int64(items[0].(map[string]any)["id"].(float64))

	env.do("POST", "/api/routing-rulesets", map[string]any{
		"name": "reject", "enabled": true, "node_ids": []int64{entryNodeID},
		"default_exit": map[string]any{"type": "direct"},
		"rules": []any{
			map[string]any{"exit": map[string]any{"type": "reject"}, "domains_suffix": []any{"ads.example.com"}},
			map[string]any{"exit": map[string]any{"type": "direct"}, "rule_sets": []any{"cn"}},
		},
	}, cookie)

	client, err := agentclient.New(env.ts.URL)
	if err != nil {
		t.Fatalf("agent client: %v", err)
	}
	client.SetKey(agentKey)
	cfgResp, err := client.Config(context.Background(), 0)
	if err != nil {
		t.Fatalf("config poll: %v", err)
	}
	if cfgResp.Config == nil {
		t.Fatalf("expected config for the bound server: %+v", cfgResp)
	}

	var rendered struct {
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Final string           `json:"final"`
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(cfgResp.Config.Singbox, &rendered); err != nil {
		t.Fatalf("decode rendered config: %v", err)
	}
	if len(rendered.Route.Rules) != 2 {
		t.Fatalf("expected the reject rule and the direct rule, got %+v", rendered.Route.Rules)
	}
	reject := rendered.Route.Rules[0]
	if reject["action"] != "reject" {
		t.Fatalf("reject rule must render action reject, got %+v", reject)
	}
	if _, has := reject["outbound"]; has {
		t.Fatalf("reject rule must never render an outbound, got %+v", reject)
	}
	if suffixes, ok := reject["domain_suffix"].([]any); !ok || len(suffixes) != 1 || suffixes[0] != "ads.example.com" {
		t.Fatalf("reject rule must keep its matchers, got %+v", reject)
	}
	if rendered.Route.Rules[1]["outbound"] != "direct" {
		t.Fatalf("rules after a reject rule must stay active, got %+v", rendered.Route.Rules[1])
	}
	if len(rendered.Outbounds) != 1 || rendered.Outbounds[0]["tag"] != "direct" {
		t.Fatalf("reject must not add an outbound, got %+v", rendered.Outbounds)
	}

	if err := kernelsingbox.Validate(cfgResp.Config.Singbox); err != nil {
		t.Fatalf("embedded sing-box rejected the reject-rule config: %v", err)
	}
}
