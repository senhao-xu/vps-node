package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"vps-node/internal/db"
)

// Migration 0023 adds the standalone created_at index on traffic_records:
// global dashboard/range queries and retention sweeps filter by created_at
// alone, which the composite (user_id|node_id|server_id, created_at) indexes
// cannot serve.
func TestMigrationTrafficCreatedAt(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "traffic-idx.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var n int
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_traffic_records_created_at'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("idx_traffic_records_created_at missing after migration: n=%d err=%v", n, err)
	}

	// Re-running the runner must be a no-op and keep the index.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("idempotent migrate: %v", err)
	}
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_traffic_records_created_at'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("index lost after re-migration: n=%d err=%v", n, err)
	}

	// The index actually serves created_at range lookups.
	if _, err := d.ExecContext(ctx,
		`INSERT INTO traffic_records (user_id, node_id, server_id, u, d, created_at) VALUES (1, 1, 1, 1, 1, 1000)`); err != nil {
		t.Fatalf("seed row: %v", err)
	}
	var count int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM traffic_records WHERE created_at >= 500 AND created_at < 2000`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("created_at range query: count=%d err=%v", count, err)
	}
}
