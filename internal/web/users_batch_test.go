package web_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"vps-node/internal/repo"
)

func TestUsersBatchEndpointsRequireAdmin(t *testing.T) {
	e := newTestEnv(t)

	body := map[string]any{"ids": []int64{1}, "status": "disabled"}
	resp, raw := e.do(t, "POST", "/api/users/batch-status", body, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, raw) != "unauthorized" {
		t.Fatalf("batch-status without session: %d %s", resp.StatusCode, raw)
	}
	resp, raw = e.do(t, "POST", "/api/users/batch-delete", map[string]any{"ids": []int64{1}}, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, raw) != "unauthorized" {
		t.Fatalf("batch-delete without session: %d %s", resp.StatusCode, raw)
	}

	cookie := e.login(t)
	resp, raw = e.doWithHeader(t, "POST", "/api/users/batch-status", body, "Origin", "https://evil.example")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site batch-status must be rejected, got %d %s", resp.StatusCode, raw)
	}
	_ = cookie
}

func TestUsersBatchStatusValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, raw := e.do(t, "POST", "/api/users/batch-status", map[string]any{"ids": []int64{}, "status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, raw) != "validation" {
		t.Fatalf("empty ids: %d %s", resp.StatusCode, raw)
	}
	resp, raw = e.do(t, "POST", "/api/users/batch-status", map[string]any{"status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, raw) != "validation" {
		t.Fatalf("absent ids: %d %s", resp.StatusCode, raw)
	}

	oversized := make([]int64, 501)
	for i := range oversized {
		oversized[i] = int64(i + 1)
	}
	resp, raw = e.do(t, "POST", "/api/users/batch-status", map[string]any{"ids": oversized, "status": "disabled"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, raw) != "validation" {
		t.Fatalf("oversized ids: %d %s", resp.StatusCode, raw)
	}

	for _, status := range []string{"expired", "bogus", ""} {
		resp, raw = e.do(t, "POST", "/api/users/batch-status", map[string]any{"ids": []int64{1}, "status": status}, cookie)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, raw) != "invalid_request" {
			t.Fatalf("status %q: %d %s", status, resp.StatusCode, raw)
		}
	}

	resp, raw = e.do(t, "POST", "/api/users/batch-delete", map[string]any{"ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, raw) != "validation" {
		t.Fatalf("batch-delete empty ids: %d %s", resp.StatusCode, raw)
	}
	resp, raw = e.do(t, "POST", "/api/users/batch-delete", map[string]any{"ids": oversized}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, raw) != "validation" {
		t.Fatalf("batch-delete oversized ids: %d %s", resp.StatusCode, raw)
	}
}

func TestUsersBatchStatusSuccess(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	u1 := e.seedUser(t, "batch-a")
	u2 := e.seedUser(t, "batch-b")
	if _, err := e.repo.SetUserNodesAndBump(context.Background(), u1, []int64{nodeID}); err != nil {
		t.Fatalf("grant u1: %v", err)
	}
	if _, err := e.repo.SetUserNodesAndBump(context.Background(), u2, []int64{nodeID}); err != nil {
		t.Fatalf("grant u2: %v", err)
	}
	revBefore := e.revision(t, serverID)

	resp, raw := e.do(t, "POST", "/api/users/batch-status", map[string]any{
		"ids": []int64{u1, u2, 424242, u1}, "status": "disabled",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch status: %d %s", resp.StatusCode, raw)
	}
	assertNoSecrets(t, raw)
	m := jsonMap(t, raw)
	if m["updated"].(float64) != 2 {
		t.Fatalf("updated = %v, want 2 (duplicate id must not double count): %s", m["updated"], raw)
	}
	missing, ok := m["missing_ids"].([]any)
	if !ok || len(missing) != 1 || missing[0].(float64) != 424242 {
		t.Fatalf("missing_ids = %v, want [424242]: %s", m["missing_ids"], raw)
	}
	if rev := e.revision(t, serverID); rev != revBefore+1 {
		t.Fatalf("server revision must bump exactly once, got %d -> %d", revBefore, rev)
	}
	for _, id := range []int64{u1, u2} {
		u, err := e.repo.GetUser(context.Background(), id)
		if err != nil {
			t.Fatalf("get user %d: %v", id, err)
		}
		if u.Status != repo.UserStatusDisabled {
			t.Fatalf("user %d status = %q, want disabled", id, u.Status)
		}
	}

	resp, raw = e.do(t, "POST", "/api/users/batch-status", map[string]any{
		"ids": []int64{u1, u2}, "status": "active",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch re-enable: %d %s", resp.StatusCode, raw)
	}
	m = jsonMap(t, raw)
	if m["updated"].(float64) != 2 || len(m["missing_ids"].([]any)) != 0 {
		t.Fatalf("re-enable result: %s", raw)
	}
}

func TestUsersBatchDeleteSuccess(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	ids := []int64{}
	for _, name := range []string{"del-a", "del-b"} {
		_, raw := e.do(t, "POST", "/api/users", map[string]any{"username": name, "node_ids": []int64{nodeID}}, cookie)
		if id := int64(jsonMap(t, raw)["id"].(float64)); id == 0 {
			t.Fatalf("create %s: %s", name, raw)
		} else {
			ids = append(ids, id)
		}
	}
	revBefore := e.revision(t, serverID)

	resp, raw := e.do(t, "POST", "/api/users/batch-delete", map[string]any{
		"ids": append(ids, 424242),
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch delete: %d %s", resp.StatusCode, raw)
	}
	assertNoSecrets(t, raw)
	m := jsonMap(t, raw)
	if m["deleted"].(float64) != 2 {
		t.Fatalf("deleted = %v, want 2: %s", m["deleted"], raw)
	}
	missing, ok := m["missing_ids"].([]any)
	if !ok || len(missing) != 1 || missing[0].(float64) != 424242 {
		t.Fatalf("missing_ids = %v, want [424242]: %s", m["missing_ids"], raw)
	}
	if rev := e.revision(t, serverID); rev != revBefore+1 {
		t.Fatalf("server revision must bump exactly once for both deletions, got %d -> %d", revBefore, rev)
	}
	for _, id := range ids {
		resp, raw := e.do(t, "GET", fmt.Sprintf("/api/users/%d", id), nil, cookie)
		if resp.StatusCode != http.StatusNotFound || errorCode(t, raw) != "not_found" {
			t.Fatalf("user %d must be gone, got %d %s", id, resp.StatusCode, raw)
		}
		ids, err := e.repo.ListNodeIDsByUser(context.Background(), id)
		if err != nil || len(ids) != 0 {
			t.Fatalf("user_nodes must be cascade deleted: %v %v", ids, err)
		}
	}
}

func TestUsersBatchStatusFlowsIntoSubscriptionEligibility(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	_, raw := e.do(t, "POST", "/api/users", map[string]any{"username": "subuser"}, cookie)
	subURL := jsonMap(t, raw)["subscription_url"].(string)

	resp, _ := e.do(t, "GET", extractPath(subURL), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscription before disable: %d", resp.StatusCode)
	}

	id := int64(jsonMap(t, raw)["id"].(float64))
	resp, raw = e.do(t, "POST", "/api/users/batch-status", map[string]any{
		"ids": []int64{id}, "status": "disabled",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch disable: %d %s", resp.StatusCode, raw)
	}

	resp, raw = e.do(t, "GET", extractPath(subURL), nil, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, raw) != "forbidden" {
		t.Fatalf("disabled user subscription must be 403 forbidden, got %d %s", resp.StatusCode, raw)
	}
}
