package web_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

// newPanelVersionEnv builds the default handler with a fixed panel build
// version so tests can assert where panel_version is exposed.
func newPanelVersionEnv(t *testing.T, panelVersion string) *testEnv {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("app key: %v", err)
	}
	handler, err := web.New(web.Options{
		DB:            d.DB,
		Repo:          repo.New(d.DB),
		Sessions:      adminauth.NewSessions(d.DB, time.Hour, false),
		Limiter:       adminauth.NewLimiter(3, time.Minute, time.Minute),
		AppKey:        key,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		AdminUsername: testAdminUser,
		AdminPassword: testAdminPass,
		PanelVersion:  panelVersion,
	})
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return &testEnv{ts: ts, repo: repo.New(d.DB), db: d, appKey: key}
}

func TestPanelVersionOnServerPayloads(t *testing.T) {
	const version = "v9.9.9-test"
	e := newPanelVersionEnv(t, version)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.doAgent(t, "POST", "/api/agent/heartbeat", validHB(), token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["panel_version"]; got != version {
		t.Fatalf("heartbeat response must carry panel_version %s, got %s", version, body)
	}

	resp, body = e.do(t, "GET", "/api/servers", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server list: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 server, got %s", body)
	}
	if got := items[0].(map[string]any)["panel_version"]; got != version {
		t.Fatalf("server list must carry panel_version %s, got %s", version, body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server detail: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["panel_version"]; got != version {
		t.Fatalf("server detail must carry panel_version %s, got %s", version, body)
	}

	resp, body = e.do(t, "POST", "/api/servers", map[string]string{"name": "s2"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("server create: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["panel_version"]; got != version {
		t.Fatalf("server create must carry panel_version %s, got %s", version, body)
	}
}

func TestPanelVersionUnknownOmittedValueIsStillPresent(t *testing.T) {
	e := newPanelVersionEnv(t, "")
	cookie := e.login(t)
	e.seedServer(t, "s1")

	resp, body := e.do(t, "GET", "/api/servers", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server list: %d %s", resp.StatusCode, body)
	}
	item := jsonMap(t, body)["items"].([]any)[0].(map[string]any)
	got, ok := item["panel_version"]
	if !ok {
		t.Fatalf("panel_version field must always be present, got %s", body)
	}
	if got != "" {
		t.Fatalf("panel_version must be empty without injection, got %v", got)
	}
}
