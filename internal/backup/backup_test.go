package backup

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
)

const testPassword = "snapshot password"

func testDatabase(test *testing.T) *sql.DB {
	test.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { database.Close() })
	if err := database.Migrate(test.Context()); err != nil {
		test.Fatal(err)
	}
	return database.DB
}

func execute(test *testing.T, database *sql.DB, query string, args ...any) {
	test.Helper()
	if _, err := database.Exec(query, args...); err != nil {
		test.Fatal(err)
	}
}

func assertQuery(test *testing.T, database *sql.DB, query string, expected any) {
	test.Helper()
	var value any
	if err := database.QueryRow(query).Scan(&value); err != nil {
		test.Fatal(err)
	}
	if value != expected {
		test.Errorf("query %q: got %v, expected %v", query, value, expected)
	}
}

func mustExport(test *testing.T, database *sql.DB, key []byte) []byte {
	test.Helper()
	identity, err := LoadIdentity(test.Context(), database, key)
	if err != nil {
		test.Fatal(err)
	}
	var output bytes.Buffer
	if err := Export(test.Context(), database, key, identity, "current", testPassword, &output); err != nil {
		test.Fatal(err)
	}
	return output.Bytes()
}

func TestSnapshotTableCoverage(test *testing.T) {
	database := testDatabase(test)
	rows, err := database.Query(`SELECT name,sql FROM sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*'`)
	if err != nil {
		test.Fatal(err)
	}
	defer rows.Close()
	excluded := []string{"admins", "admin_sessions", "schema_migrations", "online_devices", "server_samples", "node_tests", "tls_certificates", "node_health", "health_samples", "subscription_access"}
	for rows.Next() {
		var name, statement string
		if err := rows.Scan(&name, &statement); err != nil {
			test.Fatal(err)
		}
		if slices.Contains(tableOrder, name) == slices.Contains(excluded, name) {
			test.Errorf("missing or conflicting backup policy for %s", name)
		}
		if slices.Contains(sequencedTables, name) != strings.Contains(statement, "AUTOINCREMENT") {
			test.Errorf("wrong sequence policy for %s", name)
		}
	}
	if err := rows.Err(); err != nil {
		test.Fatal(err)
	}
}

