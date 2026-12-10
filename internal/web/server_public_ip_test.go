package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

const refreshedProbeIPv4 = "198.51.100.42"

// heartbeatResponse sends one heartbeat as the server's agent and returns the
// status plus the decoded response body, which carries the refresh command.
func heartbeatResponse(t *testing.T, e *testEnv, agentKey string, extra map[string]any) (int, map[string]any) {
	t.Helper()
	body := validHB()
	for k, v := range extra {
		body[k] = v
	}
	resp, raw := e.doAgent(t, "POST", "/api/agent/heartbeat", body, agentKey)
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode heartbeat response %q: %v", raw, err)
	}
	return resp.StatusCode, out
}

func serverDetail(t *testing.T, e *testEnv, cookie *http.Cookie, serverID int64) map[string]any {
	t.Helper()
	resp, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get server: %d %s", resp.StatusCode, body)
	}
	return jsonMap(t, body)
}

func newPublicIPRefreshEnv(t *testing.T) (e *testEnv, cookie *http.Cookie, serverID int64, agentKey string) {
	t.Helper()
	e = newTestEnv(t)
	cookie = e.login(t)
	serverID = e.seedServer(t, "s1")
	agentKey = e.agentKey(t, cookie, serverID)
	return e, cookie, serverID, agentKey
}

func TestServerPublicIPRefreshLifecycle(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)
	path := fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverID)

	detail := serverDetail(t, e, cookie, serverID)
	if got, ok := detail["public_ip_refreshed_at"]; !ok || got != nil {
		t.Fatalf("public_ip_refreshed_at=%v (present=%v) want null before any refresh", got, ok)
	}

	resp, body := e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusAccepted || jsonMap(t, body)["queued"] != true {
		t.Fatalf("refresh request: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("a request while one is already waiting must be 409 conflict, got %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["error"].(map[string]any)["message"]; got != "a public IP refresh is already waiting for the agent" {
		t.Fatalf("unexpected conflict message %q", got)
	}

	status, hb := heartbeatResponse(t, e, agentKey, nil)
	if status != http.StatusOK || hb["refresh_public_ip"] != true {
		t.Fatalf("the next heartbeat must carry the waiting command, got %d %v", status, hb)
	}
	_, hb = heartbeatResponse(t, e, agentKey, nil)
	if _, repeated := hb["refresh_public_ip"]; repeated {
		t.Fatalf("a delivered command must not be repeated, got %v", hb)
	}

	resp, body = e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusAccepted || jsonMap(t, body)["queued"] != true {
		t.Fatalf("a delivered request must free the slot for a new one: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("one waiting request per server, got %d %s", resp.StatusCode, body)
	}

	status, hb = heartbeatResponse(t, e, agentKey, map[string]any{
		"public_ip": refreshedProbeIPv4, "public_ip_refreshed": true,
	})
	if status != http.StatusOK || hb["ok"] != true {
		t.Fatalf("heartbeat reporting the refresh: %d %v", status, hb)
	}
	detail = serverDetail(t, e, cookie, serverID)
	first, _ := detail["public_ip_refreshed_at"].(string)
	if first == "" {
		t.Fatalf("public_ip_refreshed_at=%v want the completion time", detail["public_ip_refreshed_at"])
	}
	if parsed, err := time.Parse(time.RFC3339Nano, first); err != nil {
		t.Fatalf("public_ip_refreshed_at=%q is not an RFC3339 timestamp: %v", first, err)
	} else if parsed.Location() != time.UTC {
		t.Fatalf("public_ip_refreshed_at=%q must be UTC", first)
	}
	if got := detail["observed_ip"]; got != refreshedProbeIPv4 {
		t.Fatalf("observed_ip=%v want the address reported with the refresh", got)
	}

	heartbeatResponse(t, e, agentKey, map[string]any{"public_ip_refreshed": true})
	second := serverDetail(t, e, cookie, serverID)["public_ip_refreshed_at"]
	if second == first || second == nil {
		t.Fatalf("a second completion must advance public_ip_refreshed_at, got %v after %v", second, first)
	}

	resp, body = e.do(t, "GET", "/api/servers", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list servers: %d %s", resp.StatusCode, body)
	}
	for _, raw := range jsonMap(t, body)["items"].([]any) {
		if _, ok := raw.(map[string]any)["public_ip_refreshed_at"]; ok {
			t.Fatalf("the server list must not expose public_ip_refreshed_at: %s", body)
		}
	}
}

func TestServerPublicIPRefreshIsScopedToItsServer(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverA := e.seedServer(t, "a")
	serverB := e.seedServer(t, "b")
	keyA := e.agentKey(t, cookie, serverA)
	keyB := e.agentKey(t, cookie, serverB)

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverA), nil, cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("refresh request: %d %s", resp.StatusCode, body)
	}

	status, hb := heartbeatResponse(t, e, keyB, nil)
	if status != http.StatusOK || hb["refresh_public_ip"] != nil {
		t.Fatalf("another server's agent must not receive the command, got %d %v", status, hb)
	}
	_, hb = heartbeatResponse(t, e, keyA, nil)
	if hb["refresh_public_ip"] != true {
		t.Fatalf("the addressed server's agent must receive the command, got %v", hb)
	}
	_, hb = heartbeatResponse(t, e, keyB, nil)
	if hb["refresh_public_ip"] != nil {
		t.Fatalf("the command must stay with its own server after delivery, got %v", hb)
	}

	heartbeatResponse(t, e, keyA, map[string]any{"public_ip_refreshed": true})
	if got := serverDetail(t, e, cookie, serverA)["public_ip_refreshed_at"]; got == nil {
		t.Fatal("the reporting server must record the completion time")
	}
	if got := serverDetail(t, e, cookie, serverB)["public_ip_refreshed_at"]; got != nil {
		t.Fatalf("another server must not record the completion, got %v", got)
	}

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverB), nil, cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("each server has its own request slot: %d %s", resp.StatusCode, body)
	}
}

