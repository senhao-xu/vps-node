package repo_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

func newRawDBRepo(t *testing.T) (*db.DB, *repo.Repo) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return d, repo.New(d.DB)
}

func TestDeleteTrafficRecordsBeyondCapUsesIdBoundary(t *testing.T) {
	d, r := newRawDBRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-cap")

	now := time.Now()
	records := make([]repo.NewTrafficRecord, 0, 30)
	for i := 0; i < 30; i++ {
		records = append(records, repo.NewTrafficRecord{
			UserID: userID, NodeID: nodeID, ServerID: serverID,
			U: 1, D: 1, CreatedAt: now.Add(time.Duration(i) * time.Minute),
		})
	}
	if err := r.InsertTrafficRecords(ctx, records); err != nil {
		t.Fatalf("seed traffic: %v", err)
	}

	// Bounded batches in a loop until nothing is left beyond the cap.
	var deleted int64
	for {
		n, err := r.DeleteTrafficRecordsBeyondCap(ctx, 12, 7)
		if err != nil {
			t.Fatalf("cap delete: %v", err)
		}
		deleted += n
		if n < 7 {
			break
		}
	}
	if deleted != 18 {
		t.Fatalf("expected 18 rows beyond cap deleted, got %d", deleted)
	}

	var count int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM traffic_records`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 12 {
		t.Fatalf("cap must keep 12 newest rows, got %d", count)
	}

	// The survivors must be the highest ids (newest records).
	var maxID, minID int64
	if err := d.QueryRowContext(ctx, `SELECT MIN(id), MAX(id) FROM traffic_records`).Scan(&minID, &maxID); err != nil {
		t.Fatalf("min/max: %v", err)
	}
	if maxID-minID != 11 {
		t.Fatalf("cap must keep a contiguous newest window, min=%d max=%d", minID, maxID)
	}

	// Nothing beyond the cap: a further drain deletes nothing.
	n, err := r.DeleteTrafficRecordsBeyondCap(ctx, 12, 7)
	if err != nil || n != 0 {
		t.Fatalf("idempotent cap delete: %d %v", n, err)
	}

	// keep=0 keeps nothing.
	n, err = r.DeleteTrafficRecordsBeyondCap(ctx, 0, 500)
	if err != nil || n != 12 {
		t.Fatalf("keep=0 must delete everything: %d %v", n, err)
	}

	// Single-resolve cutoff + batched delete up to cutoff ID.
	if err := r.InsertTrafficRecords(ctx, records); err != nil {
		t.Fatalf("reseed traffic: %v", err)
	}
	cutoffID, ok, err := r.TrafficRecordsCapCutoffID(ctx, 10)
	if err != nil || !ok {
		t.Fatalf("cutoff lookup: id=%d ok=%v err=%v", cutoffID, ok, err)
	}
	var batchDeleted int64
	for {
		n, err := r.DeleteTrafficRecordsUpToIDBatch(ctx, cutoffID, 6)
		if err != nil {
			t.Fatalf("delete up to cutoff: %v", err)
		}
		batchDeleted += n
		if n < 6 {
			break
		}
	}
	if batchDeleted != 20 {
		t.Fatalf("expected 20 rows deleted up to cutoff, got %d", batchDeleted)
	}
	if _, ok, err := r.TrafficRecordsCapCutoffID(ctx, 10); err != nil || ok {
		t.Fatalf("within cap must return ok=false, got ok=%v err=%v", ok, err)
	}
}
