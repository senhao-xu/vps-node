package db

import (
	"context"
	"path/filepath"
	"testing"
)

// TestGroupCustomNodeEntriesMigrationUpgrade replays the pre-0025 schema with
// an existing group grant, applies 0025 and asserts the new whitelist table is
// created, is idempotent, and cascades from both parents.
func TestGroupCustomNodeEntriesMigrationUpgrade(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()

	if _, err := d.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, m := range []struct {
		version int64
		name    string
	}{
		{1, "0001_init.sql"},
		{2, "0002_visit_records.sql"},
		{3, "0003_node_address.sql"},
		{4, "0004_node_ipv6.sql"},
		{5, "0005_stateless_agent.sql"},
		{6, "0006_custom_nodes.sql"},
		{7, "0007_node_chain.sql"},
		{8, "0008_custom_nodes_user_agent.sql"},
		{9, "0009_custom_nodes_insecure_tls.sql"},
		{10, "0010_user_custom_node_entries.sql"},
		{11, "0011_nodes_socks_protocol.sql"},
		{12, "0012_nodes_chain_custom_exit.sql"},
		{13, "0013_nodes_http_protocol.sql"},
		{14, "0014_server_inventory.sql"},
		{15, "0015_server_details.sql"},
		{16, "0016_entity_identity.sql"},
		{17, "0017_server_traffic_and_expiry.sql"},
		{18, "0018_server_observed_ipv6.sql"},
		{19, "0019_detection_framework.sql"},
		{20, "0020_custom_node_traffic_and_overrides.sql"},
		{21, "0021_custom_nodes_auto_refresh.sql"},
		{22, "0022_user_groups.sql"},
		{23, "0023_traffic_records_created_at.sql"},
		{24, "0024_visit_record_traffic.sql"},
	} {
		if err := d.applyMigration(ctx, m.version, m.name); err != nil {
			t.Fatalf("apply %s: %v", m.name, err)
		}
	}

	if _, err := d.ExecContext(ctx, `INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (1, 'legacy-group', 1, 1)`); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (1, 'legacy', 'links', X'01', 1, 1)`); err != nil {
		t.Fatalf("seed custom node: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO group_custom_nodes (group_id, custom_node_id, created_at) VALUES (1, 1, 1)`); err != nil {
		t.Fatalf("seed grant: %v", err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate to 0025: %v", err)
	}

	var name string
	if err := d.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'group_custom_node_entries'`).Scan(&name); err != nil {
		t.Fatalf("group_custom_node_entries table missing: %v", err)
	}
	var index string
	if err := d.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_group_custom_node_entries_node'`).Scan(&index); err != nil {
		t.Fatalf("group_custom_node_entries index missing: %v", err)
	}

	// An existing whole-source grant survives with no whitelist rows.
	var grants int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_custom_nodes WHERE group_id = 1`).Scan(&grants); err != nil {
		t.Fatalf("count grants: %v", err)
	}
	if grants != 1 {
		t.Fatalf("grant did not survive the migration, got %d", grants)
	}

	if _, err := d.ExecContext(ctx, `INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (1, 1, 'abc', 1)`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (1, 1, 'abc', 2)`); err == nil {
		t.Fatal("duplicate (group_id, custom_node_id, entry_key) must be rejected")
	}

	// Applying the migration again is a no-op and keeps the row.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var entries int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_custom_node_entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 1 {
		t.Fatalf("entries after idempotent migrate = %d", entries)
	}

	// Deleting the custom node cascades the whitelist.
	if _, err := d.ExecContext(ctx, `DELETE FROM custom_nodes WHERE id = 1`); err != nil {
		t.Fatalf("delete custom node: %v", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_custom_node_entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 0 {
		t.Fatalf("custom node delete must cascade the whitelist, got %d", entries)
	}

	// Deleting the group cascades the whitelist too.
	if _, err := d.ExecContext(ctx, `INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (2, 'other', 'links', X'02', 1, 1)`); err != nil {
		t.Fatalf("seed custom node: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (1, 2, 'def', 1)`); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM permission_groups WHERE id = 1`); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_custom_node_entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 0 {
		t.Fatalf("group delete must cascade the whitelist, got %d", entries)
	}

	rows, err := d.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations after migration")
	}
}
