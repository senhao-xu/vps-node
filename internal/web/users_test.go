package web_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestUserCreateListDetailAndSecretExposure(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	expires := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	resp, body := e.do(t, "POST", "/api/users", map[string]any{
		"username":        "alice",
		"transfer_enable": 1000,
		"expires_at":      expires,
		"node_ids":        []int64{},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	token, _ := created["token"].(string)
	if token == "" {
		t.Fatalf("expected token returned once on create, got %s", body)
	}
	id := int64(created["id"].(float64))
	if created["uuid"] == "" || created["status"] != "active" || created["transfer_enable"].(float64) != 1000 {
		t.Fatalf("unexpected create payload: %s", body)
	}

	resp, body = e.do(t, "GET", "/api/users", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list users: %d %s", resp.StatusCode, body)
	}
	list := jsonMap(t, body)
	if list["total"].(float64) != 1 {
		t.Fatalf("expected total 1, got %s", body)
	}
	assertNoSecrets(t, body, token)

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get user: %d %s", resp.StatusCode, body)
	}
	detail := jsonMap(t, body)
	if detail["remaining_bytes"].(float64) != 1000 {
		t.Fatalf("expected remaining 1000, got %s", body)
	}
	if detail["used_percent"].(float64) != 0 {
		t.Fatalf("expected used_percent 0, got %s", body)
	}
	assertNoSecrets(t, body, token)

	if _, ok := detail["token"]; ok {
		t.Fatalf("detail must not contain token: %s", body)
	}
}

func TestUserTokenQueryAndReset(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "POST", "/api/users", map[string]any{"username": "tokuser", "transfer_enable": 10}, cookie)
	created := jsonMap(t, body)
	id := int64(created["id"].(float64))
	oldToken, _ := created["token"].(string)

	resp, body = e.do(t, "GET", "/api/users?query="+oldToken, nil, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("token search failed: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/users/%d/reset-token", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset-token: %d %s", resp.StatusCode, body)
	}
	newToken := jsonMap(t, body)["token"].(string)
	if newToken == "" || newToken == oldToken {
		t.Fatalf("expected fresh token, got %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?query="+oldToken, nil, cookie)
	if jsonMap(t, body)["total"].(float64) != 0 {
		t.Fatalf("old token must stop matching after reset: %s", body)
	}
	_, body = e.do(t, "GET", "/api/users?query="+newToken, nil, cookie)
	if jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("new token must match: %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?query="+created["uuid"].(string), nil, cookie)
	if jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("uuid search must match: %s", body)
	}
}

func TestUserUpdatePartialSemantics(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	started := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	expires := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	_, body := e.do(t, "POST", "/api/users", map[string]any{
		"username": "partial", "transfer_enable": 1000, "started_at": started, "expires_at": expires,
	}, cookie)
	created := jsonMap(t, body)
	id := int64(created["id"].(float64))

	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"status": "disabled"}, cookie)
	if got := jsonMap(t, body)["status"]; got != "disabled" {
		t.Fatalf("expected disabled, got %s", body)
	}
	if got := jsonMap(t, body)["transfer_enable"].(float64); got != 1000 {
		t.Fatalf("partial update must keep quota, got %s", body)
	}

	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"expires_at": nil}, cookie)
	if got := jsonMap(t, body)["expires_at"]; got != nil {
		t.Fatalf("expected expires_at cleared, got %s", body)
	}

	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"expires_at": expires}, cookie)
	if jsonMap(t, body)["status"] != "disabled" {
		t.Fatalf("future expiry must not change status: %s", body)
	}

	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"expires_at": past}, cookie)
	if got := jsonMap(t, body)["status"]; got != repo.UserStatusExpired {
		t.Fatalf("past expiry must mark user expired, got %s", body)
	}

	resp, body := e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"status": "bogus"}, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad status, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"transfer_enable": -5}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("expected 422 for negative quota, got %d %s", resp.StatusCode, body)
	}

	_, body = e.do(t, "PUT", "/api/users/99999", map[string]any{"status": "active"}, cookie)
	if errorCode(t, body) != "not_found" {
		t.Fatalf("expected not_found for missing user, got %s", body)
	}
}

