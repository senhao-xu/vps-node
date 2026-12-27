package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func decodeJSONMap(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("decode json %q: %v", body, err)
	}
	return m
}

func TestUserListServerSideSearchFiltersAndSorting(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	groupID, err := e.repo.CreateGroup(ctx, repo.GroupParams{Name: "pro", Description: "Pro"})
	if err != nil {
		t.Fatal(err)
	}

	in3Days := time.Now().Add(3 * 24 * time.Hour).UTC().Format(time.RFC3339)
	in20Days := time.Now().Add(20 * 24 * time.Hour).UTC().Format(time.RFC3339)

	resp, body := e.do(t, "POST", "/api/users", map[string]any{
		"username":        "AlicePro",
		"transfer_enable": 1000,
		"expires_at":      in3Days,
		"group_ids":       []int64{groupID},
		"traffic_source":  "custom",
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create u1: %d %s", resp.StatusCode, body)
	}
	u1 := int64(decodeJSONMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/users", map[string]any{
		"username":        "bob_alice",
		"transfer_enable": 1000,
		"expires_at":      in20Days,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create u2: %d %s", resp.StatusCode, body)
	}
	u2 := int64(decodeJSONMap(t, body)["id"].(float64))

	if err := e.repo.AddUserUsedBytes(ctx, u1, 950, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.AddUserUsedBytes(ctx, u2, 200, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE users SET online_count = 1 WHERE id = ?`, u1); err != nil {
		t.Fatal(err)
	}

	fetchIDs := func(path string) []int64 {
		t.Helper()
		resp, body := e.do(t, "GET", path, nil, cookie)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
		}
		var page struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		ids := make([]int64, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		return ids
	}

	if got := fetchIDs("/api/users?query=ALICE"); len(got) != 2 {
		t.Fatalf("fuzzy query 'ALICE' got %v, want 2 users", got)
	}
	if got := fetchIDs(fmt.Sprintf("/api/users?group_id=%d", groupID)); len(got) != 1 || got[0] != u1 {
		t.Fatalf("group_id filter got %v, want [%d]", got, u1)
	}
	if got := fetchIDs("/api/users?online=true"); len(got) != 1 || got[0] != u1 {
		t.Fatalf("online=true filter got %v, want [%d]", got, u1)
	}
	if got := fetchIDs("/api/users?expiring_days=7"); len(got) != 1 || got[0] != u1 {
		t.Fatalf("expiring_days=7 filter got %v, want [%d]", got, u1)
	}
	if got := fetchIDs("/api/users?near_quota=true"); len(got) != 1 || got[0] != u1 {
		t.Fatalf("near_quota=true filter got %v, want [%d]", got, u1)
	}
	if got := fetchIDs("/api/users?sort_by=traffic&sort_dir=asc"); len(got) != 2 || got[0] != u2 || got[1] != u1 {
		t.Fatalf("sort_by=traffic&sort_dir=asc got %v, want [%d %d]", got, u2, u1)
	}

	for _, bad := range []string{
		"/api/users?online=maybe",
		"/api/users?expiring_days=0",
		"/api/users?near_quota=yes",
		"/api/users?sort_by=password",
		"/api/users?sort_dir=sideways",
	} {
		resp, _ := e.do(t, "GET", bad, nil, cookie)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400", bad, resp.StatusCode)
		}
	}
}

func TestHeartbeatReportsCollectionVisitsAndPeerDeviceIPs(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	createServer := func(name string) (int64, string) {
		t.Helper()
		resp, body := e.do(t, "POST", "/api/servers", map[string]any{"name": name}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create server %s: %d %s", name, resp.StatusCode, body)
		}
		m := decodeJSONMap(t, body)
		return int64(m["id"].(float64)), m["agent_key"].(string)
	}
	createNode := func(serverID int64, name string, port int) int64 {
		t.Helper()
		resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
			"server_id": serverID,
			"address":   "1.2.3.4",
			"name":      name,
			"protocol":  "shadowsocks",
			"port":      port,
			"settings":  map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
		}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create node %s: %d %s", name, resp.StatusCode, body)
		}
		return int64(decodeJSONMap(t, body)["id"].(float64))
	}

	s1, key1 := createServer("srv-1")
	s2, key2 := createServer("srv-2")
	n1 := createNode(s1, "n1", 10001)
	n2 := createNode(s2, "n2", 10002)

	resp, body := e.do(t, "POST", "/api/users", map[string]any{
		"username":     "limituser",
		"device_limit": 2,
		"node_ids":     []int64{n1, n2},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	userID := int64(decodeJSONMap(t, body)["id"].(float64))

	hbPayload := map[string]any{
		"version": "1.0.0", "cpu_percent": 5, "memory_percent": 10, "disk_percent": 15, "uptime_seconds": 60,
	}
	resp, body = e.doWithHeader(t, "POST", "/api/agent/heartbeat", hbPayload, "Authorization", "Bearer "+key1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("s1 heartbeat: %d %s", resp.StatusCode, body)
	}
	if m := decodeJSONMap(t, body); m["collection_visits"] != true {
		t.Fatalf("expected default collection_visits=true, got %v", m["collection_visits"])
	}

	a1, err := e.repo.GetAgentByServerID(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.repo.IngestDeviceBatch(ctx, a1.ID, 1, s1, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: n1, IP: "203.0.113.10", Online: 1},
	}, map[int64]int{userID: 1}, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}

	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"collection_visits": false}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update settings: %d %s", resp.StatusCode, body)
	}

	resp, body = e.doWithHeader(t, "POST", "/api/agent/heartbeat", hbPayload, "Authorization", "Bearer "+key2)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("s2 heartbeat: %d %s", resp.StatusCode, body)
	}
	var hb struct {
		CollectionVisits bool               `json:"collection_visits"`
		PeerDeviceIPs    map[int64][]string `json:"peer_device_ips"`
	}
	if err := json.Unmarshal([]byte(body), &hb); err != nil {
		t.Fatal(err)
	}
	if hb.CollectionVisits {
		t.Fatal("expected collection_visits=false after panel setting disabled")
	}
	if got := hb.PeerDeviceIPs[userID]; len(got) != 1 || got[0] != "203.0.113.10" {
		t.Fatalf("expected peer_device_ips[%d]=[203.0.113.10], got %+v", userID, hb.PeerDeviceIPs)
	}
}
