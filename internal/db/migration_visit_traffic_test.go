package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"vps-node/internal/db"
)

// Migration 0024 adds per-connection upload/download byte counters to
// visit_records and the per-host daily aggregate visit_daily_domains. Plain
// ADD COLUMN with a 0 default keeps legacy rows valid; the aggregate columns
// must support the ingest UPSERT's additive DO UPDATE.
func TestMigrationVisitRecordTraffic(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "visit-traffic.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// New columns are writable and readable with explicit names.
	if _, err := d.ExecContext(ctx,
		`INSERT INTO visit_records (user_id, node_id, server_id, dest_host, dest_port, network, client_ip, created_at, upload, download)
		 VALUES (1, 1, 1, 'example.com', 443, 'tcp', '1.2.3.4', 1000, 120, 340)`); err != nil {
		t.Fatalf("seed visit record with bytes: %v", err)
	}
	var upload, download int64
	if err := d.QueryRowContext(ctx,
		`SELECT upload, download FROM visit_records WHERE dest_host = 'example.com'`).Scan(&upload, &download); err != nil || upload != 120 || download != 340 {
		t.Fatalf("visit_records byte columns: up=%d down=%d err=%v", upload, download, err)
	}

	// The ingest UPSERT accumulates bytes additively across repeated keys.
	ingestUpsert := `INSERT INTO visit_daily_domains (day, user_id, node_id, server_id, dest_host, hits, upload, download)
		VALUES (1000, 1, 1, 1, 'example.com', 1, 120, 340)
		ON CONFLICT (day, user_id, node_id, dest_host) DO UPDATE SET
		  hits = hits + 1, upload = upload + excluded.upload, download = download + excluded.download`
	if _, err := d.ExecContext(ctx, ingestUpsert); err != nil {
		t.Fatalf("seed daily aggregate: %v", err)
	}
	if _, err := d.ExecContext(ctx, ingestUpsert); err != nil {
		t.Fatalf("replay daily aggregate: %v", err)
	}
	var hits, aggUp, aggDown int64
	if err := d.QueryRowContext(ctx,
		`SELECT hits, upload, download FROM visit_daily_domains WHERE dest_host = 'example.com'`).Scan(&hits, &aggUp, &aggDown); err != nil || hits != 2 || aggUp != 240 || aggDown != 680 {
		t.Fatalf("visit_daily_domains byte accumulation: hits=%d up=%d down=%d err=%v", hits, aggUp, aggDown, err)
	}

	// Legacy-shaped rows without byte columns default to 0.
	if _, err := d.ExecContext(ctx,
		`INSERT INTO visit_daily_domains (day, user_id, node_id, server_id, dest_host, hits)
		 VALUES (1001, 1, 1, 1, 'legacy.example.com', 1)`); err != nil {
		t.Fatalf("seed legacy-shaped row: %v", err)
	}
	var legacyUp, legacyDown int64
	if err := d.QueryRowContext(ctx,
		`SELECT upload, download FROM visit_daily_domains WHERE dest_host = 'legacy.example.com'`).Scan(&legacyUp, &legacyDown); err != nil || legacyUp != 0 || legacyDown != 0 {
		t.Fatalf("legacy rows must default to 0 bytes: up=%d down=%d err=%v", legacyUp, legacyDown, err)
	}

	// Re-running the runner must be a no-op that keeps the columns intact.
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("idempotent migrate: %v", err)
	}
	if err := d.QueryRowContext(ctx,
		`SELECT upload, download FROM visit_records WHERE dest_host = 'example.com'`).Scan(&upload, &download); err != nil || upload != 120 || download != 340 {
		t.Fatalf("byte columns lost after re-migration: up=%d down=%d err=%v", upload, download, err)
	}
}
