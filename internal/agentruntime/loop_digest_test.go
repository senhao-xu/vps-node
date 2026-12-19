package agentruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
)

const (
	ownDigest       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherDigest     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	codeDriftNotice = "agent code differs from the code expected by the panel"
	versionNotice   = "agent version differs from panel version"
)

// digestLoop serves heartbeats with a configurable expected Agent code digest
// and records every heartbeat body.
func digestLoop(t *testing.T, digest string, logs *bytes.Buffer) (*Loop, func(string), func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	expected := ""
	var sent []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		sent = append(sent, body)
		wanted := expected
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
			"panel_version": "panel-build", "expected_agent_digest": wanted,
		})
	}))
	t.Cleanup(srv.Close)

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 4},
		Client:  client,
		State:   &agentstate.State{},
		Kernel:  &stubKernel{},
		Metrics: stubMetrics{},
		Logger:  slog.New(slog.NewTextHandler(logs, nil)),
		Version: "agent-build",
		Digest:  digest,
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("ensure identity: %v", err)
	}
	return loop,
		func(value string) { mu.Lock(); expected = value; mu.Unlock() },
		func() []map[string]any { mu.Lock(); defer mu.Unlock(); return append([]map[string]any(nil), sent...) }
}

func count(logs *bytes.Buffer, message string) int {
	return strings.Count(logs.String(), message)
}

// An agent image that was not rebuilt for a panel-only release differs in
// version but not in code: digests keep it quiet, versions alone do not.
func TestHeartbeatWarnsAboutCodeDriftNotVersionDrift(t *testing.T) {
	logs := &bytes.Buffer{}
	loop, expect, sent := digestLoop(t, ownDigest, logs)

	expect(otherDigest)
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := sent()[0]["digest"]; got != ownDigest {
		t.Fatalf("heartbeat must report the Agent code digest, got %v", got)
	}
	if count(logs, codeDriftNotice) != 1 || count(logs, versionNotice) != 0 {
		t.Fatalf("other expected code must warn about code drift exactly once: %s", logs)
	}

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if count(logs, codeDriftNotice) != 1 {
		t.Fatalf("the same expectation must not warn again: %s", logs)
	}

	// The panel now ships this agent's code under another version string.
	expect(ownDigest)
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if count(logs, codeDriftNotice) != 1 || count(logs, versionNotice) != 0 {
		t.Fatalf("same code with another version string must stay quiet: %s", logs)
	}

	// Back to other code: the expectation changed, so it warns once more.
	expect(otherDigest)
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if count(logs, codeDriftNotice) != 2 {
		t.Fatalf("a changed expectation must warn again: %s", logs)
	}
}

// Without a digest on either side the build versions decide, as before.
func TestHeartbeatFallsBackToVersionsWithoutDigests(t *testing.T) {
	for name, tc := range map[string]struct{ agent, panel string }{
		"agent without digest": {agent: "", panel: otherDigest},
		"panel without digest": {agent: ownDigest, panel: ""},
	} {
		t.Run(name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			loop, expect, sent := digestLoop(t, tc.agent, logs)
			expect(tc.panel)
			if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
				t.Fatalf("heartbeat: %v", err)
			}
			if got, _ := sent()[0]["digest"].(string); got != tc.agent {
				t.Fatalf("heartbeat digest must be %q, got %v", tc.agent, got)
			}
			if count(logs, versionNotice) != 1 || count(logs, codeDriftNotice) != 0 {
				t.Fatalf("versions must decide when a digest is missing: %s", logs)
			}
		})
	}
}
