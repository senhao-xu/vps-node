package db_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-node/internal/db"
)

func blankDatabase(test *testing.T) *db.DB {
	test.Helper()
	database, err := db.Open(filepath.Join(test.TempDir(), "panel.db"))
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { database.Close() })
	return database
}

func execute(test *testing.T, database *db.DB, statement string) {
	test.Helper()
	if _, err := database.Exec(statement); err != nil {
		test.Fatalf("%s: %v", statement, err)
	}
}

func expectNumber(test *testing.T, database *db.DB, query string, expected int) {
	test.Helper()
	var actual int
	if err := database.QueryRow(query).Scan(&actual); err != nil || actual != expected {
		test.Fatalf("%s: got %d, expected %d, error %v", query, actual, expected, err)
	}
}

func TestUpgrade33PreservesNodeReferences(t *testing.T) {
	database := blankDatabase(t)
	database.SetMaxOpenConns(1)
	baseline, err := os.ReadFile("migrations/0033_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	execute(t, database, string(baseline))
	execute(t, database, `
 INSERT INTO schema_migrations VALUES (33,1);
 INSERT INTO users(id,uuid,username,token_hash,created_at,updated_at) VALUES(1,'uid','account','hash',1,1);
 INSERT INTO servers(id,name,created_at,updated_at) VALUES(1,'host',1,1);
 INSERT INTO nodes(id,server_id,name,protocol,port,secret_enc,created_at,updated_at) VALUES(2,1,'entry','vless',443,X'0123',1,1);
 UPDATE sqlite_sequence SET seq=17 WHERE name='nodes';
 INSERT INTO user_nodes VALUES(1,2,1);
 INSERT INTO routing_rulesets(id,name,created_at,updated_at) VALUES(1,'rule',1,1);
 INSERT INTO routing_ruleset_nodes VALUES(1,2,1);
 INSERT INTO routing_ruleset_exits(ruleset_id,exit_type,node_id) VALUES(1,'managed',2);`)
	for range 2 {
		if err := database.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	expectNumber(t, database, "PRAGMA foreign_keys", 1)
	expectNumber(t, database, "SELECT max(version) FROM schema_migrations", 34)
	expectNumber(t, database, "SELECT count(*) FROM nodes WHERE id=2 AND secret_enc=X'0123'", 1)
	for _, table := range []string{"user_nodes", "routing_ruleset_nodes", "routing_ruleset_exits"} {
		expectNumber(t, database, "SELECT count(*) FROM "+table+" WHERE node_id=2", 1)
	}
	execute(t, database, `INSERT INTO nodes(server_id,name,protocol,port,created_at,updated_at) VALUES(1,'next','naive',8443,1,1)`)
	expectNumber(t, database, "SELECT id FROM nodes WHERE name='next'", 18)
}

func TestConcurrentBaselineInitialization(test *testing.T) {
	database := blankDatabase(test)
	results := make(chan error, 6)
	for range cap(results) {
		go func() { results <- database.Migrate(test.Context()) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			test.Fatal(err)
		}
	}
	expectNumber(test, database, `SELECT COUNT(*) FROM schema_migrations`, 1)
	expectNumber(test, database, `SELECT version FROM schema_migrations`, db.SchemaVersion)
	expectNumber(test, database, `SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND sql IS NOT NULL`, 40)
	expectNumber(test, database, `SELECT COUNT(*) FROM sqlite_schema WHERE type='trigger'`, 2)
}

func TestBaselineInitializationRollback(test *testing.T) {
	database := blankDatabase(test)
	database.SetMaxOpenConns(1)
	execute(test, database, `PRAGMA max_page_count=5`)
	if err := database.Migrate(test.Context()); err == nil {
		test.Fatal("expected database full error")
	}
	expectNumber(test, database, `SELECT COUNT(*) FROM sqlite_schema`, 0)
	execute(test, database, `PRAGMA max_page_count=1000`)
	if err := database.Migrate(test.Context()); err != nil {
		test.Fatal(err)
	}
}

func TestRejectUnsupportedSchemaWithoutWrites(test *testing.T) {
	for name, mutation := range map[string]string{
		"older":           `UPDATE schema_migrations SET version=32`,
		"newer":           `INSERT INTO schema_migrations VALUES (35, 1)`,
		"missing version": `DELETE FROM schema_migrations`,
		"missing marker":  `DROP TABLE schema_migrations`,
		"missing column":  `ALTER TABLE agents DROP COLUMN key_enc`,
		"missing trigger": `DROP TRIGGER trg_server_traffic_used`,
		"changed index":   `DROP INDEX idx_user_groups_user; CREATE INDEX idx_user_groups_user ON user_groups(user_id)`,
		"other database":  `CREATE TABLE unrelated (payload TEXT)`,
		"forged version":  `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL); INSERT INTO schema_migrations VALUES (33, 1)`,
	} {
		test.Run(name, func(test *testing.T) {
			database := blankDatabase(test)
			if !strings.HasPrefix(mutation, "CREATE TABLE") {
				if err := database.Migrate(test.Context()); err != nil {
					test.Fatal(err)
				}
				execute(test, database, `INSERT INTO settings VALUES ('sample','preserve',1)`)
			}
			execute(test, database, mutation)
			database.SetMaxOpenConns(1)
			var changes, schema int
			if err := database.QueryRow(`SELECT total_changes(), schema_version FROM pragma_schema_version`).Scan(&changes, &schema); err != nil {
				test.Fatal(err)
			}
			if err := database.Migrate(test.Context()); err == nil || !strings.Contains(err.Error(), "unsupported") {
				test.Fatalf("expected explicit refusal, got %v", err)
			}
			expectNumber(test, database, `SELECT total_changes()`, changes)
			expectNumber(test, database, `PRAGMA schema_version`, schema)
		})
	}
}

func TestCurrentSchemaKeepsIdentitiesAndAccounting(test *testing.T) {
	database := openTestDB(test)
	execute(test, database, `
		WITH RECURSIVE versions(version) AS (SELECT 1 UNION ALL SELECT version+1 FROM versions WHERE version<32)
		INSERT INTO schema_migrations SELECT version, 1 FROM versions;
		DROP INDEX idx_users_status;
		CREATE INDEX idx_users_status ON users( status );
		INSERT INTO users (id,uuid,username,token_hash,created_at,updated_at) VALUES (9,'uid','name','hash',1,1);
		INSERT INTO servers (id,name,created_at,updated_at) VALUES (8,'server',1,1);
		INSERT INTO nodes (id,server_id,name,protocol,port,created_at,updated_at) VALUES (7,8,'node','http',80,1,1);
		INSERT INTO traffic_records (user_id,node_id,server_id,u,d,created_at) VALUES (9,7,8,5,6,86401),(9,7,8,7,8,86402);
		INSERT INTO user_nodes (user_id,node_id,created_at) VALUES (9,7,1);
		INSERT INTO user_subscriptions (user_id,token_hash,token_enc,created_at,updated_at) VALUES (9,'token',X'01',1,1);
		INSERT INTO online_devices (user_id,node_id,server_id,ip,last_seen_at,created_at) VALUES (9,7,8,'test',1,1)`)
	if err := database.Migrate(test.Context()); err != nil {
		test.Fatal(err)
	}
	expectNumber(test, database, `SELECT COUNT(*) FROM schema_migrations`, 33)
	expectNumber(test, database, `SELECT COUNT(*) FROM user_nodes WHERE user_id=9 AND node_id=7`, 1)
	expectNumber(test, database, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=9 AND token_enc=X'01'`, 1)
	expectNumber(test, database, `SELECT traffic_used_bytes FROM servers WHERE id=8`, 26)
	expectNumber(test, database, `SELECT COUNT(*) FROM server_traffic_daily WHERE server_id=8 AND day=86400 AND u=12 AND d=14`, 1)
	execute(test, database, `DELETE FROM users; DELETE FROM servers`)
	if err := database.Migrate(test.Context()); err != nil {
		test.Fatal(err)
	}
	execute(test, database, `
		INSERT INTO users (uuid,username,token_hash,created_at,updated_at) VALUES ('uid','name','hash',1,1);
		INSERT INTO servers (name,created_at,updated_at) VALUES ('server',1,1);
		INSERT INTO nodes (server_id,name,protocol,port,created_at,updated_at) VALUES (9,'node','http',80,1,1)`)
	expectNumber(test, database, `SELECT id FROM users`, 10)
	expectNumber(test, database, `SELECT id FROM servers`, 9)
	expectNumber(test, database, `SELECT id FROM nodes`, 8)
	expectNumber(test, database, `SELECT COUNT(*) FROM online_devices`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM traffic_records WHERE user_id=9 AND node_id=7 AND server_id=8`, 2)
	expectNumber(test, database, `SELECT COUNT(*) FROM pragma_foreign_key_check`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM pragma_integrity_check WHERE integrity_check='ok'`, 1)
}
