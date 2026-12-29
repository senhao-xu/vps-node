package repo_test

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"vps-node/internal/repo"
)

// grantFixture is two servers, three managed nodes and a permission group so
// every revocation path (user dimension, node dimension, group dimension,
// membership) can be exercised against real online_devices rows.
type grantFixture struct {
	r                                  *repo.Repo
	s1, s2, n1, n2, n3, group          int64
	agent1, agent2                     int64
	direct, groupOnly, mixed, stranger int64
}

func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	r := newTestRepo(t)
	f := &grantFixture{r: r}
	f.s1 = mustCreateServer(t, r, "s1")
	f.s2 = mustCreateServer(t, r, "s2")
	f.n1 = mustCreateNode(t, r, f.s1, "n1", 443)
	f.n2 = mustCreateNode(t, r, f.s1, "n2", 8443)
	f.n3 = mustCreateNode(t, r, f.s2, "n3", 443)
	f.group = mustCreateGroup(t, r, "g", []int64{f.n1}, nil)

	// direct reaches n1 and n2 on s1 directly and n3 on s2 directly.
	f.direct = mustCreateUserWithNodes(t, r, "direct", []int64{f.n1, f.n2, f.n3})
	// groupOnly reaches n1 only through the group, and n3 directly.
	f.groupOnly = mustCreateUser(t, r, "group-only")
	mustSetUserGroups(t, r, f.groupOnly, []int64{f.group})
	if err := r.AuthorizeUserNode(context.Background(), f.groupOnly, f.n3); err != nil {
		t.Fatal(err)
	}
	// mixed reaches n1 both directly and through the group.
	f.mixed = mustCreateUserWithNodes(t, r, "mixed", []int64{f.n1})
	mustSetUserGroups(t, r, f.mixed, []int64{f.group})
	// stranger holds no grant at all.
	f.stranger = mustCreateUser(t, r, "stranger")

	// peer_device_ips only consider users with a device limit and devices on
	// servers that recently reported in.
	for _, userID := range []int64{f.direct, f.groupOnly, f.mixed} {
		if _, err := r.UpdateUserAndBump(context.Background(), userID, repo.UserPatch{SetDeviceLimit: true, DeviceLimit: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.DB.ExecContext(context.Background(), `UPDATE servers SET last_seen_at = ? WHERE id IN (?, ?)`, time.Now().Unix(), f.s1, f.s2); err != nil {
		t.Fatal(err)
	}

	var err error
	if f.agent1, err = r.CreateAgent(context.Background(), f.s1, "agent-1", ""); err != nil {
		t.Fatal(err)
	}
	if f.agent2, err = r.CreateAgent(context.Background(), f.s2, "agent-2", ""); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *grantFixture) ingest(t *testing.T, agent, seq, server int64, seenAt time.Time, devices ...repo.NewOnlineDevice) int64 {
	t.Helper()
	online := map[int64]int{}
	for _, d := range devices {
		online[d.UserID]++
	}
	count, dup, err := f.r.IngestDeviceBatch(context.Background(), agent, seq, server, devices, online, seenAt.Unix())
	if err != nil || dup {
		t.Fatalf("ingest seq=%d: count=%d dup=%v err=%v", seq, count, dup, err)
	}
	return count
}

// devices lists a user's device rows as sorted "node:ip" keys.
func (f *grantFixture) devices(t *testing.T, userID int64) []string {
	t.Helper()
	rows, err := f.r.ListDevicesByUser(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(rows))
	for _, d := range rows {
		out = append(out, nodeIP(d.NodeID, d.IP))
	}
	sort.Strings(out)
	return out
}

func nodeIP(node int64, ip string) string {
	return fmt.Sprintf("%d:%s", node, ip)
}

func (f *grantFixture) assertUser(t *testing.T, userID int64, onlineCount int, wantDevices ...string) {
	t.Helper()
	u, err := f.r.GetUser(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	got := f.devices(t, userID)
	sort.Strings(wantDevices)
	if u.OnlineCount != int64(onlineCount) || !equalStrings(got, wantDevices) {
		t.Fatalf("user %d: online_count=%d devices=%v, want online_count=%d devices=%v",
			userID, u.OnlineCount, got, onlineCount, wantDevices)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (f *grantFixture) peerIPs(t *testing.T, serverID int64) map[int64][]string {
	t.Helper()
	now := time.Now()
	peers, err := f.r.ListPeerDeviceIPsForServer(context.Background(), serverID, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return peers
}

// seedSnapshot writes the device rows every scenario starts from:
//
//	direct     .1 on n1 (s1),  .2 on n2 (s1),  .1 on n3 (s2)
//	groupOnly  .3 on n1 (s1),  .3 on n3 (s2)
//	mixed      .4 on n1 (s1)
func (f *grantFixture) seedSnapshot(t *testing.T) time.Time {
	t.Helper()
	seenAt := time.Unix(5000, 0).UTC()
	if got := f.ingest(t, f.agent1, 1, f.s1, seenAt,
		repo.NewOnlineDevice{UserID: f.direct, NodeID: f.n1, IP: "203.0.113.1"},
		repo.NewOnlineDevice{UserID: f.direct, NodeID: f.n2, IP: "203.0.113.2"},
		repo.NewOnlineDevice{UserID: f.groupOnly, NodeID: f.n1, IP: "203.0.113.3"},
		repo.NewOnlineDevice{UserID: f.mixed, NodeID: f.n1, IP: "203.0.113.4"},
	); got != 4 {
		t.Fatalf("s1 snapshot must ingest 4 devices, got %d", got)
	}
	if got := f.ingest(t, f.agent2, 1, f.s2, seenAt,
		repo.NewOnlineDevice{UserID: f.direct, NodeID: f.n3, IP: "203.0.113.1"},
		repo.NewOnlineDevice{UserID: f.groupOnly, NodeID: f.n3, IP: "203.0.113.3"},
	); got != 2 {
		t.Fatalf("s2 snapshot must ingest 2 devices, got %d", got)
	}
	return seenAt
}

func TestRevokedDirectGrantFreesDeviceSlotAndPeerIPs(t *testing.T) {
	f := newGrantFixture(t)
	ctx := context.Background()
	f.seedSnapshot(t)

	// direct's device_limit of 1 is exceeded by two distinct IPs.
	f.assertUser(t, f.direct, 2, nodeIP(f.n1, "203.0.113.1"), nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))
	peers := f.peerIPs(t, f.s2)
	if len(peers[f.direct]) != 2 || len(peers[f.groupOnly]) != 1 || len(peers[f.mixed]) != 0 {
		t.Fatalf("initial peer_device_ips from s2 = %v", peers)
	}

	// Revoke n1 on the user dimension: the row on n1 goes even though the
	// agent has not reported a new snapshot yet.
	if _, err := f.r.SetUserNodesAndBump(ctx, f.direct, []int64{f.n2, f.n3}); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.direct, 2, nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))
	peers = f.peerIPs(t, f.s2)
	if got := peers[f.direct]; len(got) != 1 || got[0] != "203.0.113.2" {
		t.Fatalf("peer_device_ips must drop the IP seen only on the revoked node, got %v", got)
	}

	// Revoke n2 too: only the s2 row remains, so the user is back within
	// device_limit and no longer occupies a peer slot on s2.
	if _, err := f.r.SetUserNodesAndBump(ctx, f.direct, []int64{f.n3}); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.direct, 1, nodeIP(f.n3, "203.0.113.1"))
	if peers = f.peerIPs(t, f.s2); len(peers[f.direct]) != 0 {
		t.Fatalf("a user without devices on other servers must not appear in peer_device_ips, got %v", peers[f.direct])
	}
}

func TestRevokedGrantOnNodeDimensionPrunesDevices(t *testing.T) {
	f := newGrantFixture(t)
	ctx := context.Background()
	f.seedSnapshot(t)

	// Replace n1's direct user list with mixed only: direct loses n1 (it
	// still holds n2/n3), mixed keeps it.
	if _, err := f.r.SetNodeUsersAndBump(ctx, f.n1, []int64{f.mixed}); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.direct, 2, nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))
	f.assertUser(t, f.mixed, 1, nodeIP(f.n1, "203.0.113.4"))
	// groupOnly was never a direct grant of n1 and keeps its group path.
	f.assertUser(t, f.groupOnly, 1, nodeIP(f.n1, "203.0.113.3"), nodeIP(f.n3, "203.0.113.3"))
}

