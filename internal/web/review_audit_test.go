package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

func TestClientIPDoesNotFallThroughToXRealIPWhenXFFPresent(t *testing.T) {
	database := openMigratedTestDB(t)
	store := repo.New(database.DB)

	sessions := adminauth.NewSessions(database.DB, time.Hour, false)
	limiter := adminauth.NewLimiter(2, time.Minute, 5*time.Minute)
	h, err := web.New(web.Options{
		DB:             database.DB,
		Repo:           store,
		Sessions:       sessions,
		Limiter:        limiter,
		AppKey:         bytes.Repeat([]byte{0x42}, 32),
		AdminUsername:  "admin",
		AdminPassword:  "strong-password-123",
		TrustedProxies: []string{"127.0.0.1/32"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Send login failures with unparseable X-Forwarded-For and rotating X-Real-IP:
	// handler must attribute them to the peer (127.0.0.1), NOT the spoofed X-Real-IP.
	for i := range 3 {
		body := `{"username":"admin","password":"wrong-password"}`
		req := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "unknown")
		req.Header.Set("X-Real-IP", fmt.Sprintf("198.51.100.%d", i+1))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status=%d want 401", i, rec.Code)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt %d: status=%d want 429 (spoofed X-Real-IP bypassed limiter)", i, rec.Code)
		}
	}
}

func TestPublicUsageValidLookupDoesNotResetFailedProbeLimiter(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	userID := e.seedUser(t, "probe")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create sub: %d %s", resp.StatusCode, body)
	}
	validToken := tokenFromSubURL(t, subscriptionURL(t, body))

	// Default newTestEnv sets Limiter.Max = 3 -> usageLimiter.Max = max(15, 20) = 20.
	// 19 invalid probes, then 1 valid lookup, then 1 more invalid probe -> 20th failure triggers lockout.
	for i := range 19 {
		r, _ := e.do(t, "POST", "/api/public/usage", map[string]string{"token": fmt.Sprintf("invalid-token-%d", i)}, nil)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("invalid probe %d: status=%d want 404", i, r.StatusCode)
		}
	}
	r, _ := e.do(t, "POST", "/api/public/usage", map[string]string{"token": validToken}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid lookup: status=%d want 200", r.StatusCode)
	}
	r, _ = e.do(t, "POST", "/api/public/usage", map[string]string{"token": "invalid-token-final"}, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("20th invalid probe: status=%d want 404", r.StatusCode)
	}
	r, _ = e.do(t, "POST", "/api/public/usage", map[string]string{"token": "invalid-token-locked"}, nil)
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("21st probe after valid lookup: status=%d want 429", r.StatusCode)
	}
}

func TestDisableSingleNodeClearsOnlineDevicesAndCallerCertIDIsStripped(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "srv")
	userID := e.seedUser(t, "u1")

	// Create HTTP node passing a spoofed settings.cert_id directly without certificate_id.
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID,
		"name":      "http-node",
		"address":   "1.2.3.4",
		"protocol":  "http",
		"port":      8080,
		"settings":  map[string]any{"cert_id": 9999},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))
	stored, err := e.repo.GetNode(context.Background(), nodeID)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(stored.ProtocolSettings), &settings); err != nil {
		t.Fatal(err)
	}
	if _, leaked := settings["cert_id"]; leaked {
		t.Fatalf("caller-supplied settings.cert_id must be stripped, got %v", settings)
	}

	// Seed an online device on this node, then disable the single node via PUT /api/nodes/{id}.
	now := time.Now().Unix()
	if _, err := e.db.Exec(`INSERT INTO online_devices (user_id, node_id, server_id, ip, online, last_seen_at, created_at) VALUES (?, ?, ?, '203.0.113.9', 1, ?, ?)`, userID, nodeID, serverID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE users SET online_count = 1 WHERE id = ?`, userID); err != nil {
		t.Fatal(err)
	}

	resp, body = e.do(t, "PUT", "/api/nodes/"+formatID(nodeID), map[string]any{"status": repo.NodeStatusDisabled}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable node: %d %s", resp.StatusCode, body)
	}
	u, err := e.repo.GetUser(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if u.OnlineCount != 0 {
		t.Fatalf("online_count=%d after disabling single node, want 0", u.OnlineCount)
	}
}
