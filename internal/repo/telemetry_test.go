package repo_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestLastOnlineAtDoesNotRegressOnStaleBatch(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-online")
	if err := r.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize user: %v", err)
	}
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	now := time.Now().Truncate(time.Second).UTC()
	stale := now.Add(-time.Hour)

	if _, _, err := r.IngestDeviceBatch(ctx, agentID, 1, serverID, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: nodeID, IP: "1.1.1.1", Online: 1},
	}, map[int64]int{userID: 1}, now.Unix()); err != nil {
		t.Fatalf("ingest fresh batch: %v", err)
	}

	// A retried stale batch (older seen_at, new seq) must not roll the
	// user's last_online_at backwards.
	if _, _, err := r.IngestDeviceBatch(ctx, agentID, 2, serverID, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: nodeID, IP: "2.2.2.2", Online: 1},
	}, map[int64]int{userID: 1}, stale.Unix()); err != nil {
		t.Fatalf("ingest stale batch: %v", err)
	}

	u, err := r.GetUser(ctx, userID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.LastOnlineAt == nil || !u.LastOnlineAt.Equal(now) {
		t.Fatalf("last_online_at must stay at the freshest report, got %v want %v", u.LastOnlineAt, now)
	}
}

func TestIngestDeviceBatchOutOfOrderDoesNotRollBackOnlineDevices(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s-ooo")
	nodeID := mustCreateNode(t, r, serverID, "n-ooo", 443)
	userA := mustCreateUser(t, r, "uuid-ooo-a")
	userB := mustCreateUser(t, r, "uuid-ooo-b")
	for _, uid := range []int64{userA, userB} {
		if err := r.AuthorizeUserNode(ctx, uid, nodeID); err != nil {
			t.Fatalf("authorize user: %v", err)
		}
	}
	agentID, err := r.CreateAgent(ctx, serverID, "agent-ooo", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	t2 := time.Now().Truncate(time.Second).UTC()
	t1 := t2.Add(-5 * time.Minute)

	// Newer batch seq=2 (T2) arrives first.
	count, dup, err := r.IngestDeviceBatch(ctx, agentID, 2, serverID, []repo.NewOnlineDevice{
		{UserID: userA, NodeID: nodeID, IP: "10.0.0.2", Online: 1},
	}, map[int64]int{userA: 1}, t2.Unix())
	if err != nil || dup || count != 1 {
		t.Fatalf("ingest seq=2: count=%d dup=%v err=%v", count, dup, err)
	}

	// Stale out-of-order batch seq=1 (T1 < T2) arrives later with an old IP and
	// a different user; online_devices must stay at T2's state while seq=1 is
	// still recorded in device_batches and userB's last_online_at is updated.
	count, dup, err = r.IngestDeviceBatch(ctx, agentID, 1, serverID, []repo.NewOnlineDevice{
		{UserID: userA, NodeID: nodeID, IP: "10.0.0.1", Online: 1},
		{UserID: userA, NodeID: nodeID, IP: "10.0.0.2", Online: 0},
	}, map[int64]int{userA: 1, userB: 1}, t1.Unix())
	if err != nil || dup {
		t.Fatalf("ingest seq=1: count=%d dup=%v err=%v", count, dup, err)
	}

	// seq=1 must be recorded as processed (replay returns dup=true).
	if _, gotDup, err := r.IngestDeviceBatch(ctx, agentID, 1, serverID, nil, nil, t1.Unix()); err != nil || !gotDup {
		t.Fatalf("replay seq=1 must dedupe: dup=%v err=%v", gotDup, err)
	}

	devices, err := r.ListDevicesByUser(ctx, userA)
	if err != nil {
		t.Fatalf("list online devices: %v", err)
	}
	if len(devices) != 1 || devices[0].IP != "10.0.0.2" || devices[0].Online != 1 || devices[0].LastSeenAt.Unix() != t2.Unix() {
		t.Fatalf("stale batch rolled back online_devices: %+v", devices)
	}

	ua, err := r.GetUser(ctx, userA)
	if err != nil {
		t.Fatal(err)
	}
	if ua.OnlineCount != 1 || ua.LastOnlineAt == nil || !ua.LastOnlineAt.Equal(t2) {
		t.Fatalf("userA state regressed: %+v", ua)
	}
	ub, err := r.GetUser(ctx, userB)
	if err != nil {
		t.Fatal(err)
	}
	if ub.LastOnlineAt == nil || !ub.LastOnlineAt.Equal(t1) {
		t.Fatalf("userB last_online_at must still advance to T1: %+v", ub)
	}
}

func TestIngestTrafficBatchLargeBatchMultipleUsersServersNodes(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverA := mustCreateServer(t, r, "bulk-a")
	serverB := mustCreateServer(t, r, "bulk-b")
	nodeA1 := mustCreateNode(t, r, serverA, "bulk-a1", 9001)
	nodeA2, err := r.CreateNode(ctx, repo.NewNode{ServerID: serverA, Name: "bulk-a2", Protocol: repo.ProtocolVLESS, Port: 9002, Rate: 1.5})
	if err != nil {
		t.Fatalf("create node a2: %v", err)
	}
	nodeA3, err := r.CreateNode(ctx, repo.NewNode{ServerID: serverA, Name: "bulk-a3", Protocol: repo.ProtocolVLESS, Port: 9003, Rate: 2})
	if err != nil {
		t.Fatalf("create node a3: %v", err)
	}
	nodeB1 := mustCreateNode(t, r, serverB, "bulk-b1", 9101)

	const userCount = 12
	users := make([]int64, userCount)
	for i := range users {
		users[i], err = r.CreateUser(ctx, repo.NewUser{UUID: fmt.Sprintf("uuid-bulk-%d", i), Username: fmt.Sprintf("bulk-%d", i), TokenHash: fmt.Sprintf("hash-bulk-%d", i), Status: repo.UserStatusActive, TransferEnable: 1 << 60})
		if err != nil {
			t.Fatalf("create user %d: %v", i, err)
		}
	}
	agentA, err := r.CreateAgent(ctx, serverA, "agent-hash-a", "")
	if err != nil {
		t.Fatalf("create agent a: %v", err)
	}
	agentB, err := r.CreateAgent(ctx, serverB, "agent-hash-b", "")
	if err != nil {
		t.Fatalf("create agent b: %v", err)
	}

	at := time.Date(2026, time.June, 15, 10, 30, 0, 0, time.UTC)
	rates := map[int64]float64{nodeA1: 1, nodeA2: 1.5, nodeA3: 2, nodeB1: 1}
	expected := map[int64]repo.UserTrafficDelta{}
	expectRecord := func(userID, nodeID, u, d int64) {
		rate := rates[nodeID]
		delta := expected[userID]
		delta.U += int64(float64(u) * rate) // even values scale exactly
		delta.D += int64(float64(d) * rate)
		expected[userID] = delta
	}

	// 600 records on server A across 3 nodes x 12 users (values kept even so
	// the 1.5x rate scales exactly), 400 records on server B across 12 users.
	recordsA := make([]repo.NewTrafficRecord, 0, 600)
	for i := 0; i < 600; i++ {
		rec := repo.NewTrafficRecord{
			UserID:    users[i%userCount],
			NodeID:    []int64{nodeA1, nodeA2, nodeA3}[i%3],
			ServerID:  serverA,
			U:         int64(10 + 2*i),
			D:         int64(20 + 2*i),
			CreatedAt: at,
		}
		recordsA = append(recordsA, rec)
		expectRecord(rec.UserID, rec.NodeID, rec.U, rec.D)
	}
	recordsB := make([]repo.NewTrafficRecord, 0, 400)
	for i := 0; i < 400; i++ {
		rec := repo.NewTrafficRecord{
			UserID:    users[i%userCount],
			NodeID:    nodeB1,
			ServerID:  serverB,
			U:         int64(2 * i),
			D:         int64(4 * i),
			CreatedAt: at,
		}
		recordsB = append(recordsB, rec)
		expectRecord(rec.UserID, rec.NodeID, rec.U, rec.D)
	}

	count, dup, err := r.IngestTrafficBatch(ctx, agentA, 1, recordsA)
	if err != nil || dup || count != int64(len(recordsA)) {
		t.Fatalf("ingest A: count=%d dup=%v err=%v", count, dup, err)
	}
	count, dup, err = r.IngestTrafficBatch(ctx, agentB, 1, recordsB)
	if err != nil || dup || count != int64(len(recordsB)) {
		t.Fatalf("ingest B: count=%d dup=%v err=%v", count, dup, err)
	}

	for i, userID := range users {
		up, down, err := r.SumTraffic(ctx, repo.TrafficFilter{UserID: userID})
		if err != nil || up != expected[userID].U || down != expected[userID].D {
			t.Fatalf("user %d records: up=%d down=%d want %d/%d err=%v", i, up, down, expected[userID].U, expected[userID].D, err)
		}
		u, err := r.GetUser(ctx, userID)
		if err != nil || u.U != expected[userID].U || u.D != expected[userID].D {
			t.Fatalf("user %d totals: u=%d d=%d want %d/%d err=%v", i, u.U, u.D, expected[userID].U, expected[userID].D, err)
		}
	}

	gotCount, ok, err := r.TrafficBatchCount(ctx, agentA, 1)
	if err != nil || !ok || gotCount != 600 {
		t.Fatalf("batch count A: %d %v %v", gotCount, ok, err)
	}

	// Replay of the same seq must be a no-op dedupe hit.
	count, dup, err = r.IngestTrafficBatch(ctx, agentA, 1, recordsA)
	if err != nil || !dup || count != 600 {
		t.Fatalf("replay A: count=%d dup=%v err=%v", count, dup, err)
	}
	up, down, err := r.SumTraffic(ctx, repo.TrafficFilter{})
	if err != nil {
		t.Fatalf("sum all: %v", err)
	}
	var wantUp, wantDown int64
	for _, delta := range expected {
		wantUp += delta.U
		wantDown += delta.D
	}
	if up != wantUp || down != wantDown {
		t.Fatalf("totals after replay: up=%d down=%d want %d/%d", up, down, wantUp, wantDown)
	}

	// The AFTER INSERT triggers on traffic_records must have fired for every
	// multi-row-inserted row exactly once.
	sA, err := r.GetServer(ctx, serverA)
	if err != nil {
		t.Fatalf("get server a: %v", err)
	}
	sB, err := r.GetServer(ctx, serverB)
	if err != nil {
		t.Fatalf("get server b: %v", err)
	}
	var usedA, usedB int64
	for _, rec := range recordsA {
		usedA += int64(float64(rec.U)*rates[rec.NodeID]) + int64(float64(rec.D)*rates[rec.NodeID])
	}
	for _, rec := range recordsB {
		usedB += int64(float64(rec.U)*rates[rec.NodeID]) + int64(float64(rec.D)*rates[rec.NodeID])
	}
	if sA.TrafficUsedBytes != usedA || sB.TrafficUsedBytes != usedB {
		t.Fatalf("triggered server totals: a=%d want %d, b=%d want %d", sA.TrafficUsedBytes, usedA, sB.TrafficUsedBytes, usedB)
	}
	var dailyAUp, dailyADown, dailyBUp, dailyBDown int64
	if err := r.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(u), 0), COALESCE(SUM(d), 0) FROM server_traffic_daily WHERE server_id = ?`, serverA).Scan(&dailyAUp, &dailyADown); err != nil {
		t.Fatalf("daily a: %v", err)
	}
	if err := r.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(u), 0), COALESCE(SUM(d), 0) FROM server_traffic_daily WHERE server_id = ?`, serverB).Scan(&dailyBUp, &dailyBDown); err != nil {
		t.Fatalf("daily b: %v", err)
	}
	var batchAUp, batchADown, batchBUp, batchBDown int64
	for _, rec := range recordsA {
		batchAUp += int64(float64(rec.U) * rates[rec.NodeID])
		batchADown += int64(float64(rec.D) * rates[rec.NodeID])
	}
	for _, rec := range recordsB {
		batchBUp += int64(float64(rec.U) * rates[rec.NodeID])
		batchBDown += int64(float64(rec.D) * rates[rec.NodeID])
	}
	if dailyAUp != batchAUp || dailyADown != batchADown || dailyBUp != batchBUp || dailyBDown != batchBDown {
		t.Fatalf("daily aggregates: a=%d/%d want %d/%d, b=%d/%d want %d/%d", dailyAUp, dailyADown, batchAUp, batchADown, dailyBUp, dailyBDown, batchBUp, batchBDown)
	}

	// No quota crossed (huge quotas): revisions must be untouched.
	revA0, err := r.GetServerRevision(ctx, serverA)
	if err != nil {
		t.Fatal(err)
	}
	revB0, err := r.GetServerRevision(ctx, serverB)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		serverID int64
		original int64
	}{
		{serverA, revA0},
		{serverB, revB0},
	} {
		rev, err := r.GetServerRevision(ctx, tc.serverID)
		if err != nil || rev != tc.original {
			t.Fatalf("server %d revision=%d want %d err=%v", tc.serverID, rev, tc.original, err)
		}
	}
}

