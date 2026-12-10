package db

import (
	"context"
	"io/fs"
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

	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'idx_users_next_reset_at'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("idx_users_next_reset_at missing: n=%d err=%v", n, err)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, created_at, updated_at) VALUES ('u1', 'fresh', 'h1', 1, 1)`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var mode string
	var nextResetAt any
	if err := d.QueryRowContext(ctx, `SELECT traffic_reset_mode, next_reset_at FROM users WHERE uuid = 'u1'`).Scan(&mode, &nextResetAt); err != nil {
		t.Fatalf("scan user: %v", err)
	}
	if mode != "none" || nextResetAt != nil {
		t.Fatalf("new users must default to no schedule, got mode=%s next=%v", mode, nextResetAt)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, traffic_reset_mode, created_at, updated_at) VALUES ('u2', 'bad', 'h2', 'weekly', 1, 1)`); err == nil {
		t.Fatalf("unknown reset mode must violate the CHECK constraint")
	}
}

// A database that already holds users from before migration 27 must keep
// their usage and pick up the "no schedule" defaults.
func TestUserTrafficResetMigrationBackfillsExistingUsers(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if _, err := d.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		version, err := migrationVersion(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if version < 27 {
			if err := d.applyMigration(ctx, version, entry.Name()); err != nil {
				t.Fatal(err)
			}
		}
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, status, transfer_enable, u, d, created_at, updated_at) VALUES ('legacy', 'legacy', 'hash', 'active', 100, 12, 34, 5, 6)`); err != nil {
		t.Fatalf("seed legacy user: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var mode string
	var u, dBytes, resetCount int64
	var nextResetAt, lastResetAt any
	if err := d.QueryRowContext(ctx,
		`SELECT traffic_reset_mode, next_reset_at, last_reset_at, reset_count, u, d FROM users WHERE uuid = 'legacy'`).
		Scan(&mode, &nextResetAt, &lastResetAt, &resetCount, &u, &dBytes); err != nil {
		t.Fatalf("scan legacy user: %v", err)
	}
	if mode != "none" || nextResetAt != nil || lastResetAt != nil || resetCount != 0 {
		t.Fatalf("legacy user must default to no schedule: mode=%s next=%v last=%v count=%d", mode, nextResetAt, lastResetAt, resetCount)
	}
	if u != 12 || dBytes != 34 {
		t.Fatalf("legacy usage must survive: u=%d d=%d", u, dBytes)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}
}