func TestSnapshotRoundTripAndReExport(test *testing.T) {
	ctx := test.Context()
	source := testDatabase(test)
	initialKey := bytes.Repeat([]byte{11}, 32)
	execute(test, source, `
		INSERT INTO users(id,uuid,username,token_hash,u,d,created_at,updated_at,online_count) VALUES(1,'uid','account','hash',9007199254740993,27,100,101,3);
		INSERT INTO servers(id,name,created_at,updated_at,last_seen_at) VALUES(1,'Paris',1,2,3);
		INSERT INTO server_revisions(server_id,revision,updated_at) VALUES(1,4,1);
		INSERT INTO traffic_records(user_id,node_id,server_id,u,d,created_at) VALUES(1,2,1,4,5,86401),(1,3,7,2,3,86402);
		UPDATE servers SET traffic_used_bytes=791;
		UPDATE server_traffic_daily SET u=135,d=174 WHERE server_id=1;
		INSERT INTO settings VALUES('app_key','not-portable',1),('subscribe_path','test-subscription',2),('hy2_backend.1','manual',2);
		INSERT INTO detection_runs(server_id,type,requested_at,state) VALUES(1,'ip',1,'completed'),(1,'ip',2,'pending');
		INSERT INTO routing_rulesets(name,created_at,updated_at,rules) VALUES('demo',1,2,'[{"exit":{"type":"reject"},"ip_is_private":true}]');
		INSERT INTO routing_ruleset_exits(ruleset_id,rule_index,exit_type) VALUES(1,-1,'direct');
		UPDATE sqlite_sequence SET seq=180 WHERE name='servers'`)
	secret, err := secrets.Encrypt(initialKey, []byte("agent-token"))
	if err != nil {
		test.Fatal(err)
	}
	execute(test, source, `INSERT INTO agents(id,server_id,key_hash,created_at,updated_at,key_enc) VALUES(1,1,?,1,1,?)`, adminauth.HashToken("agent-token"), secret)
	execute(test, source, `INSERT INTO traffic_batches VALUES(1,42,100,5)`)
	archive := mustExport(test, source, initialKey)
	info, err := Preview(ctx, bytes.NewReader(archive), testPassword)
	if err != nil || info.Counts["detection_runs"] != 1 || info.Counts["traffic_records"] != 2 || info.Counts["settings"] != 2 || info.PanelVersion != "current" {
		test.Fatalf("preview: %+v %v", info, err)
	}
	previousRevision := int64(18)
	var previousGeneration string
	for iteration := 0; iteration < 2; iteration++ {
		destination := testDatabase(test)
		key := bytes.Repeat([]byte{byte(21 + iteration)}, 32)
		execute(test, destination, `INSERT INTO settings VALUES('app_key','target',1),('setup_completed','true',1),('subscribe_name','stale',2),('hy2_backend.1','iptables',2);
			INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'old',1,1);
			INSERT INTO settings VALUES('local.public_status','true',1);
			INSERT INTO server_samples(server_id,at,connected_at,instance,cpu,memory,disk) VALUES(1,2,2,'old',0,0,0);
			INSERT INTO nodes(id,server_id,name,protocol,port,created_at,updated_at) VALUES(1,1,'old','http',443,1,1);
			INSERT INTO node_tests(node_id,interval_hours) VALUES(1,24);
			INSERT INTO server_revisions(server_id,revision,updated_at) VALUES(1,18,1);`)
		identity, err := Restore(ctx, destination, key, bytes.NewReader(archive), testPassword)
		if err != nil || !bytes.Equal(identity, initialKey) {
			test.Fatalf("restore %d: %v", iteration, err)
		}
		if _, err := LoadIdentity(ctx, destination, initialKey); !errors.Is(err, secrets.ErrCiphertext) {
			test.Fatalf("wrong storage key accepted: %v", err)
		}
		assertQuery(test, destination, `SELECT COUNT(*) FROM settings WHERE key='local.public_status'`, int64(0))
		assertQuery(test, destination, `SELECT COUNT(*) FROM server_samples`, int64(0))
		assertQuery(test, destination, `SELECT COUNT(*) FROM node_tests`, int64(0))
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='app_key'`, "target")
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='subscribe_path'`, "test-subscription")
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='hy2_backend.1'`, "manual")
		assertQuery(test, destination, `SELECT COUNT(*) FROM settings WHERE key='subscribe_name'`, int64(0))
		assertQuery(test, destination, `SELECT u FROM users`, int64(9007199254740993))
		assertQuery(test, destination, `SELECT online_count FROM users`, int64(0))
		assertQuery(test, destination, `SELECT last_seen_at FROM servers`, nil)
		assertQuery(test, destination, `SELECT traffic_used_bytes FROM servers`, int64(791))
		assertQuery(test, destination, `SELECT u+d FROM server_traffic_daily WHERE server_id=1`, int64(309))
		assertQuery(test, destination, `SELECT COUNT(*) FROM traffic_records`, int64(2))
		assertQuery(test, destination, `SELECT seq FROM traffic_batches`, int64(42))
		assertQuery(test, destination, `SELECT seq FROM sqlite_sequence WHERE name='servers'`, int64(180))
		assertQuery(test, destination, `SELECT seq FROM sqlite_sequence WHERE name='nodes'`, int64(3))
		var revision int64
		if err := destination.QueryRow(`SELECT revision FROM server_revisions`).Scan(&revision); err != nil || revision <= previousRevision {
			test.Fatalf("restored revision %d must exceed %d: %v", revision, previousRevision, err)
		}
		generation, err := repo.New(destination).GetSetting(ctx, ConfigGenerationSetting)
		if err != nil || generation == "" || generation == previousGeneration {
			test.Fatalf("restore must create a fresh generation: %v", err)
		}
		previousRevision, previousGeneration = revision, generation
		if iteration == 0 {
			archive = mustExport(test, destination, key)
		}
	}
}

func TestRestoreDetachesLocalCertificates(t *testing.T) {
	source, destination := testDatabase(t), testDatabase(t)
	sourceKey := bytes.Repeat([]byte{11}, 32)
	targetKey := bytes.Repeat([]byte{22}, 32)
	secret := []byte(`{"certificate":"source-cert","private_key":"source-key"}`)
	encrypted, err := secrets.Encrypt(sourceKey, secret)
	if err != nil {
		t.Fatal(err)
	}
	execute(t, source, `INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'source',1,1)`)
	execute(t, source, `INSERT INTO nodes(server_id,name,protocol,port,protocol_settings,secret_enc,created_at,updated_at)
		VALUES(1,'tls','anytls',443,'{"cert_id":1,"tls":{"server_name":"example.com"}}',?,1,1)`, encrypted)
	execute(t, destination, `INSERT INTO tls_certificates(id,name,cert_enc,key_enc,created_at,updated_at)
		VALUES(1,'unrelated',x'01',x'02',1,1)`)
	archive := mustExport(t, source, sourceKey)
	if _, err := Restore(t.Context(), destination, targetKey, bytes.NewReader(archive), testPassword); err != nil {
		t.Fatal(err)
	}
	assertQuery(t, destination, `SELECT name FROM tls_certificates WHERE id=1`, "unrelated")
	assertQuery(t, destination, `SELECT json_type(protocol_settings,'$.cert_id') FROM nodes`, nil)
	assertQuery(t, destination, `SELECT json_extract(protocol_settings,'$.tls.server_name') FROM nodes`, "example.com")
	var restored []byte
	if err := destination.QueryRow("SELECT secret_enc FROM nodes").Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if plain, err := secrets.Decrypt(targetKey, restored); err != nil || !bytes.Equal(plain, secret) {
		t.Fatalf("node TLS material did not survive restore: %v", err)
	}
}

func TestSnapshotFailureRollback(test *testing.T) {
	ctx := test.Context()
	key := bytes.Repeat([]byte{11}, 32)
	source := testDatabase(test)
	execute(test, source, `INSERT INTO settings VALUES('subscribe_name',?,1)`, strings.Repeat("abc123", 15000))
	archive := mustExport(test, source, key)
	destination := testDatabase(test)
	execute(test, destination, `INSERT INTO settings VALUES('subscribe_name','target',1)`)
	for _, input := range [][]byte{archive[:len(archive)-1], append(bytes.Clone(archive), 'x')} {
		if _, err := Restore(ctx, destination, key, bytes.NewReader(input), testPassword); err == nil {
			test.Fatal("damaged archive accepted")
		}
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='subscribe_name'`, "target")
	}
	if _, err := Preview(ctx, bytes.NewReader(archive), "other"); !errors.Is(err, ErrInvalid) {
		test.Fatalf("wrong password: %v", err)
	}
	execute(test, destination, `CREATE TRIGGER fail_insert BEFORE INSERT ON settings BEGIN SELECT RAISE(ABORT,'reject'); END`)
	if _, err := Restore(ctx, destination, key, bytes.NewReader(archive), testPassword); err == nil {
		test.Fatal("expected injected write failure")
	}
	assertQuery(test, destination, `SELECT value FROM settings WHERE key='subscribe_name'`, "target")
}

