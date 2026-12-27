package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestClearOfflineServerDevicesAndServerDisable(t *testing.T) {
	ctx := context.Background()
	r := newTestRepo(t)
	now := time.Unix(1_750_000_000, 0).UTC()
	r.Now = func() time.Time { return now }

	sOnline, err := r.CreateServer(ctx, "s-online", repo.ServerStatusActive)
	if err != nil {
		t.Fatal(err)
	}
	sOffline, err := r.CreateServer(ctx, "s-offline", repo.ServerStatusActive)
	if err != nil {
		t.Fatal(err)
	}
	aOnline, err := r.CreateAgent(ctx, sOnline, "kh-online", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	aOffline, err := r.CreateAgent(ctx, sOffline, "kh-offline", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	nOnline, err := r.CreateNode(ctx, repo.NewNode{
		ServerID: sOnline, Address: "1.1.1.1", Name: "n-on", Protocol: "vless", Port: 443, ProtocolSettings: "{}", Rate: 1, Tags: "[]",
	})
	if err != nil {
		t.Fatal(err)
	}
	nOffline, err := r.CreateNode(ctx, repo.NewNode{
		ServerID: sOffline, Address: "2.2.2.2", Name: "n-off", Protocol: "vless", Port: 443, ProtocolSettings: "{}", Rate: 1, Tags: "[]",
	})
	if err != nil {
		t.Fatal(err)
	}

	// sOnline heartbeat is fresh; sOffline heartbeat is 2 minutes old (> 60s cutoff).
	if err := r.RecordHeartbeat(ctx, aOnline, sOnline, "1.0", 1, 1, 1, 10, now.Add(-10*time.Second), "", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.RecordHeartbeat(ctx, aOffline, sOffline, "1.0", 1, 1, 1, 10, now.Add(-2*time.Minute), "", nil, ""); err != nil {
		t.Fatal(err)
	}

	uShared, err := r.CreateUser(ctx, repo.NewUser{UUID: "u-shared", Username: "shared", TokenHash: "th-shared", DeviceLimit: 2})
	if err != nil {
		t.Fatal(err)
	}
	uOfflineOnly, err := r.CreateUser(ctx, repo.NewUser{UUID: "u-off", Username: "offonly", TokenHash: "th-off", DeviceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetUserNodes(ctx, uShared, []int64{nOnline, nOffline}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetUserNodes(ctx, uOfflineOnly, []int64{nOffline}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := r.IngestDeviceBatch(ctx, aOnline, 1, sOnline, []repo.NewOnlineDevice{
		{UserID: uShared, NodeID: nOnline, IP: "10.0.0.1", Online: 1},
	}, map[int64]int{uShared: 1}, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.IngestDeviceBatch(ctx, aOffline, 1, sOffline, []repo.NewOnlineDevice{
		{UserID: uShared, NodeID: nOffline, IP: "10.0.0.2", Online: 1},
		{UserID: uOfflineOnly, NodeID: nOffline, IP: "10.0.0.3", Online: 1},
	}, map[int64]int{uShared: 1, uOfflineOnly: 1}, now.Unix()); err != nil {
		t.Fatal(err)
	}

	// ListPeerDeviceIPsForServer from sOffline's perspective sees sOnline's active IP for uShared.
	peers, err := r.ListPeerDeviceIPsForServer(ctx, sOffline, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 1 || len(peers[uShared]) != 1 || peers[uShared][0] != "10.0.0.1" {
		t.Fatalf("unexpected peer device IPs: %+v", peers)
	}
	// From sOnline's perspective, sOffline is stale so no peer IPs are returned.
	peersOn, err := r.ListPeerDeviceIPsForServer(ctx, sOnline, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(peersOn) != 0 {
		t.Fatalf("offline server IPs must be excluded from peers, got %+v", peersOn)
	}

	// ClearOfflineServerDevices clears sOffline's devices and refreshes online_count.
	deleted, err := r.ClearOfflineServerDevices(ctx, now.Add(-time.Minute), now.Add(-3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}
	gotShared, err := r.GetUser(ctx, uShared)
	if err != nil {
		t.Fatal(err)
	}
	if gotShared.OnlineCount != 1 {
		t.Fatalf("uShared online_count = %d, want 1", gotShared.OnlineCount)
	}
	gotOff, err := r.GetUser(ctx, uOfflineOnly)
	if err != nil {
		t.Fatal(err)
	}
	if gotOff.OnlineCount != 0 {
		t.Fatalf("uOfflineOnly online_count = %d, want 0", gotOff.OnlineCount)
	}

	// Disabling sOnline immediately clears its online_devices and online_count.
	if _, err := r.UpdateServerAndBump(ctx, sOnline, "s-online", repo.ServerStatusDisabled, repo.ServerInventory{}); err != nil {
		t.Fatal(err)
	}
	gotShared, err = r.GetUser(ctx, uShared)
	if err != nil {
		t.Fatal(err)
	}
	if gotShared.OnlineCount != 0 {
		t.Fatalf("disabling server must reset online_count to 0, got %d", gotShared.OnlineCount)
	}
	devices, err := r.ListDevicesByUser(ctx, uShared)
	if err != nil || len(devices) != 0 {
		t.Fatalf("disabling server must delete online_devices, got %+v err=%v", devices, err)
	}
}

func TestListUsersFuzzySearchFiltersAndSorting(t *testing.T) {
	ctx := context.Background()
	r := newTestRepo(t)
	now := time.Unix(1_750_000_000, 0).UTC()
	r.Now = func() time.Time { return now }

	g1, err := r.CreateGroup(ctx, repo.GroupParams{Name: "vip", Description: "VIP"})
	if err != nil {
		t.Fatal(err)
	}
	in3Days := now.Add(3 * 24 * time.Hour)
	in20Days := now.Add(20 * 24 * time.Hour)

	u1, err := r.CreateUserWithGrantsAndSubscription(ctx, repo.NewUser{
		UUID: "uuid-1", Username: "Alice_VIP", TokenHash: "th-1", Status: repo.UserStatusActive,
		TransferEnable: 1000, ExpiresAt: &in3Days,
	}, nil, []int64{g1}, "sub-hash-1", []byte("enc1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddUserUsedBytes(ctx, u1, 500, 450); err != nil { // 95%
		t.Fatal(err)
	}
	if _, err := r.DB.ExecContext(ctx, `UPDATE users SET online_count = 2 WHERE id = ?`, u1); err != nil {
		t.Fatal(err)
	}

	u2, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-2", Username: "bob.alice", TokenHash: "th-2", Status: repo.UserStatusActive,
		TransferEnable: 1000, ExpiresAt: &in20Days,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddUserUsedBytes(ctx, u2, 100, 100); err != nil { // 20%
		t.Fatal(err)
	}

	u3, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-3", Username: "charlie", TokenHash: "th-3", Status: repo.UserStatusActive,
		TransferEnable: 0, // unlimited, no expiry
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddUserUsedBytes(ctx, u3, 5000, 0); err != nil {
		t.Fatal(err)
	}

	// Fuzzy case-insensitive username match.
	list, total, err := r.ListUsers(ctx, repo.UserFilter{Query: "ALICE", Page: 1, PageSize: 20})
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("fuzzy query 'ALICE': total=%d len=%d err=%v", total, len(list), err)
	}

	// LIKE wildcard escaping: '_' must match literal underscore, not any char.
	list, total, err = r.ListUsers(ctx, repo.UserFilter{Query: "alice_", Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("escaped underscore query: total=%d list=%+v err=%v", total, list, err)
	}

	// Subscription token hash match.
	list, total, err = r.ListUsers(ctx, repo.UserFilter{Query: "raw-sub", TokenHash: "sub-hash-1", Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("subscription token hash query: total=%d list=%+v err=%v", total, list, err)
	}

	// Group filter.
	list, total, err = r.ListUsers(ctx, repo.UserFilter{GroupID: g1, Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("group filter: total=%d list=%+v err=%v", total, list, err)
	}

	// Online filter.
	onlineTrue := true
	list, total, err = r.ListUsers(ctx, repo.UserFilter{Online: &onlineTrue, Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("online filter: total=%d list=%+v err=%v", total, list, err)
	}

	// Expiring within 7 days.
	list, total, err = r.ListUsers(ctx, repo.UserFilter{ExpiringDays: 7, Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("expiring_days=7 filter: total=%d list=%+v err=%v", total, list, err)
	}

	// Near quota (>=90%).
	list, total, err = r.ListUsers(ctx, repo.UserFilter{NearQuota: true, Page: 1, PageSize: 20})
	if err != nil || total != 1 || list[0].ID != u1 {
		t.Fatalf("near_quota filter: total=%d list=%+v err=%v", total, list, err)
	}

	// Sort by traffic DESC: u3 (5000) -> u1 (950) -> u2 (200).
	list, _, err = r.ListUsers(ctx, repo.UserFilter{SortBy: "traffic", SortDir: "desc", Page: 1, PageSize: 20})
	if err != nil || len(list) != 3 || list[0].ID != u3 || list[1].ID != u1 || list[2].ID != u2 {
		t.Fatalf("sort traffic desc: got ids [%d,%d,%d] err=%v", list[0].ID, list[1].ID, list[2].ID, err)
	}

	// Sort by expires_at ASC puts concrete dates first (u1 -> u2) and NULL last (u3).
	list, _, err = r.ListUsers(ctx, repo.UserFilter{SortBy: "expires_at", SortDir: "asc", Page: 1, PageSize: 20})
	if err != nil || len(list) != 3 || list[0].ID != u1 || list[1].ID != u2 || list[2].ID != u3 {
		t.Fatalf("sort expires_at asc: got ids [%d,%d,%d] err=%v", list[0].ID, list[1].ID, list[2].ID, err)
	}
}
