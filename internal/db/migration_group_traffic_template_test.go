package db

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestGroupTrafficTemplateMigrationUpgrade(t *testing.T) {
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
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'idx_user_groups_user'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("idx_user_groups_user missing: n=%d err=%v", n, err)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO permission_groups (name, created_at, updated_at) VALUES ('g', 1, 1)`); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	var quota, speed, device int64
	var mode string
	if err := d.QueryRowContext(ctx,
		`SELECT transfer_enable, traffic_reset_mode, speed_limit, device_limit FROM permission_groups WHERE name = 'g'`).
		Scan(&quota, &mode, &speed, &device); err != nil {
		t.Fatalf("scan group: %v", err)
	}
	if quota != 0 || speed != 0 || device != 0 || mode != "none" {
		t.Fatalf("new groups must default to unlimited template, got quota=%d speed=%d device=%d mode=%s", quota, speed, device, mode)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, created_at, updated_at) VALUES ('u1', 'fresh', 'h1', 1, 1)`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var source string
	if err := d.QueryRowContext(ctx, `SELECT traffic_source FROM users WHERE uuid = 'u1'`).Scan(&source); err != nil {
		t.Fatalf("scan user: %v", err)
	}
	if source != "custom" {
		t.Fatalf("new users must default to custom traffic source, got %s", source)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, traffic_source, created_at, updated_at) VALUES ('u2', 'bad', 'h2', 'both', 1, 1)`); err == nil {
		t.Fatalf("unknown traffic source must violate the CHECK constraint")
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO permission_groups (name, traffic_reset_mode, created_at, updated_at) VALUES ('bad', 'weekly', 1, 1)`); err == nil {
		t.Fatalf("unknown group reset mode must violate the CHECK constraint")
	}
}

// A database with legacy multi-group memberships must converge to one row per
// user (earliest created_at, then smallest group_id) and keep existing users
// on the custom traffic source so their effective params stay unchanged.
func TestGroupTrafficTemplateMigrationConvergesLegacyMemberships(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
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
		if version < 28 {
			if err := d.applyMigration(ctx, version, entry.Name()); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, g := range []struct {
		id   int64
		name string
	}{
		{1, "early"},
		{2, "late"},
	} {
		if _, err := d.ExecContext(ctx,
			`INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (?, ?, 1, 1)`, g.id, g.name); err != nil {
			t.Fatalf("seed group %d: %v", g.id, err)
		}
	}
	for i, u := range []struct {
		uuid string
	}{
		{"multi"},
		{"solo"},
	} {
		if _, err := d.ExecContext(ctx,
			`INSERT INTO users (uuid, username, token_hash, transfer_enable, u, d, created_at, updated_at) VALUES (?, ?, ?, 100, 12, 34, 5, 6)`, u.uuid, u.uuid, fmt.Sprintf("hash-%d", i)); err != nil {
			t.Fatalf("seed user %s: %v", u.uuid, err)
		}
	}
	// multi: group 2 joined earliest (created_at 3) must win over group 1 (created_at 5).
	if _, err := d.ExecContext(ctx,
		`INSERT INTO user_groups (user_id, group_id, created_at)
		 SELECT id, 2, 3 FROM users WHERE uuid = 'multi'
		 UNION ALL SELECT id, 1, 5 FROM users WHERE uuid = 'multi'`); err != nil {
		t.Fatalf("seed multi membership: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (3, 'tie-b', 1, 1)`); err != nil {
		t.Fatalf("seed tie group: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, transfer_enable, u, d, created_at, updated_at) VALUES ('tied', 'tied', 'hash-t', 100, 12, 34, 5, 6)`); err != nil {
		t.Fatalf("seed tied user: %v", err)
	}
	// tied: same-second joins on groups 1 and 3 must keep the smaller group id.
	if _, err := d.ExecContext(ctx,
		`INSERT INTO user_groups (user_id, group_id, created_at)
		 SELECT id, 3, 7 FROM users WHERE uuid = 'tied'
		 UNION ALL SELECT id, 1, 7 FROM users WHERE uuid = 'tied'`); err != nil {
		t.Fatalf("seed tied membership: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO user_groups (user_id, group_id, created_at)
		 SELECT id, 1, 9 FROM users WHERE uuid = 'solo'`); err != nil {
		t.Fatalf("seed solo membership: %v", err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var groupID int64
	if err := d.QueryRowContext(ctx,
		`SELECT group_id FROM user_groups WHERE user_id = (SELECT id FROM users WHERE uuid = 'multi')`).
		Scan(&groupID); err != nil {
		t.Fatalf("scan membership: %v", err)
	}
	if groupID != 2 {
		t.Fatalf("earliest membership must survive, got group %d", groupID)
	}
	if err := d.QueryRowContext(ctx,
		`SELECT group_id FROM user_groups WHERE user_id = (SELECT id FROM users WHERE uuid = 'tied')`).
		Scan(&groupID); err != nil {
		t.Fatalf("scan tied membership: %v", err)
	}
	if groupID != 1 {
		t.Fatalf("same-second tie must keep the smaller group id, got group %d", groupID)
	}

	var count int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_groups`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("one membership per user expected, got %d rows", count)
	}

	var transferEnable int64
	var source string
	if err := d.QueryRowContext(ctx,
		`SELECT transfer_enable, traffic_source FROM users WHERE uuid = 'multi'`).
		Scan(&transferEnable, &source); err != nil {
		t.Fatal(err)
	}
	if transferEnable != 100 || source != "custom" {
		t.Fatalf("legacy user params must be untouched, got quota=%d source=%s", transferEnable, source)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}
}