func TestServerPublicIPRefreshSurvivesFailedHeartbeat(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)
	path := fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverID)

	resp, body := e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("refresh request: %d %s", resp.StatusCode, body)
	}

	// The liveness write of this heartbeat succeeds, but a later read cannot,
	// so no response is written: the command must not be consumed by it.
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `ALTER TABLE traffic_batches RENAME TO traffic_batches_unavailable`); err != nil {
		t.Fatalf("break a heartbeat read: %v", err)
	}
	t.Cleanup(func() {
		_, _ = e.db.Exec(`ALTER TABLE traffic_batches_unavailable RENAME TO traffic_batches`)
	})
	resp, body = e.doAgent(t, "POST", "/api/agent/heartbeat", validHB(), agentKey)
	if resp.StatusCode != http.StatusInternalServerError || errorCode(t, body) != "internal" {
		t.Fatalf("the broken heartbeat must fail, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", path, nil, cookie)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("a failed heartbeat must leave the request waiting, got %d %s", resp.StatusCode, body)
	}

	if _, err := e.db.ExecContext(ctx, `ALTER TABLE traffic_batches_unavailable RENAME TO traffic_batches`); err != nil {
		t.Fatalf("restore the heartbeat read: %v", err)
	}
	_, hb := heartbeatResponse(t, e, agentKey, nil)
	if hb["refresh_public_ip"] != true {
		t.Fatalf("the request kept across the failed heartbeat must be delivered now, got %v", hb)
	}
}

func TestServerPublicIPRefreshReportCountsOnlyWhenHeartbeatIsAccepted(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)

	// This heartbeat fails at its liveness write, so the addresses it reports
	// are not stored: the report must not count as a completed refresh.
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `CREATE TRIGGER reject_heartbeat BEFORE UPDATE ON servers
		BEGIN SELECT RAISE(ABORT, 'heartbeat rejected'); END`); err != nil {
		t.Fatalf("install the rejecting trigger: %v", err)
	}
	t.Cleanup(func() { _, _ = e.db.Exec(`DROP TRIGGER IF EXISTS reject_heartbeat`) })

	rejectedReport := validHB()
	rejectedReport["public_ip_refreshed"] = true
	resp, body := e.doAgent(t, "POST", "/api/agent/heartbeat", rejectedReport, agentKey)
	if resp.StatusCode != http.StatusInternalServerError || errorCode(t, body) != "internal" {
		t.Fatalf("the rejected heartbeat must fail, got %d %s", resp.StatusCode, body)
	}
	if got := serverDetail(t, e, cookie, serverID)["public_ip_refreshed_at"]; got != nil {
		t.Fatalf("a report the panel did not accept must not count as a refresh, got %v", got)
	}

	if _, err := e.db.ExecContext(ctx, `DROP TRIGGER reject_heartbeat`); err != nil {
		t.Fatalf("drop the rejecting trigger: %v", err)
	}
	heartbeatResponse(t, e, agentKey, map[string]any{"public_ip_refreshed": true})
	if got := serverDetail(t, e, cookie, serverID)["public_ip_refreshed_at"]; got == nil {
		t.Fatal("the same report must count once the heartbeat is accepted")
	}
}