func TestSnapshotDataValidation(test *testing.T) {
	ctx := test.Context()
	database := testDatabase(test)
	key := bytes.Repeat([]byte{11}, 32)
	secret, err := secrets.Encrypt(key, []byte("secret"))
	if err != nil {
		test.Fatal(err)
	}
	execute(test, database, `INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'test',1,1)`)
	execute(test, database, `INSERT INTO agents(server_id,key_hash,key_enc,created_at,updated_at) VALUES(1,'wrong',?,1,1)`, secret)
	if err := Export(ctx, database, key, key, "test", testPassword, io.Discard); !errors.Is(err, ErrInvalid) {
		test.Fatalf("expected hash mismatch, got %v", err)
	}
	execute(test, database, `DELETE FROM agents; INSERT INTO routing_rulesets(name,created_at,updated_at) VALUES('broken',1,1)`)
	if err := Export(ctx, database, key, key, "test", testPassword, io.Discard); !errors.Is(err, ErrInvalid) {
		test.Fatalf("expected missing projection to fail export, got %v", err)
	}
	execute(test, database, `DELETE FROM routing_rulesets; UPDATE sqlite_sequence SET seq=-1 WHERE name='servers'`)
	if err := Export(ctx, database, key, key, "test", testPassword, io.Discard); !errors.Is(err, ErrInvalid) {
		test.Fatalf("expected invalid sequence to fail export, got %v", err)
	}
	limited := boundedWriter{output: io.Discard, remaining: 7}
	if _, err := limited.Write(make([]byte, 8)); !errors.Is(err, ErrTooLarge) {
		test.Fatal("size limit not enforced")
	}
}

