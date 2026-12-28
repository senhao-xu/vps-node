package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestIngestDeviceBatchFiltersInactiveNodeAndInvalidAuthorization(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s-filter")
	otherServer := mustCreateServer(t, r, "s-other")
	activeNode := mustCreateNode(t, r, serverID, "active", 443)
	disabledNode := mustCreateNode(t, r, serverID, "disabled", 8443)
	otherNode := mustCreateNode(t, r, otherServer, "other", 443)
	if err := r.SetNodeStatus(ctx, disabledNode, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}

	directUser := mustCreateUserWithNodes(t, r, "device-direct", []int64{activeNode, disabledNode, otherNode})
	group := mustCreateGroup(t, r, "device-group", []int64{activeNode}, nil)
	groupUser := mustCreateUserWithNodes(t, r, "device-group-user", nil)
	mustSetUserGroups(t, r, groupUser, []int64{group})
	revokedUser := mustCreateUserWithNodes(t, r, "device-revoked", []int64{activeNode})
	if err := r.RevokeUserNode(ctx, revokedUser, activeNode); err != nil {
		t.Fatal(err)
	}
	unauthorizedUser := mustCreateUser(t, r, "device-unauthorized")
	agentID, err := r.CreateAgent(ctx, serverID, "device-agent", "")
	if err != nil {
		t.Fatal(err)
	}

	// Pre-existing stale row on the disabled node must be pruned by the newer
	// snapshot and must not be resurrected by the late report.
	if _, err := r.DB.ExecContext(ctx,
		`INSERT INTO online_devices (user_id, node_id, server_id, ip, online, last_seen_at, created_at)
		 VALUES (?, ?, ?, 'stale-disabled', 1, 100, 100)`,
		directUser, disabledNode, serverID); err != nil {
		t.Fatal(err)
	}

	seenAt := time.Unix(2000, 0).UTC()
	count, dup, err := r.IngestDeviceBatch(ctx, agentID, 1, serverID, []repo.NewOnlineDevice{
		{UserID: directUser, NodeID: disabledNode, IP: "late-disabled", Online: 1},
		{UserID: directUser, NodeID: activeNode, IP: "direct-active", Online: 1},
		{UserID: directUser, NodeID: otherNode, IP: "foreign-server", Online: 1},
		{UserID: groupUser, NodeID: activeNode, IP: "group-active", Online: 1},
		{UserID: revokedUser, NodeID: activeNode, IP: "revoked", Online: 1},
		{UserID: unauthorizedUser, NodeID: activeNode, IP: "unauthorized", Online: 1},
	}, map[int64]int{directUser: 1, groupUser: 1, revokedUser: 1, unauthorizedUser: 1}, seenAt.Unix())
	if err != nil || dup {
		t.Fatalf("ingest: count=%d dup=%v err=%v", count, dup, err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want 2 valid devices", count)
	}

	checkDevices := func(t *testing.T, userID int64, want []string) {
		t.Helper()
		devices, err := r.ListDevicesByUser(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]bool, len(devices))
		for _, d := range devices {
			got[d.IP] = true
		}
		if len(got) != len(want) {
			t.Fatalf("user %d devices = %v, want %v", userID, got, want)
		}
		for _, ip := range want {
			if !got[ip] {
				t.Fatalf("user %d missing device %q, got %v", userID, ip, got)
			}
		}
	}
	checkDevices(t, directUser, []string{"direct-active"})
	checkDevices(t, groupUser, []string{"group-active"})
	checkDevices(t, revokedUser, nil)
	checkDevices(t, unauthorizedUser, nil)

	for id, want := range map[int64]int64{directUser: 1, groupUser: 1, revokedUser: 0, unauthorizedUser: 0} {
		u, err := r.GetUser(ctx, id)
		if err != nil || u.OnlineCount != want {
			t.Fatalf("user %d online_count = %d, want %d (err=%v)", id, u.OnlineCount, want, err)
		}
	}
}
