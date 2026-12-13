package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSNIDetectionMigrationUpgrade(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()

	if _, err := d.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}

	// Rebuild the database up to 0028 (pre-sni), seed a run, then upgrade.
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
		{25, "0025_group_custom_node_entries.sql"},
		{26, "0026_server_last_apply_error.sql"},
		{27, "0027_user_traffic_reset.sql"},
		{28, "0028_group_traffic_template.sql"},
	} {
		if err := d.applyMigration(ctx, m.version, m.name); err != nil {
			t.Fatalf("apply %s: %v", m.name, err)
		}
	}

	if _, err := d.ExecContext(ctx, `INSERT INTO admins (id, username, password_hash, created_at, updated_at) VALUES (1, 'admin', 'h', 1, 1)`); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO servers (id, name, created_at, updated_at) VALUES (1, 's1', 1, 1)`); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO detection_runs (server_id, type, params_json, state, requested_at) VALUES (1, 'ip', '{"source":"ip-api.com"}', 'completed', 100)`); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate to 0029: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate must be idempotent: %v", err)
	}

	var name string
	if err := d.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'sni_detection_results'`).Scan(&name); err != nil {
		t.Fatalf("sni_detection_results missing: %v", err)
	}

	// The detection_runs rebuild must preserve existing rows.
	var state string
	if err := d.QueryRowContext(ctx, `SELECT state FROM detection_runs WHERE id = 1`).Scan(&state); err != nil || state != "completed" {
		t.Fatalf("seeded run must survive the rebuild: %v %v", state, err)
	}

	// The widened type CHECK accepts sni runs and still rejects junk.
	if _, err := d.ExecContext(ctx, `INSERT INTO detection_runs (server_id, type, state, requested_at) VALUES (1, 'sni', 'pending', 200)`); err != nil {
		t.Fatalf("sni run must pass the widened CHECK: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO detection_runs (server_id, type, state, requested_at) VALUES (1, 'trojan', 'pending', 300)`); err == nil {
		t.Fatal("unknown run type must violate the CHECK")
	}

	// Snapshot table shape: status CHECK + (server_id, host) primary key.
	if _, err := d.ExecContext(ctx, `INSERT INTO sni_detection_results (server_id, host, status, detected_at) VALUES (1, 'www.kernel.org', 'ok', 200)`); err != nil {
		t.Fatalf("insert sni snapshot: %v", err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO sni_detection_results (server_id, host, status, detected_at) VALUES (1, 'www.kernel.org', 'warn', 300)`); err == nil {
		t.Fatal("(server_id, host) must be the snapshot primary key")
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO sni_detection_results (server_id, host, status, detected_at) VALUES (1, 'x.example.com', 'maybe', 300)`); err == nil {
		t.Fatal("unknown snapshot status must violate the CHECK")
	}

	// Deleting the server cascades runs and snapshots.
	if _, err := d.ExecContext(ctx, `DELETE FROM servers WHERE id = 1`); err != nil {
		t.Fatalf("delete server: %v", err)
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM detection_runs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("runs must cascade with the server: n=%d err=%v", n, err)
	}
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sni_detection_results`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("sni snapshots must cascade with the server: n=%d err=%v", n, err)
	}
}