func TestSnapshotRejectsVersionMismatch(test *testing.T) {
	key := bytes.Repeat([]byte{11}, 32)
	archive := mustExport(test, testDatabase(test), key)
	identity, err := age.NewScryptIdentity(testPassword)
	if err != nil {
		test.Fatal(err)
	}
	input, err := age.Decrypt(bytes.NewReader(archive), identity)
	if err != nil {
		test.Fatal(err)
	}
	gzIn, err := gzip.NewReader(input)
	if err != nil {
		test.Fatal(err)
	}
	raw, err := io.ReadAll(gzIn)
	if err != nil {
		test.Fatal(err)
	}
	if err := gzIn.Close(); err != nil {
		test.Fatal(err)
	}
	firstLine, body, found := bytes.Cut(raw, []byte("\n"))
	if !found || len(body) == 0 {
		test.Fatal("missing snapshot body")
	}
	recipient, err := age.NewScryptRecipient(testPassword)
	if err != nil {
		test.Fatal(err)
	}
	recipient.SetWorkFactor(workFactor)

	for _, version := range []struct {
		name   string
		format int
		schema int
	}{
		{"older schema", formatVersion, db.SchemaVersion - 1},
		{"newer schema", formatVersion, db.SchemaVersion + 1},
		{"newer format", formatVersion + 1, db.SchemaVersion},
	} {
		test.Run(version.name, func(test *testing.T) {
			var manifest header
			if err := json.Unmarshal(firstLine, &manifest); err != nil {
				test.Fatal(err)
			}
			manifest.FormatVersion = version.format
			manifest.SchemaVersion = version.schema
			var modified bytes.Buffer
			stream, err := age.Encrypt(&modified, recipient)
			if err != nil {
				test.Fatal(err)
			}
			gzOut := gzip.NewWriter(stream)
			if err := json.NewEncoder(gzOut).Encode(manifest); err != nil {
				test.Fatal(err)
			}
			if _, err := gzOut.Write(body); err != nil {
				test.Fatal(err)
			}
			if err := gzOut.Close(); err != nil {
				test.Fatal(err)
			}
			if err := stream.Close(); err != nil {
				test.Fatal(err)
			}

			ctx := test.Context()
			_, err = Preview(ctx, bytes.NewReader(modified.Bytes()), testPassword)
			var incompatible *IncompatibleVersionError
			if !errors.Is(err, ErrInvalid) || !errors.As(err, &incompatible) ||
				incompatible.FormatVersion != version.format || incompatible.SchemaVersion != version.schema ||
				incompatible.ExpectedFormat != formatVersion || incompatible.ExpectedSchema != db.SchemaVersion {
				test.Errorf("preview: expected IncompatibleVersionError(format=%d schema=%d), got %v", version.format, version.schema, err)
			}
			destination := testDatabase(test)
			execute(test, destination, `INSERT INTO settings VALUES('subscribe_name','target',1)`)
			if _, err := Restore(ctx, destination, key, &modified, testPassword); !errors.Is(err, ErrInvalid) || !errors.As(err, &incompatible) {
				test.Errorf("restore: expected IncompatibleVersionError, got %v", err)
			}
			assertQuery(test, destination, `SELECT value FROM settings WHERE key='subscribe_name'`, "target")
		})
	}
}