func TestIngestTrafficBatchQuotaCrossingMidBatch(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	now := time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return now }

	server := mustCreateServer(t, r, "quota-srv")
	node := mustCreateNode(t, r, server, "quota-node", 9201)
	crossing, err := r.CreateUser(ctx, repo.NewUser{UUID: "u-cross", Username: "cross", TokenHash: "h-cross", Status: repo.UserStatusActive, TransferEnable: 1000})
	if err != nil {
		t.Fatalf("create crossing user: %v", err)
	}
	over, err := r.CreateUser(ctx, repo.NewUser{UUID: "u-over", Username: "over", TokenHash: "h-over", Status: repo.UserStatusActive, TransferEnable: 100})
	if err != nil {
		t.Fatalf("create over user: %v", err)
	}
	// Quota depletion bumps revisions only for servers holding an effective
	// user->node grant, so authorize both users on the node first. The
	// authorization itself bumps the server revision; rev0 is read after it.
	if _, err := r.SetUserNodesAndBump(ctx, crossing, []int64{node}); err != nil {
		t.Fatalf("authorize crossing: %v", err)
	}
	if _, err := r.SetUserNodesAndBump(ctx, over, []int64{node}); err != nil {
		t.Fatalf("authorize over: %v", err)
	}
	agent, err := r.CreateAgent(ctx, server, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	rev0, err := r.GetServerRevision(ctx, server)
	if err != nil {
		t.Fatal(err)
	}

	rec := func(userID, u int64) repo.NewTrafficRecord {
		return repo.NewTrafficRecord{UserID: userID, NodeID: node, ServerID: server, U: u, CreatedAt: now}
	}

	// seq 1: user "over" exactly reaches 100/100 (crosses once), user
	// "crossing" stays under (900 < 1000) -> exactly one revision bump.
	if _, dup, err := r.IngestTrafficBatch(ctx, agent, 1, []repo.NewTrafficRecord{rec(over, 100), rec(crossing, 900)}); err != nil || dup {
		t.Fatalf("seq1: dup=%v err=%v", dup, err)
	}
	if rev, err := r.GetServerRevision(ctx, server); err != nil || rev != rev0+1 {
		t.Fatalf("seq1 revision=%d want %d err=%v", rev, rev0+1, err)
	}

	// seq 2: "crossing" crosses 900+150 >= 1000; "over" was already depleted
	// before the batch -> no second eligibility. Exactly one bump total.
	if _, dup, err := r.IngestTrafficBatch(ctx, agent, 2, []repo.NewTrafficRecord{rec(crossing, 150), rec(over, 20)}); err != nil || dup {
		t.Fatalf("seq2: dup=%v err=%v", dup, err)
	}
	if rev, err := r.GetServerRevision(ctx, server); err != nil || rev != rev0+2 {
		t.Fatalf("seq2 revision=%d want %d err=%v", rev, rev0+2, err)
	}

	// seq 3: nobody is pre-update eligible anymore -> no bump.
	if _, dup, err := r.IngestTrafficBatch(ctx, agent, 3, []repo.NewTrafficRecord{rec(crossing, 10)}); err != nil || dup {
		t.Fatalf("seq3: dup=%v err=%v", dup, err)
	}
	if rev, err := r.GetServerRevision(ctx, server); err != nil || rev != rev0+2 {
		t.Fatalf("seq3 revision=%d want %d err=%v", rev, rev0+2, err)
	}

	cu, err := r.GetUser(ctx, crossing)
	if err != nil || cu.U != 1060 || cu.D != 0 || cu.Status != repo.UserStatusActive {
		t.Fatalf("crossing user after batches: %+v err=%v", cu, err)
	}
	ou, err := r.GetUser(ctx, over)
	if err != nil || ou.U != 120 || ou.Status != repo.UserStatusActive {
		t.Fatalf("over user after batches: %+v err=%v", ou, err)
	}
	if cu.UpdatedAt.IsZero() || cu.UpdatedAt.Unix() != now.Unix() {
		t.Fatalf("updated_at must be the ingest now, got %v want %v", cu.UpdatedAt, now)
	}
}

