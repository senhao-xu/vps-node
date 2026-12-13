package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"vps-node/internal/db"
)

func TestMigration0032Indexes(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "indexes.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	wantIndexes := []string{
		"idx_visit_records_created_at",
		"idx_online_devices_last_seen_at",
		"idx_traffic_batches_received_at",
		"idx_device_batches_received_at",
		"idx_visit_batches_received_at",
	}
	assertIndexes := func() {
		t.Helper()
		for _, idx := range wantIndexes {
			var count int
			if err := d.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&count); err != nil || count != 1 {
				t.Fatalf("index %s missing: count=%d err=%v", idx, count, err)
			}
		}
	}
	assertIndexes()

	// Re-running Migrate must be idempotent and keep all five indexes.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	assertIndexes()
}