func TestUserResetTrafficAndExpireNow(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	_, body := e.do(t, "POST", "/api/users", map[string]any{"username": "trafficuser", "transfer_enable": 100}, cookie)
	id := int64(jsonMap(t, body)["id"].(float64))

	if err := e.repo.AddUserUsedBytes(context.Background(), id, 30, 40); err != nil {
		t.Fatalf("add used: %v", err)
	}

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/users/%d/reset-traffic", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset-traffic: %d %s", resp.StatusCode, body)
	}
	reset := jsonMap(t, body)
	if reset["used_bytes"].(float64) != 0 {
		t.Fatalf("expected used_bytes 0, got %s", body)
	}
	if reset["remaining_bytes"].(float64) != 100 {
		t.Fatalf("expected remaining 100, got %s", body)
	}

	before := time.Now().UTC()
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/users/%d/expire-now", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expire-now: %d %s", resp.StatusCode, body)
	}
	expired := jsonMap(t, body)
	if expired["status"] != repo.UserStatusExpired {
		t.Fatalf("expected expired status, got %s", body)
	}
	expiryTime, err := time.Parse(time.RFC3339, expired["expires_at"].(string))
	if err != nil {
		t.Fatalf("bad expires_at: %s", body)
	}
	if expiryTime.Before(before.Add(-5*time.Second)) || expiryTime.After(time.Now().UTC().Add(5*time.Second)) {
		t.Fatalf("expected expires_at ~ now, got %v", expiryTime)
	}
}

func TestUserTrafficResetModeLifecycle(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "POST", "/api/users", map[string]any{
		"username": "resetuser", "transfer_enable": 100, "traffic_reset_mode": "weekly",
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("invalid mode must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/users", map[string]any{
		"username": "resetuser", "transfer_enable": 100, "traffic_reset_mode": "monthly_calendar",
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	if created["traffic_reset_mode"] != "monthly_calendar" {
		t.Fatalf("mode must round-trip: %s", body)
	}
	if created["reset_count"].(float64) != 0 || created["next_reset_at"] == nil {
		t.Fatalf("create must schedule the next reset: %s", body)
	}
	id := int64(created["id"].(float64))

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"traffic_reset_mode": "yearly"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update mode: %d %s", resp.StatusCode, body)
	}
	updated := jsonMap(t, body)
	if updated["traffic_reset_mode"] != "yearly" {
		t.Fatalf("mode update must persist: %s", body)
	}
	next, err := time.Parse(time.RFC3339, updated["next_reset_at"].(string))
	if err != nil {
		t.Fatalf("bad next_reset_at: %s", body)
	}
	if next.Month() != time.January || next.Day() != 1 {
		t.Fatalf("yearly mode must schedule Jan 1, got %v", next)
	}

	for _, invalid := range []string{"", "weekly"} {
		resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"traffic_reset_mode": invalid}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("invalid update mode %q must be 422 validation, got %d %s", invalid, resp.StatusCode, body)
		}
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"traffic_reset_mode": 7}, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-string mode must be rejected as malformed, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"traffic_reset_mode": nil}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear mode: %d %s", resp.StatusCode, body)
	}
	cleared := jsonMap(t, body)
	if cleared["traffic_reset_mode"] != repo.TrafficResetNone || cleared["next_reset_at"] != nil {
		t.Fatalf("null mode must fall back to none and clear the schedule: %s", body)
	}

	// Back to a scheduled mode for the manual-reset assertions.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", id), map[string]any{"traffic_reset_mode": "monthly_calendar"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore mode: %d %s", resp.StatusCode, body)
	}
	scheduled := jsonMap(t, body)["next_reset_at"]

	if err := e.repo.AddUserUsedBytes(context.Background(), id, 30, 40); err != nil {
		t.Fatalf("add used: %v", err)
	}
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/users/%d/reset-traffic", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset-traffic: %d %s", resp.StatusCode, body)
	}
	reset := jsonMap(t, body)
	if reset["used_bytes"].(float64) != 0 || reset["reset_count"].(float64) != 1 {
		t.Fatalf("manual reset must clear counters and count: %s", body)
	}
	if reset["last_reset_at"] == nil || reset["next_reset_at"] != scheduled {
		t.Fatalf("manual reset must record last_reset_at and keep the schedule: %s", body)
	}
}

