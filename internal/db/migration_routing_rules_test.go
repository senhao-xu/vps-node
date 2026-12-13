package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestRoutingRulesMigrationSchema covers 0033: the ruleset tables exist, the
// per-node chain columns are gone, child rows survive the nodes rebuild, and
// a second Migrate pass is a no-op.
func TestRoutingRulesMigrationSchema(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if _, err := d.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := applyMigrationsThrough(ctx, d, 32); err != nil {
		t.Fatal(err)
	}

	seeds := []string{
		`INSERT INTO servers (id, name, created_at, updated_at) VALUES (1, 'srv', 1, 1)`,
		`INSERT INTO servers (id, name, created_at, updated_at) VALUES (2, 'exit-srv', 1, 1)`,
		`INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (1, 'custom', 'links', X'03', 1, 1)`,
		`INSERT INTO warp_accounts (id, name, created_at, updated_at) VALUES (1, 'warp', 1, 1)`,
		// Node 2 is the chain exit; node 1 carries every legacy exit field.
		`INSERT INTO nodes (id, server_id, name, protocol, port, created_at, updated_at) VALUES (2, 2, 'exit', 'socks', 1080, 1, 1)`,
		`INSERT INTO nodes (id, server_id, name, protocol, port, chain_node_id, chain_custom_node_id, chain_custom_entry_key, chain_warp_account_id, created_at, updated_at)
		 VALUES (1, 1, 'entry', 'http', 8080, 2, 1, 'abc', 1, 1, 1)`,
		// Child rows referencing nodes must survive the rebuild.
		`INSERT INTO users (id, uuid, username, token_hash, created_at, updated_at) VALUES (1, 'uuid', 'user', 'hash', 1, 1)`,
		`INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO online_devices (user_id, node_id, server_id, ip, online, last_seen_at, created_at) VALUES (1, 1, 1, 'client', 2, 1, 1)`,
		`INSERT INTO permission_groups (id, name, created_at, updated_at) VALUES (1, 'grp', 1, 1)`,
		`INSERT INTO group_nodes (group_id, node_id, created_at) VALUES (1, 1, 1)`,
		`INSERT INTO traffic_records (user_id, node_id, server_id, u, d, created_at) VALUES (1, 1, 1, 5, 6, 86401)`,
	}
	for _, seed := range seeds {
		if _, err := d.ExecContext(ctx, seed); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// New tables exist with the expected shapes.
	var defaultRaw string
	if err := d.QueryRowContext(ctx,
		`SELECT default_exit FROM routing_rulesets WHERE id = 1`).Scan(&defaultRaw); err == nil {
		t.Fatalf("unexpected ruleset row: %v", defaultRaw)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO routing_rulesets (id, name, enabled, position, default_exit, rules, created_at, updated_at)
		 VALUES (1, 'rs', 1, 0, '{"type":"managed","node_id":2}', '[{"exit":{"type":"direct"},"domains_suffix":["example.com"]}]', 1, 1)`); err != nil {
		t.Fatalf("insert ruleset: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO routing_ruleset_nodes (ruleset_id, node_id, created_at) VALUES (1, 1, 1)`); err != nil {
		t.Fatalf("insert binding: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO routing_ruleset_exits (ruleset_id, rule_index, exit_type, node_id, custom_node_id, entry_key)
		 VALUES (1, -1, 'managed', 2, NULL, ''), (1, 0, 'custom', NULL, 1, 'abc')`); err != nil {
		t.Fatalf("insert exits: %v", err)
	}
	var (
		nodeID, customNodeID sql.NullInt64
		ruleIndex            int64
		exitType, entryKey   string
	)
	if err := d.QueryRowContext(ctx,
		`SELECT node_id, custom_node_id, entry_key, exit_type FROM routing_ruleset_exits WHERE ruleset_id = 1 AND rule_index = 0`).Scan(&nodeID, &customNodeID, &entryKey, &exitType); err != nil {
		t.Fatalf("read exit row: %v", err)
	}
	if nodeID.Valid || !customNodeID.Valid || customNodeID.Int64 != 1 || entryKey != "abc" || exitType != "custom" {
		t.Fatalf("unexpected exit row: node=%v custom=%v key=%q type=%q", nodeID, customNodeID, entryKey, exitType)
	}
	if err := d.QueryRowContext(ctx,
		`SELECT rule_index FROM routing_ruleset_exits WHERE ruleset_id = 1 AND rule_index = -1`).Scan(&ruleIndex); err != nil {
		t.Fatalf("read default exit row: %v", err)
	}

	// warp_accounts.server_id exists and the partial unique index enforces one
	// account per server.
	if _, err := d.ExecContext(ctx, `UPDATE warp_accounts SET server_id = 1 WHERE id = 1`); err != nil {
		t.Fatalf("bind warp account to server: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO warp_accounts (id, name, server_id, created_at, updated_at) VALUES (2, 'warp2', 1, 1, 1)`); err == nil {
		t.Fatal("expected unique violation: two accounts bound to one server")
	}

	// Chain columns are gone; node data survived the rebuild.
	columns := map[string]bool{}
	colRows, err := d.QueryContext(ctx, `SELECT name FROM pragma_table_info('nodes')`)
	if err != nil {
		t.Fatal(err)
	}
	for colRows.Next() {
		var name string
		if err := colRows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	colRows.Close()
	for _, gone := range []string{"chain_node_id", "chain_custom_node_id", "chain_custom_entry_key", "chain_warp_account_id"} {
		if columns[gone] {
			t.Fatalf("nodes.%s should have been dropped", gone)
		}
	}
	for _, want := range []string{"id", "server_id", "address", "name", "protocol", "port", "protocol_settings", "rate", "tags", "secret_enc", "status", "created_at", "updated_at", "ipv6_enabled", "ipv6_address"} {
		if !columns[want] {
			t.Fatalf("nodes.%s missing after rebuild", want)
		}
	}
	var name string
	if err := d.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id = 1`).Scan(&name); err != nil || name != "entry" {
		t.Fatalf("node row lost in rebuild: %q %v", name, err)
	}
	var count int
	for _, table := range []string{"user_nodes", "online_devices", "group_nodes"} {
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("child table %s rows=%d: %v", table, count, err)
		}
	}

	// Recreated indexes and sequence continuity.
	for _, index := range []string{"idx_nodes_server", "idx_nodes_port_active", "idx_routing_ruleset_nodes_node", "idx_routing_ruleset_exits_node", "idx_routing_ruleset_exits_custom", "idx_warp_accounts_server"} {
		if err := d.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Fatalf("index %s: %v", index, err)
		}
	}
	// AUTOINCREMENT continues past historical ids (traffic_records hold node 1).
	res, err := d.ExecContext(ctx,
		`INSERT INTO nodes (server_id, name, protocol, port, created_at, updated_at) VALUES (1, 'new', 'http', 8082, 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil || id <= 2 {
		t.Fatalf("nodes id=%d must exceed historical max 2: %v", id, err)
	}

	// FK integrity: dropping the referenced exit node is blocked, and the
	// whole schema passes foreign_key_check.
	if _, err := d.ExecContext(ctx, `DELETE FROM nodes WHERE id = 2`); err == nil {
		t.Fatal("expected FK violation deleting an exit-referenced node")
	}
	assertFKClean(t, d)

	// A repeat Migrate is a no-op.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("repeat migrate: %v", err)
	}
	assertFKClean(t, d)
}

func applyMigrationsThrough(ctx context.Context, d *DB, version int64) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		v, err := migrationVersion(entry.Name())
		if err != nil {
			return err
		}
		if v <= version {
			if err := d.applyMigration(ctx, v, entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

func assertFKClean(t *testing.T, d *DB) {
	t.Helper()
	rows, err := d.QueryContext(context.Background(), `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported a violation")
	}
}
