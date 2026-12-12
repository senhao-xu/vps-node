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

func newPanelVersionLoop(t *testing.T, version string, logs *bytes.Buffer, panelVersion func() string) *Loop {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
			"panel_version": panelVersion(),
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
		Version: version,
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("ensure identity: %v", err)
	}
	return loop
}

func warningsAboutVersionDrift(logs *bytes.Buffer) int {
	var mu sync.Mutex
	mu.Lock()
	defer mu.Unlock()
	return strings.Count(logs.String(), "agent version differs from panel version")
}

func TestHeartbeatWarnsOncePerPanelVersion(t *testing.T) {
	var mu sync.Mutex
	panelVersion := ""
	version := func() string {
		mu.Lock()
		defer mu.Unlock()
		return panelVersion
	}
	logs := &bytes.Buffer{}
	loop := newPanelVersionLoop(t, "1.0.0", logs, version)

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 0 {
		t.Fatalf("empty panel_version must stay quiet, got %d warnings", got)
	}

	mu.Lock()
	panelVersion = "2.0.0"
	mu.Unlock()
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 1 {
		t.Fatalf("a mismatching panel version must warn exactly once, got %d warnings", got)
	}

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 1 {
		t.Fatalf("the same panel version must not warn again, got %d warnings", got)
	}

	mu.Lock()
	panelVersion = "3.0.0"
	mu.Unlock()
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 2 {
		t.Fatalf("a changed panel version must warn once more, got %d warnings", got)
	}

	mu.Lock()
	panelVersion = ""
	mu.Unlock()
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 2 {
		t.Fatalf("an empty panel version must not warn, got %d warnings", got)
	}

	mu.Lock()
	panelVersion = "dev"
	mu.Unlock()
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := warningsAboutVersionDrift(logs); got != 2 {
		t.Fatalf("a \"dev\" panel version must not warn, got %d warnings", got)
	}
}

func TestHeartbeatMatchingPanelVersionStaysQuiet(t *testing.T) {
	var mu sync.Mutex
	panelVersion := "1.0.0"
	version := func() string {
		mu.Lock()
		defer mu.Unlock()
		return panelVersion
	}
	logs := &bytes.Buffer{}
	loop := newPanelVersionLoop(t, "1.0.0", logs, version)

	for i := 0; i < 3; i++ {
		if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
			t.Fatalf("heartbeat %d: %v", i, err)
		}
	}
	if got := warningsAboutVersionDrift(logs); got != 0 {
		t.Fatalf("a matching panel version must never warn, got %d warnings", got)
	}
}