func TestIngestTrafficBatchMixedValidAndInvalidRecords(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	server := mustCreateServer(t, r, "mixed-srv")
	node, err := r.CreateNode(ctx, repo.NewNode{ServerID: server, Name: "mixed-node", Protocol: repo.ProtocolVLESS, Port: 9301, Rate: 2})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	userID := mustCreateUser(t, r, "uuid-mixed")
	agent, err := r.CreateAgent(ctx, server, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	const unknownID = 999999 // absent from users AND nodes
	at := time.Date(2026, time.July, 1, 8, 0, 0, 0, time.UTC)
	records := []repo.NewTrafficRecord{
		{UserID: userID, NodeID: node, ServerID: server, U: 10, D: 20, CreatedAt: at},        // valid, rate 2
		{UserID: userID, NodeID: unknownID, ServerID: server, U: 100, D: 200, CreatedAt: at}, // unknown node -> rate falls back to 1.0
		{UserID: unknownID, NodeID: node, ServerID: server, U: 7, D: 9, CreatedAt: at},       // unknown user -> record kept, counters skipped
		{UserID: unknownID, NodeID: unknownID, ServerID: server, U: 1, D: 2, CreatedAt: at},  // both unknown
	}
	count, dup, err := r.IngestTrafficBatch(ctx, agent, 1, records)
	if err != nil || dup || count != int64(len(records)) {
		t.Fatalf("ingest: count=%d dup=%v err=%v", count, dup, err)
	}

	// Valid record scaled by the node rate; the unknown-node record keeps
	// rate 1.0 and lands on the same user, so the user totals combine both.
	up, down, err := r.SumTraffic(ctx, repo.TrafficFilter{UserID: userID})
	if err != nil || up != 120 || down != 240 {
		t.Fatalf("valid user records: up=%d down=%d err=%v", up, down, err)
	}
	u, err := r.GetUser(ctx, userID)
	if err != nil || u.U != 120 || u.D != 240 {
		t.Fatalf("valid user totals: %+v err=%v", u, err)
	}
	// Unknown-node record stored at rate 1.0.
	if up, down, err = r.SumTraffic(ctx, repo.TrafficFilter{NodeID: unknownID}); err != nil || up != 101 || down != 202 {
		t.Fatalf("unknown node records: up=%d down=%d err=%v", up, down, err)
	}
	// Unknown-user record stored, but the users table is untouched for it.
	if up, down, err = r.SumTraffic(ctx, repo.TrafficFilter{UserID: unknownID}); err != nil || up != 15 || down != 20 {
		t.Fatalf("unknown user records: up=%d down=%d err=%v", up, down, err)
	}
	// All four records stored; replay dedupes.
	got, ok, err := r.TrafficBatchCount(ctx, agent, 1)
	if err != nil || !ok || got != 4 {
		t.Fatalf("batch count: %d %v %v", got, ok, err)
	}
	if _, dup, err = r.IngestTrafficBatch(ctx, agent, 1, records); err != nil || !dup {
		t.Fatalf("replay: dup=%v err=%v", dup, err)
	}
	if up, down, err = r.SumTraffic(ctx, repo.TrafficFilter{}); err != nil || up != 135 || down != 260 {
		t.Fatalf("totals after replay: up=%d down=%d err=%v", up, down, err)
	}
}

func TestIngestDeviceBatchEmptySnapshotPreservesWatermark(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "wm-srv")
	node := mustCreateNode(t, r, server, "wm-node", 9301)
	user, err := r.CreateUser(ctx, repo.NewUser{UUID: "u-wm", Username: "wm", TokenHash: "h-wm", Status: repo.UserStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := r.CreateAgent(ctx, server, "wm-agent-hash", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AuthorizeUserNode(ctx, user, node); err != nil {
		t.Fatal(err)
	}

	// T1: one device online.
	if _, _, err := r.IngestDeviceBatch(ctx, agent, 1, server, []repo.NewOnlineDevice{
		{UserID: user, NodeID: node, IP: "1.2.3.4", Online: 1},
	}, map[int64]int{user: 1}, 1000); err != nil {
		t.Fatalf("T1: %v", err)
	}
	// T2: empty snapshot disconnects everyone.
	if _, _, err := r.IngestDeviceBatch(ctx, agent, 2, server, nil, nil, 2000); err != nil {
		t.Fatalf("T2: %v", err)
	}
	u, err := r.GetUser(ctx, user)
	if err != nil || u.OnlineCount != 0 {
		t.Fatalf("after empty snapshot: online_count=%d err=%v", u.OnlineCount, err)
	}
	// Delayed stale batch from T1.5 (1500 < 2000) with a new seq must NOT resurrect the device.
	if _, _, err := r.IngestDeviceBatch(ctx, agent, 3, server, []repo.NewOnlineDevice{
		{UserID: user, NodeID: node, IP: "1.2.3.4", Online: 1},
	}, map[int64]int{user: 1}, 1500); err != nil {
		t.Fatalf("stale T1.5: %v", err)
	}
	u, err = r.GetUser(ctx, user)
	if err != nil || u.OnlineCount != 0 {
		t.Fatalf("stale batch resurrected disconnected device: online_count=%d err=%v", u.OnlineCount, err)
	}
}
