package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentruntime"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
)

func TestPublicIPRefreshEndToEndFlow(t *testing.T) {
	env := newPanelEnv(t)
	cookie := env.login()
	_, out := env.do("POST", "/api/servers", map[string]string{"name": "HK-01"}, cookie)
	serverID := int64(out["id"].(float64))
	agentKey := out["agent_key"].(string)
	if agentKey == "" {
		t.Fatal("expected agent_key")
	}

	var mu sync.Mutex
	address, v4Probes := "203.0.113.7", 0
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v4" {
			v4Probes++
		}
		_, _ = w.Write([]byte(address))
	}))
	t.Cleanup(probe.Close)

	client, err := agentclient.New(env.ts.URL)
	if err != nil {
		t.Fatalf("new agent client: %v", err)
	}
	loop := agentruntime.NewLoop(agentruntime.LoopOptions{
		Config:   &config.Agent{PanelURL: env.ts.URL, AgentKey: agentKey, ServerID: serverID},
		Client:   client,
		State:    &agentstate.State{},
		Version:  "0.1.0-test",
		PublicIP: agentruntime.NewPublicIPProvider("", "", probe.URL+"/v4", probe.URL+"/v6"),
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("ensure identity: %v", err)
	}

	heartbeat := func() {
		t.Helper()
		if err := loop.HeartbeatOnce(context.Background()); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
	}
	observed := func() (string, any) {
		t.Helper()
		_, detail := env.do("GET", fmt.Sprintf("/api/servers/%d", serverID), nil, cookie)
		return detail["observed_ip"].(string), detail["public_ip_refreshed_at"]
	}
	probes := func() int {
		mu.Lock()
		defer mu.Unlock()
		return v4Probes
	}
	setAddress := func(ip string) {
		mu.Lock()
		address = ip
		mu.Unlock()
	}

	heartbeat()
	if got, refreshedAt := observed(); got != "203.0.113.7" || refreshedAt != nil {
		t.Fatalf("observed_ip=%q public_ip_refreshed_at=%v want the probed address and no refresh yet", got, refreshedAt)
	}

	_, out = env.do("POST", fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverID), nil, cookie)
	if out["queued"] != true {
		t.Fatalf("refresh request must be accepted, got %v", out)
	}

	// This heartbeat only collects the command: the addresses are served from
	// the agent's probe cache.
	heartbeat()
	if got, refreshedAt := observed(); got != "203.0.113.7" || refreshedAt != nil {
		t.Fatalf("collecting the command must not refresh yet, got observed_ip=%q public_ip_refreshed_at=%v", got, refreshedAt)
	}
	if got := probes(); got != 1 {
		t.Fatalf("the cached address must not be re-probed, got %d probe requests", got)
	}

	setAddress("198.51.100.4")
	heartbeat()
	got, refreshedAt := observed()
	if got != "198.51.100.4" {
		t.Fatalf("observed_ip=%q want the re-probed address", got)
	}
	if refreshedAt == nil {
		t.Fatal("the forced refresh must stamp public_ip_refreshed_at")
	}
	if got := probes(); got != 2 {
		t.Fatalf("the forced refresh must probe once, got %d probe requests", got)
	}

	heartbeat()
	if got, refreshedAt := observed(); got != "198.51.100.4" || refreshedAt == nil {
		t.Fatalf("observed_ip=%q public_ip_refreshed_at=%v want the refresh result to persist", got, refreshedAt)
	}
	if got := probes(); got != 2 {
		t.Fatalf("the refreshed addresses must be cached again, got %d probe requests", got)
	}
}