func TestGroupNodeRemovalPrunesMembersUnlessAnotherGrantCoversIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(ctx context.Context, f *grantFixture) error
	}{
		{"update group", func(ctx context.Context, f *grantFixture) error {
			return f.r.UpdateGroupAndBump(ctx, f.group, repo.GroupParams{Name: "g"})
		}},
		{"delete group", func(ctx context.Context, f *grantFixture) error {
			return f.r.DeleteGroupAndBump(ctx, f.group)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			ctx := context.Background()
			f.seedSnapshot(t)
			if err := tc.run(ctx, f); err != nil {
				t.Fatal(err)
			}
			// groupOnly loses n1 but keeps its direct n3 row.
			f.assertUser(t, f.groupOnly, 1, nodeIP(f.n3, "203.0.113.3"))
			// mixed still reaches n1 directly: its row must survive.
			f.assertUser(t, f.mixed, 1, nodeIP(f.n1, "203.0.113.4"))
			// direct is untouched.
			f.assertUser(t, f.direct, 2, nodeIP(f.n1, "203.0.113.1"), nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))
		})
	}
}

func TestMembershipRemovalPrunesDevicesOnGroupNodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(ctx context.Context, f *grantFixture) error
	}{
		{"group dimension", func(ctx context.Context, f *grantFixture) error {
			_, err := f.r.SetGroupUsersAndBump(ctx, f.group, []int64{f.mixed})
			return err
		}},
		{"user dimension", func(ctx context.Context, f *grantFixture) error {
			_, err := f.r.SetUserGroupsAndBump(ctx, f.groupOnly, nil)
			return err
		}},
		{"batch group assignment", func(ctx context.Context, f *grantFixture) error {
			_, _, err := f.r.BatchSetUserGroupAndBump(ctx, []int64{f.groupOnly, f.mixed}, nil)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			ctx := context.Background()
			f.seedSnapshot(t)
			if err := tc.run(ctx, f); err != nil {
				t.Fatal(err)
			}
			f.assertUser(t, f.groupOnly, 1, nodeIP(f.n3, "203.0.113.3"))
			// mixed keeps its direct n1 grant in every variant.
			f.assertUser(t, f.mixed, 1, nodeIP(f.n1, "203.0.113.4"))
		})
	}
}

