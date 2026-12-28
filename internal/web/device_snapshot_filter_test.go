package web_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestAgentDeviceSnapshotSkipsDisabledNodeButKeepsValidDevices(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	serverID := e.seedServer(t, "device-filter")
	activeNode := e.seedNode(t, serverID, "active", 443)
	disabledNode := e.seedNode(t, serverID, "disabled", 8443)
	if err := e.repo.SetNodeStatus(ctx, disabledNode, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}
	userID := e.seedUser(t, "device-filter-user")
	for _, nodeID := range []int64{activeNode, disabledNode} {
		if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
			t.Fatal(err)
		}
	}
	token := e.agentKey(t, cookie, serverID)

	now := time.Now().UTC().Truncate(time.Second)
	resp, body := e.doAgent(t, "POST", "/api/agent/devices", map[string]any{
		"batch_seq": 1, "recorded_at": now,
		"devices": []map[string]any{
			{"user_id": userID, "node_id": disabledNode, "ips": []string{"198.51.100.1"}, "online": 1},
			{"user_id": userID, "node_id": activeNode, "ips": []string{"198.51.100.2"}, "online": 1},
		},
	}, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("device snapshot: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["devices"].(float64); got != 1 {
		t.Fatalf("devices = %v, want 1 valid device: %s", got, body)
	}
	devices, err := e.repo.ListDevicesByUser(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].NodeID != activeNode || devices[0].IP != "198.51.100.2" {
		t.Fatalf("devices = %+v, want only active node device", devices)
	}
	u, err := e.repo.GetUser(ctx, userID)
	if err != nil || u.OnlineCount != 1 {
		t.Fatalf("online_count = %d err=%v, want 1", u.OnlineCount, err)
	}
}
