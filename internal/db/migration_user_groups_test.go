package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestUserGroupsMigrationUpgrade(t *testing.T) {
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
	for _, name := range []string{"permission_groups", "group_nodes", "group_custom_nodes", "user_groups",
		"group_custom_node_entries",
		"idx_group_nodes_node", "idx_group_custom_nodes_node", "idx_user_groups_group",
		"idx_group_custom_node_entries_node"} {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s missing: n=%d err=%v", name, n, err)
		}
	}

	// Cascades: deleting a user or group removes memberships.
	stmts := []string{
		`INSERT INTO users (id, uuid, username, token_hash, created_at, updated_at) VALUES (1, 'u', 'u', 'h', 1, 1)`,
		`INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (1, 'c1', 'links', X'01', 1, 1)`,
		`INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (1, 'g', 1, 1)`,
		`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (1, 1, 'abc', 1)`,
		`DELETE FROM permission_groups WHERE id = 1`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_groups`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("group delete must cascade memberships: n=%d err=%v", n, err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (1, 'dup', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO permission_groups (name, created_at, updated_at) VALUES ('dup', 1, 1)`); err == nil || !IsUniqueViolation(err) {
		t.Fatalf("group name must be unique, got %v", err)
	}
}

// Upgrading from v21 (pre-user-groups) must create the four group tables and
// indexes without touching existing rows, keep foreign keys clean, and wire
// cascades from every referenced parent (users, nodes, custom_nodes,
// permission_groups) into the new tables.
func TestUserGroupsMigrationFromV21(t *testing.T) {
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
	} {
		if err := d.applyMigration(ctx, m.version, m.name); err != nil {
			t.Fatalf("apply %s: %v", m.name, err)
		}
	}

	// Pre-0022 data: user, server, node, custom source and direct grants.
	stmts := []string{
		`INSERT INTO users (id, uuid, username, token_hash, created_at, updated_at) VALUES (1, 'u1', 'user-u1', 'h1', 1, 1)`,
		`INSERT INTO servers (id, name, created_at, updated_at) VALUES (1, 's1', 1, 1)`,
		`INSERT INTO nodes (id, server_id, name, protocol, port, created_at, updated_at) VALUES (1, 1, 'n1', 'vless', 443, 1, 1)`,
		`INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (1, 'c1', 'links', X'01', 1, 1)`,
		`INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO user_custom_nodes (user_id, custom_node_id, created_at) VALUES (1, 1, 1)`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate to 0022: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}

	var applied int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil || applied < 22 {
		t.Fatalf("expected at least 22 applied migrations, got %d err=%v", applied, err)
	}
	var hasV22 int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 22`).Scan(&hasV22); err != nil || hasV22 != 1 {
		t.Fatalf("migration 0022 not recorded: n=%d err=%v", hasV22, err)
	}
	for _, name := range []string{"permission_groups", "group_nodes", "group_custom_nodes", "user_groups",
		"group_custom_node_entries",
		"idx_group_nodes_node", "idx_group_custom_nodes_node", "idx_user_groups_group",
		"idx_group_custom_node_entries_node"} {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s missing after upgrade: n=%d err=%v", name, n, err)
		}
	}

	// Legacy rows survive the upgrade untouched.
	var legacy int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_nodes`).Scan(&legacy); err != nil || legacy != 1 {
		t.Fatalf("user_nodes must survive: n=%d err=%v", legacy, err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_custom_nodes`).Scan(&legacy); err != nil || legacy != 1 {
		t.Fatalf("user_custom_nodes must survive: n=%d err=%v", legacy, err)
	}

	// Group grants + membership + entry whitelist, then exercise every cascade
	// into the new tables.
	stmts = []string{
		`INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (1, 'g1', 1, 1)`,
		`INSERT INTO group_nodes (group_id, node_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO group_custom_nodes (group_id, custom_node_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (1, 1, 'abc', 1)`,
		`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (1, 1, 1)`,
		`DELETE FROM custom_nodes WHERE id = 1`,
		`DELETE FROM nodes WHERE id = 1`,
		`DELETE FROM users WHERE id = 1`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for _, check := range []struct {
		table string
		want  int
	}{
		{"group_custom_nodes", 0},        // custom_nodes delete cascades
		{"group_custom_node_entries", 0}, // custom_nodes delete cascades
		{"group_nodes", 0},               // nodes delete cascades
		{"user_groups", 0},               // users delete cascades
	} {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+check.table).Scan(&n); err != nil || n != check.want {
			t.Fatalf("%s cascade: n=%d want=%d err=%v", check.table, n, check.want, err)
		}
	}

	// Deleting the group itself cascades whatever child rows remain.
	if _, err := d.ExecContext(ctx,
		`INSERT INTO nodes (id, server_id, name, protocol, port, created_at, updated_at) VALUES (2, 1, 'n2', 'vless', 8443, 1, 1)`); err != nil {
		t.Fatalf("reseed node: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO group_nodes (group_id, node_id, created_at) VALUES (1, 2, 1)`); err != nil {
		t.Fatalf("reseed grant: %v", err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM permission_groups WHERE id = 1`); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_nodes`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("group delete must cascade grants: n=%d err=%v", n, err)
	}

	rows, err := d.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations after the v22 upgrade")
	}
}