func TestRevokeUserNodeAndLegacySetterPruneDevices(t *testing.T) {
	f := newGrantFixture(t)
	ctx := context.Background()
	f.seedSnapshot(t)

	if err := f.r.RevokeUserNode(ctx, f.direct, f.n1); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.direct, 2, nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))

	if err := f.r.SetUserNodes(ctx, f.groupOnly, []int64{f.n3}); err != nil {
		t.Fatal(err)
	}
	// groupOnly still inherits n1 from the group, so that row stays.
	f.assertUser(t, f.groupOnly, 1, nodeIP(f.n1, "203.0.113.3"), nodeIP(f.n3, "203.0.113.3"))

	// Leaving the group afterwards removes the inherited path.
	if _, err := f.r.SetUserGroupsAndBump(ctx, f.groupOnly, nil); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.groupOnly, 1, nodeIP(f.n3, "203.0.113.3"))
}

func TestGrantChangesLeaveUnrelatedUsersAndCountsAlone(t *testing.T) {
	f := newGrantFixture(t)
	ctx := context.Background()
	f.seedSnapshot(t)

	// Re-granting the same nodes is a no-op and must not touch devices.
	if _, err := f.r.SetUserNodesAndBump(ctx, f.direct, []int64{f.n1, f.n2, f.n3}); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.direct, 2, nodeIP(f.n1, "203.0.113.1"), nodeIP(f.n2, "203.0.113.2"), nodeIP(f.n3, "203.0.113.1"))

	// Adding a grant never removes rows.
	if _, err := f.r.SetUserNodesAndBump(ctx, f.mixed, []int64{f.n1, f.n2}); err != nil {
		t.Fatal(err)
	}
	f.assertUser(t, f.mixed, 1, nodeIP(f.n1, "203.0.113.4"))

	// A user without devices is simply skipped.
	if _, err := f.r.SetUserNodesAndBump(ctx, f.stranger, nil); err != nil {
		t.Fatal(err)
	}
	u, err := f.r.GetUser(ctx, f.stranger)
	if err != nil || u.OnlineCount != 0 {
		t.Fatalf("stranger online_count=%d err=%v", u.OnlineCount, err)
	}
}

