package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestUserTrafficResetMigrationUpgrade(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}

	for _, name := range []string{"idx_users_next_reset_at"} {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s missing: n=%d err=%v", name, n, err)
		}
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, created_at, updated_at) VALUES ('u1', 'legacy', 'h1', 1, 1)`); err != nil {
		t.Fatalf("seed legacy user: %v", err)
	}
	row := d.QueryRowContext(ctx,
		`SELECT traffic_reset_mode, next_reset_at, last_reset_at, reset_count FROM users WHERE uuid = 'u1'`)
	var mode string
	var nextResetAt, lastResetAt, resetCount any
	if err := row.Scan(&mode, &nextResetAt, &lastResetAt, &resetCount); err != nil {
		t.Fatalf("scan legacy user: %v", err)
	}
	if mode != "none" || nextResetAt != nil || lastResetAt != nil || resetCount != int64(0) {
		t.Fatalf("legacy user must default to no schedule, got mode=%s next=%v last=%v count=%v", mode, nextResetAt, lastResetAt, resetCount)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, traffic_reset_mode, created_at, updated_at) VALUES ('u2', 'bad', 'h2', 'weekly', 1, 1)`); err == nil {
		t.Fatalf("unknown reset mode must violate the CHECK constraint")
	}
}