func TestUserDelete(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	_, body := e.do(t, "POST", "/api/users", map[string]any{"username": "deluser", "node_ids": []int64{nodeID}}, cookie)
	id := int64(jsonMap(t, body)["id"].(float64))

	resp, body := e.do(t, "DELETE", fmt.Sprintf("/api/users/%d", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d", id), nil, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("expected 404 after delete, got %d %s", resp.StatusCode, body)
	}
	ids, err := e.repo.ListNodeIDsByUser(context.Background(), id)
	if err != nil || len(ids) != 0 {
		t.Fatalf("user_nodes must be cascade deleted: %v %v", ids, err)
	}
}

func TestUserNodesAuthorizationIdempotent(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	serverID := e.seedServer(t, "s1")
	node1 := e.seedNode(t, serverID, "n1", 443)
	node2 := e.seedNode(t, serverID, "n2", 8443)
	disabledNode := e.seedNode(t, serverID, "n3", 9443)
	if err := e.repo.SetNodeStatus(context.Background(), disabledNode, repo.NodeStatusDisabled); err != nil {
		t.Fatalf("disable node: %v", err)
	}

	_, body := e.do(t, "POST", "/api/users", map[string]any{"username": "nodeauth"}, cookie)
	id := int64(jsonMap(t, body)["id"].(float64))

	resp, body := e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", id),
		map[string]any{"node_ids": []int64{node1, node1, node2, node1}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put nodes: %d %s", resp.StatusCode, body)
	}
	payload := jsonMap(t, body)
	nodeIDs := payload["node_ids"].([]any)
	if len(nodeIDs) != 2 {
		t.Fatalf("duplicate authorization must not create duplicates, got %s", body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/nodes", id), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get nodes: %d %s", resp.StatusCode, body)
	}
	payload = jsonMap(t, body)
	if len(payload["node_ids"].([]any)) != 2 || len(payload["nodes"].([]any)) != 2 {
		t.Fatalf("unexpected authorization payload: %s", body)
	}
	assertNoSecrets(t, body)

	count, err := e.repo.CountNodesByUser(context.Background(), id)
	if err != nil || count != 2 {
		t.Fatalf("expected 2 stored relations, got %d %v", count, err)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", id),
		map[string]any{"node_ids": []int64{node1, 99999}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unknown node must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", id),
		map[string]any{"node_ids": []int64{disabledNode}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("disabled node must be rejected, got %d %s", resp.StatusCode, body)
	}

	count, _ = e.repo.CountNodesByUser(context.Background(), id)
	if count != 2 {
		t.Fatalf("failed requests must not change authorization, got %d", count)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", id),
		map[string]any{"node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear nodes: %d %s", resp.StatusCode, body)
	}
	if got := len(jsonMap(t, body)["node_ids"].([]any)); got != 0 {
		t.Fatalf("expected empty set, got %s", body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", id), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing node_ids must be 400, got %d %s", resp.StatusCode, body)
	}
}

func TestUserDevicesTrafficEndpoints(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	userID := e.seedUser(t, "u1")
	if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize user: %v", err)
	}
	agentID, err := e.repo.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := e.repo.IngestDeviceBatch(ctx, agentID, 1, serverID, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: nodeID, IP: "1.1.1.1", Online: 3},
		{UserID: userID, NodeID: nodeID, IP: "2.2.2.2", Online: 3},
	}, map[int64]int{userID: 3}, now.Unix()); err != nil {
		t.Fatalf("ingest devices: %v", err)
	}

	resp, body := e.do(t, "GET", fmt.Sprintf("/api/users/%d/devices", userID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("devices: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 devices, got %s", body)
	}
	device := items[0].(map[string]any)
	if device["node_id"].(float64) != float64(nodeID) || device["server_id"].(float64) != float64(serverID) {
		t.Fatalf("unexpected device payload: %s", body)
	}
	if device["online"].(float64) != 3 {
		t.Fatalf("expected online connection count in device payload, got %s", body)
	}
	assertNoSecrets(t, body)

	_, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d", userID), nil, cookie)
	detail := jsonMap(t, body)
	if detail["online_count"].(float64) != 2 {
		t.Fatalf("online_count must count distinct IPs, got %s", body)
	}

	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: userID, NodeID: nodeID, ServerID: serverID, U: 10, D: 20, CreatedAt: now.Add(-30 * time.Hour)},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, U: 30, D: 40, CreatedAt: now.Add(-time.Hour)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/traffic", userID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("traffic: %d %s", resp.StatusCode, body)
	}
	traffic := jsonMap(t, body)
	if traffic["total_upload_bytes"].(float64) != 40 || traffic["total_download_bytes"].(float64) != 60 {
		t.Fatalf("unexpected traffic totals: %s", body)
	}
	if len(traffic["series"].([]any)) != 2 {
		t.Fatalf("expected 2 daily buckets, got %s", body)
	}

	_, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/traffic?bucket=hour&from=%s", userID, now.Add(-90*time.Minute).Format(time.RFC3339)), nil, cookie)
	traffic = jsonMap(t, body)
	if traffic["total_upload_bytes"].(float64) != 30 || len(traffic["series"].([]any)) != 1 {
		t.Fatalf("unexpected hourly series: %s", body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/traffic?bucket=week", userID), nil, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid bucket must be 400, got %d %s", resp.StatusCode, body)
	}
}

func TestUserEndpointsNotFound(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	for _, path := range []string{
		"/api/users/99999",
		"/api/users/99999/nodes",
		"/api/users/99999/devices",
		"/api/users/99999/traffic",
	} {
		resp, body := e.do(t, "GET", path, nil, cookie)
		if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
			t.Fatalf("%s: expected 404, got %d %s", path, resp.StatusCode, body)
		}
	}

	resp, body := e.do(t, "GET", "/api/users/not-a-number", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("invalid id must be 400, got %d %s", resp.StatusCode, body)
	}
}

