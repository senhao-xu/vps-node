package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCustomNodeAutoRefreshMigrationUpgrade(t *testing.T) {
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
	} {
		if err := d.applyMigration(ctx, m.version, m.name); err != nil {
			t.Fatalf("apply %s: %v", m.name, err)
		}
	}

	if _, err := d.ExecContext(ctx, `INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (1, 'legacy-sub', 'subscription', X'01', 1, 1)`); err != nil {
		t.Fatalf("seed custom node: %v", err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate to 0021: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}

	var enabled, interval int
	if err := d.QueryRowContext(ctx, `SELECT auto_refresh_enabled, auto_refresh_interval_minutes FROM custom_nodes WHERE id = 1`).Scan(&enabled, &interval); err != nil {
		t.Fatalf("read legacy auto refresh columns: %v", err)
	}
	if enabled != 0 || interval != 360 {
		t.Fatalf("existing row must default to (0, 360), got (%d, %d)", enabled, interval)
	}

	if _, err := d.ExecContext(ctx, `INSERT INTO custom_nodes (id, name, source_type, content_enc, created_at, updated_at) VALUES (2, 'fresh-sub', 'subscription', X'02', 1, 1)`); err != nil {
		t.Fatalf("insert fresh node: %v", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT auto_refresh_enabled, auto_refresh_interval_minutes FROM custom_nodes WHERE id = 2`).Scan(&enabled, &interval); err != nil {
		t.Fatalf("read fresh auto refresh columns: %v", err)
	}
	if enabled != 0 || interval != 360 {
		t.Fatalf("new row must default to (0, 360), got (%d, %d)", enabled, interval)
	}

	rows, err := d.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations")
	}
}
