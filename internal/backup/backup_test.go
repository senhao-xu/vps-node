package backup

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"filippo.io/age"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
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
	excluded := []string{"admins", "admin_sessions", "schema_migrations", "online_devices"}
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
		INSERT INTO settings VALUES('app_key','not-portable',1),('subscribe_path','test-subscription',2);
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
	if err != nil || info.Counts["detection_runs"] != 1 || info.Counts["traffic_records"] != 2 || info.Counts["settings"] != 1 || info.PanelVersion != "current" {
		test.Fatalf("preview: %+v %v", info, err)
	}
	for iteration := 0; iteration < 2; iteration++ {
		destination := testDatabase(test)
		key := bytes.Repeat([]byte{byte(21 + iteration)}, 32)
		execute(test, destination, `INSERT INTO settings VALUES('app_key','target',1),('setup_completed','true',1),('subscribe_name','stale',2);
			INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'old',1,1);
			INSERT INTO server_revisions(server_id,revision,updated_at) VALUES(1,18,1);`)
		identity, err := Restore(ctx, destination, key, bytes.NewReader(archive), testPassword)
		if err != nil || !bytes.Equal(identity, initialKey) {
			test.Fatalf("restore %d: %v", iteration, err)
		}
		if _, err := LoadIdentity(ctx, destination, initialKey); !errors.Is(err, secrets.ErrCiphertext) {
			test.Fatalf("wrong storage key accepted: %v", err)
		}
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='app_key'`, "target")
		assertQuery(test, destination, `SELECT value FROM settings WHERE key='subscribe_path'`, "test-subscription")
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
		assertQuery(test, destination, `SELECT revision FROM server_revisions`, int64(19+iteration))
		if iteration == 0 {
			archive = mustExport(test, destination, key)
		}
	}
}

func TestRestoreSchema33Backup(t *testing.T) {
	// Build a genuine schema-0033 database: its manifest and rows come from the
	// 0033 catalog, so restore exercises the real upgrade-incompatible path
	// rather than a 0034 export with a relabelled version number.
	source, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { source.Close() })
	baseline, err := os.ReadFile("../db/migrations/0033_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	sourceDB := source.DB
	if _, err := sourceDB.Exec(string(baseline)); err != nil {
		t.Fatal(err)
	}
	if _, err := sourceDB.Exec(`INSERT INTO schema_migrations VALUES (33, unixepoch())`); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{11}, 32)
	execute(t, sourceDB, `INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'old',1,1);
 INSERT INTO nodes(server_id,name,protocol,port,created_at,updated_at) VALUES(1,'entry','vless',443,1,1);
 INSERT INTO users(id,uuid,username,token_hash,created_at,updated_at) VALUES(1,'uid','account','hash',1,1);
 INSERT INTO user_nodes VALUES(1,1,1)`)
	archive := mustExport(t, sourceDB, key)
	identity, err := age.NewScryptIdentity(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	input, err := age.Decrypt(bytes.NewReader(archive), identity)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(input)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte(`"schema_version":34`), []byte(`"schema_version":33`), 1)
	if !bytes.Contains(raw, []byte(`"schema_version":33`)) {
		t.Fatal("missing legacy version")
	}
	recipient, err := age.NewScryptRecipient(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	recipient.SetWorkFactor(workFactor)
	var legacy bytes.Buffer
	writer, err := age.Encrypt(&legacy, recipient)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	target := testDatabase(t)
	if _, err = Restore(t.Context(), target, key, &legacy, testPassword); err != nil {
		t.Fatal(err)
	}
	assertQuery(t, target, `SELECT name FROM nodes WHERE protocol='vless'`, "entry")
	assertQuery(t, target, `SELECT count(*) FROM user_nodes WHERE node_id=1`, int64(1))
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
	var badVersion bytes.Buffer
	recipient, err := age.NewScryptRecipient(testPassword)
	if err != nil {
		test.Fatal(err)
	}
	recipient.SetWorkFactor(workFactor)
	stream, err := age.Encrypt(&badVersion, recipient)
	if err != nil {
		test.Fatal(err)
	}
	if _, err = io.WriteString(stream, "{\"format_version\":2}\n"); err != nil {
		test.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		test.Fatal(err)
	}
	if _, err := Preview(ctx, &badVersion, testPassword); !errors.Is(err, ErrInvalid) {
		test.Fatalf("version mismatch accepted: %v", err)
	}
	limited := boundedWriter{output: io.Discard, remaining: 7}
	if _, err := limited.Write(make([]byte, 8)); !errors.Is(err, ErrTooLarge) {
		test.Fatal("size limit not enforced")
	}
}