func TestSnapshotCompressionAndLegacyV1Read(test *testing.T) {
	ctx := test.Context()
	key := bytes.Repeat([]byte{33}, 32)
	source := testDatabase(test)
	execute(test, source, `INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'Tokyo',1,2)`)
	execute(test, source, `INSERT INTO users(id,uuid,username,token_hash,created_at,updated_at) VALUES(1,'u1','alice','h1',1,2)`)
	for i := 0; i < 400; i++ {
		execute(test, source, `INSERT INTO visit_records(user_id,node_id,server_id,dest_host,dest_port,network,client_ip,created_at,upload,download) VALUES(1,1,1,'example.com',443,'tcp','203.0.113.10',?,1024,4096)`, 1700000000+i)
	}
	archive := mustExport(test, source, key)
	info, err := Preview(ctx, bytes.NewReader(archive), testPassword)
	if err != nil || info.FormatVersion != formatVersion || info.Counts["visit_records"] != 400 {
		test.Fatalf("v2 preview: %+v %v", info, err)
	}

	// Decrypt + gunzip to measure uncompressed size and build an equivalent v1 snapshot.
	identity, err := age.NewScryptIdentity(testPassword)
	if err != nil {
		test.Fatal(err)
	}
	decrypted, err := age.Decrypt(bytes.NewReader(archive), identity)
	if err != nil {
		test.Fatal(err)
	}
	gz, err := gzip.NewReader(decrypted)
	if err != nil {
		test.Fatal(err)
	}
	plain, err := io.ReadAll(gz)
	if err != nil {
		test.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		test.Fatal(err)
	}
	if len(archive) >= len(plain)/3 {
		test.Fatalf("expected gzip compression to shrink backup significantly: archive=%d plain=%d", len(archive), len(plain))
	}

	// Rewrite manifest to format_version=1 (uncompressed) and verify backward-compatible restore.
	firstLine, body, found := bytes.Cut(plain, []byte("\n"))
	if !found {
		test.Fatal("missing header")
	}
	var manifest header
	if err := json.Unmarshal(firstLine, &manifest); err != nil {
		test.Fatal(err)
	}
	manifest.FormatVersion = legacyFormat
	recipient, err := age.NewScryptRecipient(testPassword)
	if err != nil {
		test.Fatal(err)
	}
	recipient.SetWorkFactor(workFactor)
	var v1Archive bytes.Buffer
	stream, err := age.Encrypt(&v1Archive, recipient)
	if err != nil {
		test.Fatal(err)
	}
	if err := json.NewEncoder(stream).Encode(manifest); err != nil {
		test.Fatal(err)
	}
	if _, err := stream.Write(body); err != nil {
		test.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		test.Fatal(err)
	}

	v1Info, err := Preview(ctx, bytes.NewReader(v1Archive.Bytes()), testPassword)
	if err != nil || v1Info.FormatVersion != legacyFormat || v1Info.Counts["visit_records"] != 400 {
		test.Fatalf("v1 preview: %+v %v", v1Info, err)
	}
	destination := testDatabase(test)
	if _, err := Restore(ctx, destination, key, bytes.NewReader(v1Archive.Bytes()), testPassword); err != nil {
		test.Fatalf("v1 restore: %v", err)
	}
	assertQuery(test, destination, `SELECT COUNT(*) FROM visit_records`, int64(400))
}