func TestUserListFiltersAndPagination(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	e.seedUser(t, "u-1")
	u2 := e.seedUser(t, "u-2")
	if err := e.repo.SetUserStatus(ctx, u2, repo.UserStatusDisabled); err != nil {
		t.Fatalf("disable: %v", err)
	}
	past := time.Now().Add(-time.Hour)
	if err := e.repo.SetUserExpiry(ctx, u2, nil, &past); err != nil {
		t.Fatalf("expire: %v", err)
	}
	e.seedUser(t, "u-3")

	_, body := e.do(t, "GET", "/api/users?status=active", nil, cookie)
	list := jsonMap(t, body)
	if list["total"].(float64) != 2 {
		t.Fatalf("expected 2 active users, got %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?expiry=expired", nil, cookie)
	if jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("expected 1 expired user, got %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?status=bogus", nil, cookie)
	if errorCode(t, body) != "invalid_request" {
		t.Fatalf("bad status filter must be invalid_request, got %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?page=1&page_size=2", nil, cookie)
	list = jsonMap(t, body)
	if list["total"].(float64) != 3 || len(list["items"].([]any)) != 2 || list["page_size"].(float64) != 2 {
		t.Fatalf("unexpected pagination: %s", body)
	}

	_, body = e.do(t, "GET", "/api/users?page=0", nil, cookie)
	if errorCode(t, body) != "invalid_request" {
		t.Fatalf("page 0 must be invalid_request, got %s", body)
	}
}

func TestUsernameCreateValidationAndConflict(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "POST", "/api/users", map[string]any{"transfer_enable": 10}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("missing username must be 422 validation, got %d %s", resp.StatusCode, body)
	}

	for _, bad := range []string{"", "   ", "bad name!", "用户名", strings.Repeat("a", 65)} {
		resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": bad}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("username %q must be 422 validation, got %d %s", bad, resp.StatusCode, body)
		}
	}

	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "  alice  "}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid username must be 201, got %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	if created["username"] != "alice" {
		t.Fatalf("trimmed username expected, got %s", body)
	}

	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "alice"}, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("duplicate username must be 409 conflict, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", "/api/users?query=alice", nil, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("username search must hit exactly one user, got %d %s", resp.StatusCode, body)
	}
}

func TestUsernameUpdateSemantics(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	_, body := e.do(t, "POST", "/api/users", map[string]any{"username": "first"}, cookie)
	first := int64(jsonMap(t, body)["id"].(float64))
	_, body = e.do(t, "POST", "/api/users", map[string]any{"username": "second"}, cookie)
	second := int64(jsonMap(t, body)["id"].(float64))

	resp, body := e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"username": "second"}, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("update to taken username must be 409, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"username": "first"}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["username"] != "first" {
		t.Fatalf("update to own username must be 200, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"username": "bad name"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("invalid username format must be 422, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"username": nil}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("null username must be 422, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["username"] != "first" {
		t.Fatalf("update without username must keep it, got %d %s", resp.StatusCode, body)
	}

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", first), map[string]any{"node_ids": []int64{nodeID}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize: %d %s", resp.StatusCode, body)
	}
	revBefore := e.revision(t, serverID)

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"username": "renamed"}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["username"] != "renamed" {
		t.Fatalf("username rename must succeed, got %d %s", resp.StatusCode, body)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("username change must not bump revision, got %d want %d", rev, revBefore)
	}

	_, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"status": "disabled"}, cookie)
	if jsonMap(t, body)["status"] != "disabled" {
		t.Fatalf("status update failed: %s", body)
	}
	if rev := e.revision(t, serverID); rev != revBefore+1 {
		t.Fatalf("status change must bump revision, got %d want %d", rev, revBefore+1)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d", first), map[string]any{"device_limit": 4}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["device_limit"].(float64) != 4 {
		t.Fatalf("device_limit update failed: %d %s", resp.StatusCode, body)
	}
	if rev := e.revision(t, serverID); rev != revBefore+2 {
		t.Fatalf("device_limit change must bump revision, got %d want %d", rev, revBefore+2)
	}

	_, body = e.do(t, "GET", "/api/users?query=renamed", nil, cookie)
	if jsonMap(t, body)["total"].(float64) != 1 {
		t.Fatalf("renamed username must be searchable: %s", body)
	}
	if _, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d", second), nil, cookie); jsonMap(t, body)["username"] != "second" {
		t.Fatalf("other user must keep its username: %s", body)
	}
}