// A device snapshot that lands after the server was disabled must not bring
// back the rows and online counts the disable just cleared.
func TestIngestDeviceBatchIgnoresDisabledServer(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "s-late")
	node := mustCreateNode(t, r, server, "late", 443)
	user := mustCreateUserWithNodes(t, r, "late-user", []int64{node})
	agent, err := r.CreateAgent(ctx, server, "late-agent", "")
	if err != nil {
		t.Fatal(err)
	}
	device := []repo.NewOnlineDevice{{UserID: user, NodeID: node, IP: "203.0.113.9", Online: 1}}
	online := map[int64]int{user: 1}
	ingest := func(seq int64, seenAt time.Time) (int64, bool) {
		t.Helper()
		count, dup, err := r.IngestDeviceBatch(ctx, agent, seq, server, device, online, seenAt.Unix())
		if err != nil {
			t.Fatalf("ingest seq=%d: %v", seq, err)
		}
		return count, dup
	}
	assertState := func(wantRows, wantOnline int) {
		t.Helper()
		rows, err := r.ListDevicesByNode(ctx, node)
		if err != nil {
			t.Fatal(err)
		}
		u, err := r.GetUser(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != wantRows || u.OnlineCount != int64(wantOnline) {
			t.Fatalf("rows=%d online_count=%d, want %d/%d", len(rows), u.OnlineCount, wantRows, wantOnline)
		}
	}

	t1 := time.Unix(1000, 0).UTC()
	if count, _ := ingest(1, t1); count != 1 {
		t.Fatalf("first snapshot must ingest one device, got %d", count)
	}
	assertState(1, 1)

	if _, err := r.UpdateServerAndBump(ctx, server, "s-late", repo.ServerStatusDisabled, repo.ServerInventory{}); err != nil {
		t.Fatal(err)
	}
	assertState(0, 0)

	// Newer timestamp than anything stored: without the status check it
	// would pass the out-of-order filter and resurrect the row.
	t2 := time.Unix(2000, 0).UTC()
	if count, dup := ingest(2, t2); count != 0 || dup {
		t.Fatalf("a snapshot for a disabled server must be ignored: count=%d dup=%v", count, dup)
	}
	assertState(0, 0)
	// The batch is still marked so the agent's replay is a no-op.
	if _, dup, err := r.DeviceBatchCount(ctx, agent, 2); err != nil || !dup {
		t.Fatalf("ignored batch must still be recorded for idempotency: dup=%v err=%v", dup, err)
	}
	if count, dup := ingest(2, t2); count != 0 || !dup {
		t.Fatalf("replaying the ignored batch must be a duplicate: count=%d dup=%v", count, dup)
	}
	// The legitimate activity the snapshot reports is still recorded.
	u, err := r.GetUser(ctx, user)
	if err != nil || u.LastOnlineAt == nil || !u.LastOnlineAt.Equal(t2) {
		t.Fatalf("last_online_at must still advance for a disabled server's report: %v err=%v", u.LastOnlineAt, err)
	}

	// Once re-enabled the next snapshot restores the device.
	if _, err := r.UpdateServerAndBump(ctx, server, "s-late", repo.ServerStatusActive, repo.ServerInventory{}); err != nil {
		t.Fatal(err)
	}
	t3 := time.Unix(3000, 0).UTC()
	if count, _ := ingest(3, t3); count != 1 {
		t.Fatalf("snapshot after re-enable must ingest one device, got %d", count)
	}
	assertState(1, 1)
}