func TestSnapshotExportWithoutHistory(test *testing.T) {
	ctx := test.Context()
	key := bytes.Repeat([]byte{44}, 32)
	source := testDatabase(test)
	execute(test, source, `
		INSERT INTO users(id,uuid,username,token_hash,u,d,created_at,updated_at) VALUES(1,'u1','alice','h1',500,800,1,2);
		INSERT INTO servers(id,name,traffic_used_bytes,created_at,updated_at) VALUES(1,'Tokyo',1300,1,2);
		INSERT INTO traffic_records(user_id,node_id,server_id,u,d,created_at) VALUES(1,1,1,10,20,86401);
		INSERT INTO visit_records(user_id,node_id,server_id,dest_host,dest_port,created_at) VALUES(1,1,1,'example.com',443,86401);
		INSERT INTO visit_daily_domains(day,user_id,node_id,server_id,dest_host,hits) VALUES(86400,1,1,1,'example.com',3);
		INSERT INTO detection_runs(server_id,type,requested_at,state) VALUES(1,'ip',1,'completed');
		INSERT INTO ip_detection_results(server_id,source,ip_version,detected_at) VALUES(1,'src','v4',1);`)
	execute(test, source, `INSERT INTO servers(id,name,traffic_reset_day,created_at,updated_at) VALUES(2,'Oslo',31,1,2)`)
	now := time.Now().UTC()
	for id, day := range map[int64]int{1: 1, 2: 31} {
		start := repo.ServerCycleStart(now, day).Unix()
		execute(test, source, `INSERT INTO server_traffic_daily(server_id,day,u,d) VALUES(?,?,70,80),(?,?,10,20)`,
			id, start-86400, id, start)
	}
	var output bytes.Buffer
	if err := ExportWithOptions(ctx, source, key, key, "current", testPassword, &output, ExportOptions{IncludeHistory: false}); err != nil {
		test.Fatalf("export without history: %v", err)
	}
	info, err := Preview(ctx, bytes.NewReader(output.Bytes()), testPassword)
	if err != nil {
		test.Fatalf("preview: %v", err)
	}
	if info.Counts["users"] != 1 || info.Counts["servers"] != 2 || info.Counts["server_traffic_daily"] != 2 {
		test.Fatalf("core counts lost: %+v", info.Counts)
	}
	for _, table := range historyTables {
		if info.Counts[table] != 0 {
			test.Fatalf("expected history table %s to be empty, got %d", table, info.Counts[table])
		}
	}
	destination := testDatabase(test)
	if _, err := Restore(ctx, destination, key, bytes.NewReader(output.Bytes()), testPassword); err != nil {
		test.Fatalf("restore without history: %v", err)
	}
	assertQuery(test, destination, `SELECT u+d FROM users WHERE id=1`, int64(1300))
	r := repo.New(destination)
	for _, id := range []int64{1, 2} {
		server, err := r.GetServer(ctx, id)
		if err != nil {
			test.Fatal(err)
		}
		up, down, used, err := r.ServerMonthlyUsage(ctx, server, now)
		if err != nil || up != 10 || down != 20 || used != 20 {
			test.Fatalf("server %d usage: %d/%d used=%d err=%v", id, up, down, used, err)
		}
	}
	assertQuery(test, destination, `SELECT COUNT(*) FROM traffic_records`, int64(0))
	assertQuery(test, destination, `SELECT COUNT(*) FROM visit_records`, int64(0))
	assertQuery(test, destination, `SELECT COUNT(*) FROM detection_runs`, int64(0))
}

func TestSnapshotOpenSinglePassRestore(test *testing.T) {
	ctx := test.Context()
	key := bytes.Repeat([]byte{55}, 32)
	source := testDatabase(test)
	execute(test, source, `INSERT INTO users(id,uuid,username,token_hash,created_at,updated_at) VALUES(1,'u1','alice','h1',1,2)`)
	archive := mustExport(test, source, key)

	if _, err := Open(ctx, bytes.NewReader(archive), "wrong-password"); !errors.Is(err, ErrInvalid) {
		test.Fatalf("expected ErrInvalid on wrong password, got %v", err)
	}
	snapshot, err := Open(ctx, bytes.NewReader(archive), testPassword)
	if err != nil {
		test.Fatalf("open snapshot: %v", err)
	}
	defer snapshot.Close()

	destination := testDatabase(test)
	if _, err := snapshot.Restore(ctx, destination, key); err != nil {
		test.Fatalf("single-pass restore: %v", err)
	}
	assertQuery(test, destination, `SELECT username FROM users WHERE id=1`, "alice")

	// A consumed snapshot cannot be restored twice.
	if _, err := snapshot.Restore(ctx, destination, key); !errors.Is(err, ErrInvalid) {
		test.Fatalf("expected ErrInvalid on second restore of consumed snapshot, got %v", err)
	}
}
