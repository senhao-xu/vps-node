package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"vps-node/internal/db"
)

// Migration 0026 adds servers.last_apply_error, the heartbeat-reported
// config-apply failure message. A plain ADD COLUMN with an empty-string
// default keeps legacy rows clean (no error) without a table rebuild.
func TestMigrationServerLastApplyError(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "last-apply-error.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if _, err := d.ExecContext(ctx,
		`INSERT INTO servers (name, status, created_at, updated_at) VALUES ('legacy', 'active', 1000, 1000)`); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	var applyError string
	if err := d.QueryRowContext(ctx, `SELECT last_apply_error FROM servers WHERE name = 'legacy'`).Scan(&applyError); err != nil || applyError != "" {
		t.Fatalf("legacy rows must default to empty last_apply_error: %q err=%v", applyError, err)
	}

	if _, err := d.ExecContext(ctx,
		`UPDATE servers SET last_apply_error = 'apply failed: start reality' WHERE name = 'legacy'`); err != nil {
		t.Fatalf("update last_apply_error: %v", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT last_apply_error FROM servers WHERE name = 'legacy'`).Scan(&applyError); err != nil || applyError != "apply failed: start reality" {
		t.Fatalf("last_apply_error must be writable: %q err=%v", applyError, err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("idempotent migrate: %v", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT last_apply_error FROM servers WHERE name = 'legacy'`).Scan(&applyError); err != nil || applyError != "apply failed: start reality" {
		t.Fatalf("last_apply_error lost after re-migration: %q err=%v", applyError, err)
	}
}