func TestServerPublicIPRefreshErrors(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)
	path := fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverID)

	resp, body := e.do(t, "POST", path, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("missing admin session must be 401 unauthorized, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.doWithHeaders(t, "POST", path, nil, cookie, map[string]string{"Origin": "https://evil.example.com", "Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site refresh request must be 403, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/servers/999999/public-ip/refresh", nil, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("unknown server must be 404 not_found, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/servers/not-an-id/public-ip/refresh", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("malformed id must be 400 invalid_request, got %d %s", resp.StatusCode, body)
	}

	_, hb := heartbeatResponse(t, e, agentKey, nil)
	if got := hb["refresh_public_ip"]; got != nil {
		t.Fatalf("rejected requests must leave nothing queued, got %v", got)
	}
}

func TestServerPublicIPRefreshKeepsManualFieldsAndRevision(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)

	const manualIP, manualIPv6, observedIPv6 = "203.0.113.10", "2001:db8::10", "2001:db8::42"
	resp, body := e.do(t, "PUT", fmt.Sprintf("/api/servers/%d", serverID), map[string]string{"ip": manualIP, "ipv6": manualIPv6}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set manual addresses: %d %s", resp.StatusCode, body)
	}
	revision := e.revision(t, serverID)

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/public-ip/refresh", serverID), nil, cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("refresh request: %d %s", resp.StatusCode, body)
	}
	_, hb := heartbeatResponse(t, e, agentKey, nil)
	if hb["refresh_public_ip"] != true {
		t.Fatalf("the command must reach the agent, got %v", hb)
	}
	status, hb := heartbeatResponse(t, e, agentKey, map[string]any{
		"public_ip": refreshedProbeIPv4, "public_ipv6": observedIPv6, "public_ip_refreshed": true,
	})
	if status != http.StatusOK || hb["ok"] != true {
		t.Fatalf("refreshed heartbeat: %d %v", status, hb)
	}

	detail := serverDetail(t, e, cookie, serverID)
	if got := detail["ip"]; got != manualIP {
		t.Fatalf("manual ip=%v must stay untouched", got)
	}
	if got := detail["ipv6"]; got != manualIPv6 {
		t.Fatalf("manual ipv6=%v must stay untouched", got)
	}
	if got := detail["revision"]; got != float64(revision) {
		t.Fatalf("revision=%v must stay %d", got, revision)
	}
	if got := e.revision(t, serverID); got != revision {
		t.Fatalf("a refresh must not bump the revision, got %d want %d", got, revision)
	}
	if got := detail["observed_ip"]; got != refreshedProbeIPv4 {
		t.Fatalf("observed_ip=%v want %s", got, refreshedProbeIPv4)
	}
	if got := detail["observed_ipv6"]; got != observedIPv6 {
		t.Fatalf("observed_ipv6=%v want %s", got, observedIPv6)
	}
	if got := detail["public_ip_refreshed_at"]; got == nil {
		t.Fatal("the completion must be recorded")
	}
}

func TestAgentHeartbeatUnsolicitedIPRefreshedReport(t *testing.T) {
	e, cookie, serverID, agentKey := newPublicIPRefreshEnv(t)

	status, hb := heartbeatResponse(t, e, agentKey, map[string]any{"public_ip_refreshed": true})
	if status != http.StatusOK || hb["ok"] != true {
		t.Fatalf("an unsolicited report must not fail the heartbeat, got %d %v", status, hb)
	}
	if got := serverDetail(t, e, cookie, serverID)["public_ip_refreshed_at"]; got == nil {
		t.Fatal("an unsolicited report still records the completion time")
	}
}
