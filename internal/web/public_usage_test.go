package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func tokenFromSubURL(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse subscription url %q: %v", rawURL, err)
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 {
		t.Fatalf("unexpected subscription path %q", parsed.Path)
	}
	return parts[len(parts)-1]
}

func TestPublicUsageLookupPrivacyAndRotation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	if res, body := e.do(t, "PUT", "/api/settings", map[string]any{
		"subscribe_name": "My Fast Proxy",
		"public_status":  true,
	}, cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("settings update: %d %s", res.StatusCode, body)
	}

	userID := e.seedUser(t, "alice")
	if err := e.repo.AddUserUsedBytes(context.Background(), userID, 150, 350); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create subscription: %d %s", resp.StatusCode, body)
	}
	subURL := subscriptionURL(t, body)
	token := tokenFromSubURL(t, subURL)

	// Lookup works without admin auth and sets Cache-Control: no-store.
	resp, body = e.do(t, "POST", "/api/public/usage", map[string]string{"token": token}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public usage: %d %s", resp.StatusCode, body)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}

	m := jsonMap(t, body)
	if m["username"] != "user-alice" || m["status"] != "active" || m["availability"] != "active" {
		t.Fatalf("unexpected status fields: %v", m)
	}
	if m["u"] != float64(150) || m["d"] != float64(350) || m["used_bytes"] != float64(500) || m["remaining_bytes"] != float64(500) || m["used_percent"] != float64(50) {
		t.Fatalf("unexpected traffic fields: %v", m)
	}
	if m["service_name"] != "My Fast Proxy" || m["subscription_url"] != subURL || m["public_status"] != true {
		t.Fatalf("unexpected service fields: %v", m)
	}
	// Ensure sensitive internal fields are never returned.
	for _, forbidden := range []string{"id", "uuid", "token_hash", "group_ids", "traffic_source", "node_count"} {
		if _, exists := m[forbidden]; exists {
			t.Fatalf("public usage leaked forbidden field %q: %s", forbidden, body)
		}
	}

	// Rotating the subscription immediately invalidates the old token.
	resp, body = e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription/rotate", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate: %d %s", resp.StatusCode, body)
	}
	newToken := tokenFromSubURL(t, subscriptionURL(t, body))

	resp, _ = e.do(t, "POST", "/api/public/usage", map[string]string{"token": token}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("old token status = %d, want 404", resp.StatusCode)
	}
	resp, body = e.do(t, "POST", "/api/public/usage", map[string]string{"token": newToken}, nil)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["username"] != "user-alice" {
		t.Fatalf("new token lookup: %d %s", resp.StatusCode, body)
	}
}

func TestPublicUsageAvailabilityStates(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	userID := e.seedUser(t, "states")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	token := tokenFromSubURL(t, subscriptionURL(t, body))

	checkAvailability := func(wantStatus, wantAvail string) {
		t.Helper()
		res, b := e.do(t, "POST", "/api/public/usage", map[string]string{"token": token}, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("lookup failed: %d %s", res.StatusCode, b)
		}
		m := jsonMap(t, b)
		if m["status"] != wantStatus || m["availability"] != wantAvail {
			t.Fatalf("got status=%v availability=%v, want %s/%s", m["status"], m["availability"], wantStatus, wantAvail)
		}
	}

	// Exhausted quota still allows viewing the usage page so the user knows why.
	if err := e.repo.AddUserUsedBytes(context.Background(), userID, 600, 500); err != nil {
		t.Fatal(err)
	}
	checkAvailability("active", "exhausted")

	// Future start date.
	if _, err := e.db.Exec(`UPDATE users SET u = 0, d = 0, started_at = ? WHERE id = ?`, time.Now().Add(time.Hour).Unix(), userID); err != nil {
		t.Fatal(err)
	}
	checkAvailability("active", "not_started")

	// Expired user.
	if _, err := e.db.Exec(`UPDATE users SET started_at = NULL, expires_at = ? WHERE id = ?`, time.Now().Add(-time.Hour).Unix(), userID); err != nil {
		t.Fatal(err)
	}
	checkAvailability("expired", "expired")

	// Disabled user.
	if err := e.repo.SetUserStatus(context.Background(), userID, repo.UserStatusDisabled); err != nil {
		t.Fatal(err)
	}
	checkAvailability("disabled", "disabled")
}

func TestPublicUsageTrafficSeriesIsolationAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	aliceID := e.seedUser(t, "alice")
	bobID := e.seedUser(t, "bob")

	resp, body := e.do(t, "POST", "/api/users/"+formatID(aliceID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	aliceToken := tokenFromSubURL(t, subscriptionURL(t, body))

	if err := e.repo.InsertTrafficRecords(context.Background(), []repo.NewTrafficRecord{
		{UserID: aliceID, NodeID: nodeID, ServerID: serverID, U: 100, D: 250, CreatedAt: fixedTrafficBase.Add(-90 * time.Minute)},
		{UserID: aliceID, NodeID: nodeID, ServerID: serverID, U: 20, D: 30, CreatedAt: fixedTrafficBase.Add(-20 * time.Minute)},
		{UserID: bobID, NodeID: nodeID, ServerID: serverID, U: 9999, D: 8888, CreatedAt: fixedTrafficBase.Add(-30 * time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}

	resp, body = e.do(t, "POST", "/api/public/usage/traffic", map[string]string{
		"token":  aliceToken,
		"from":   fixedTrafficBase.Add(-2 * time.Hour).Format(time.RFC3339),
		"to":     fixedTrafficBase.Format(time.RFC3339),
		"bucket": "hour",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public traffic series: %d %s", resp.StatusCode, body)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 120 || series.TotalDownloadBytes != 280 || len(series.Series) != 2 {
		t.Fatalf("unexpected series (must exclude bob): %+v", series)
	}

	// Validation checks.
	resp, _ = e.do(t, "POST", "/api/public/usage", map[string]string{"token": "   "}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty token status = %d, want 400", resp.StatusCode)
	}
	resp, _ = e.do(t, "POST", "/api/public/usage/traffic", map[string]string{
		"token":  aliceToken,
		"bucket": "week",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid bucket status = %d, want 400", resp.StatusCode)
	}
	resp, _ = e.do(t, "POST", "/api/public/usage/traffic", map[string]string{
		"token": aliceToken,
		"from":  "not-a-time",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid from status = %d, want 400", resp.StatusCode)
	}
}

func TestPublicUsageRateLimiting(t *testing.T) {
	e := newTestEnv(t)

	// In testEnv, limiter.Max is 3 -> usageLimiter max is 20 (floor).
	for i := 0; i < 20; i++ {
		resp, _ := e.do(t, "POST", "/api/public/usage", map[string]string{"token": "wrong-token"}, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("attempt %d: status = %d, want 404", i+1, resp.StatusCode)
		}
	}
	resp, body := e.do(t, "POST", "/api/public/usage", map[string]string{"token": "wrong-token"}, nil)
	if resp.StatusCode != http.StatusTooManyRequests || errorCode(t, body) != "rate_limited" {
		t.Fatalf("21st attempt: status = %d body = %s, want 429 rate_limited", resp.StatusCode, body)
	}
}
