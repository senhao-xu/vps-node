package repo_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

func newUsageRepo(t *testing.T) *repo.Repo {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return repo.New(d.DB)
}

func TestServersMonthlyUsageBatchMatchesPerServer(t *testing.T) {
	r := newUsageRepo(t)
	ctx := context.Background()

	serverA := mustCreateServer(t, r, "reset-day-1")
	serverB := mustCreateServer(t, r, "reset-day-15")
	nodeA := mustCreateNode(t, r, serverA, "a", 8001)
	nodeB := mustCreateNode(t, r, serverB, "b", 8002)
	user := mustCreateUser(t, r, "u1")
	agentA, err := r.CreateAgent(ctx, serverA, "hash-a", "")
	if err != nil {
		t.Fatal(err)
	}
	agentB, err := r.CreateAgent(ctx, serverB, "hash-b", "")
	if err != nil {
		t.Fatal(err)
	}

	current, err := r.GetServer(ctx, serverB)
	if err != nil {
		t.Fatal(err)
	}
	current.TrafficResetDay = 15
	if _, err := r.UpdateServerAndBump(ctx, serverB, current.Name, current.Status, repo.ServerInventory{TrafficResetDay: 15, TrafficAccounting: "max"}); err != nil {
		t.Fatalf("set reset day: %v", err)
	}

	now := time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)
	monthStart := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	boundary := time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC)
	recordsA := []repo.NewTrafficRecord{
		{UserID: user, NodeID: nodeA, ServerID: serverA, U: 100, D: 50, CreatedAt: monthStart},
		{UserID: user, NodeID: nodeA, ServerID: serverA, U: 11, D: 22, CreatedAt: boundary},
	}
	recordsB := []repo.NewTrafficRecord{
		{UserID: user, NodeID: nodeB, ServerID: serverB, U: 500, D: 500, CreatedAt: boundary.AddDate(0, 0, -5)},
		{UserID: user, NodeID: nodeB, ServerID: serverB, U: 7, D: 3, CreatedAt: boundary},
		{UserID: user, NodeID: nodeB, ServerID: serverB, U: 900, D: 1200, CreatedAt: boundary.AddDate(0, 0, 2)},
	}
	if _, _, err := r.IngestTrafficBatch(ctx, agentA, 1, recordsA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.IngestTrafficBatch(ctx, agentB, 1, recordsB); err != nil {
		t.Fatal(err)
	}

	servers, err := r.ListServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := r.ServersMonthlyUsage(ctx, servers, now)
	if err != nil {
		t.Fatalf("batch usage: %v", err)
	}
	if len(usage) != 2 {
		t.Fatalf("expected usage for 2 servers, got %d", len(usage))
	}
	for _, s := range servers {
		wantUp, wantDown, wantUsed, err := r.ServerMonthlyUsage(ctx, s, now)
		if err != nil {
			t.Fatalf("single usage: %v", err)
		}
		got := usage[s.ID]
		if got.UploadBytes != wantUp || got.DownloadBytes != wantDown || got.UsedBytes != wantUsed {
			t.Fatalf("server %d batch=%+v single=%d/%d/%d", s.ID, got, wantUp, wantDown, wantUsed)
		}
	}

	a := usage[serverA]
	if a.UploadBytes != 111 || a.DownloadBytes != 72 || a.UsedBytes != 111 {
		t.Fatalf("server A (max accounting) usage mismatch: %+v", a)
	}
	b := usage[serverB]
	if b.UploadBytes != 907 || b.DownloadBytes != 1203 || b.UsedBytes != 1203 {
		t.Fatalf("server B (reset day 15) usage mismatch: %+v", b)
	}
}

func TestServersMonthlyUsageEmptyAndUntouchedServer(t *testing.T) {
	r := newUsageRepo(t)
	ctx := context.Background()

	usage, err := r.ServersMonthlyUsage(ctx, nil, time.Now())
	if err != nil || len(usage) != 0 {
		t.Fatalf("empty input must yield an empty map: %v %v", usage, err)
	}

	server := mustCreateServer(t, r, "quiet")
	s, err := r.GetServer(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	usage, err = r.ServersMonthlyUsage(ctx, []repo.Server{s}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	row := usage[server]
	if row.UploadBytes != 0 || row.DownloadBytes != 0 || row.UsedBytes != 0 {
		t.Fatalf("server without traffic must be all zeros, got %+v", row)
	}
}
