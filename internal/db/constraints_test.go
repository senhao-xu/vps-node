package db_test

import (
	"testing"

	"vps-node/internal/db"
)

func expectConstraint(test *testing.T, database *db.DB, statement string) {
	test.Helper()
	if _, err := database.Exec(statement); err == nil {
		test.Fatalf("unexpectedly accepted %s", statement)
	}
}

func TestBaselineAuthorizationAndDefaults(test *testing.T) {
	database := openTestDB(test)
	execute(test, database, `
		INSERT INTO users (uuid,username,token_hash,created_at,updated_at) VALUES ('test','name','hash',1,1);
		INSERT INTO permission_groups (name,created_at,updated_at) VALUES ('first',1,1), ('second',1,1);
		INSERT INTO user_groups (user_id,group_id,created_at) VALUES (1,1,1);
		INSERT INTO custom_nodes (name,source_type,content_enc,created_at,updated_at) VALUES ('source','links',X'01',1,1);
		INSERT INTO user_custom_node_entries (user_id,custom_node_id,entry_key,created_at) VALUES (1,1,'line',1);
		INSERT INTO group_custom_node_entries (group_id,custom_node_id,entry_key,created_at) VALUES (1,1,'line',1);
		INSERT INTO custom_node_entry_overrides (custom_node_id,entry_key,updated_at) VALUES (1,'line',1)`)
	expectNumber(test, database, `SELECT COUNT(*) FROM users WHERE traffic_reset_mode='none' AND traffic_source='custom' AND next_reset_at IS NULL AND last_reset_at IS NULL AND reset_count=0`, 1)
	expectNumber(test, database, `SELECT COUNT(*) FROM permission_groups WHERE traffic_reset_mode='none' AND transfer_enable=0 AND speed_limit=0 AND device_limit=0`, 2)
	expectNumber(test, database, `SELECT COUNT(*) FROM custom_nodes WHERE user_agent='' AND insecure_skip_verify=0 AND cached_userinfo='' AND auto_refresh_enabled=0 AND auto_refresh_interval_minutes=360`, 1)
	expectConstraint(test, database, `INSERT INTO user_groups (user_id,group_id,created_at) VALUES (1,2,1)`)
	expectConstraint(test, database, `UPDATE permission_groups SET traffic_reset_mode='daily'`)
	expectConstraint(test, database, `UPDATE users SET traffic_reset_mode='daily'`)
	expectConstraint(test, database, `UPDATE users SET traffic_source='invalid'`)
	execute(test, database, `DELETE FROM permission_groups`)
	expectNumber(test, database, `SELECT COUNT(*) FROM user_groups`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM group_custom_node_entries`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM user_custom_node_entries`, 1)
	execute(test, database, `DELETE FROM custom_nodes`)
	expectNumber(test, database, `SELECT COUNT(*) FROM user_custom_node_entries`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM custom_node_entry_overrides`, 0)
}

func TestBaselineProtocolsAndRouting(test *testing.T) {
	database := openTestDB(test)
	execute(test, database, `INSERT INTO servers (name,created_at,updated_at) VALUES ('server',1,1)`)
	for index, protocol := range []string{"shadowsocks", "vless", "hysteria2", "anytls", "socks", "http", "snell"} {
		if _, err := database.Exec(`INSERT INTO nodes (server_id,name,protocol,port,created_at,updated_at) VALUES (1,?,?,?,1,1)`, protocol, protocol, index+80); err != nil {
			test.Fatalf("%s: %v", protocol, err)
		}
	}
	expectNumber(test, database, `SELECT COUNT(*) FROM nodes WHERE rate=1 AND tags='[]' AND protocol_settings='{}' AND ipv6_enabled=0 AND ipv6_address=''`, 7)
	expectNumber(test, database, `SELECT COUNT(*) FROM servers WHERE last_apply_error=''`, 1)
	expectConstraint(test, database, `UPDATE nodes SET protocol='invalid' WHERE id=1`)
	expectConstraint(test, database, `UPDATE nodes SET port=80 WHERE id=2`)
	execute(test, database, `
		INSERT INTO routing_rulesets (name,created_at,updated_at) VALUES ('route',1,1);
		INSERT INTO routing_ruleset_nodes (ruleset_id,node_id,created_at) VALUES (1,1,1);
		INSERT INTO routing_ruleset_exits (ruleset_id,rule_index,exit_type,node_id) VALUES (1,-1,'managed',2);
		INSERT INTO warp_accounts (name,server_id,created_at,updated_at) VALUES ('account',1,1,1)`)
	expectConstraint(test, database, `INSERT INTO warp_accounts (name,server_id,created_at,updated_at) VALUES ('other',1,1,1)`)
	expectConstraint(test, database, `INSERT INTO routing_ruleset_exits (ruleset_id,rule_index,exit_type) VALUES (1,0,'reject')`)
	expectConstraint(test, database, `DELETE FROM nodes WHERE id=2`)
	execute(test, database, `DELETE FROM routing_rulesets; DELETE FROM nodes WHERE id=2`)
	expectNumber(test, database, `SELECT COUNT(*) FROM routing_ruleset_nodes`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM routing_ruleset_exits`, 0)
}

func TestBaselineSnapshotsAndVisits(test *testing.T) {
	database := openTestDB(test)
	execute(test, database, `
		INSERT INTO servers (name,created_at,updated_at) VALUES ('server',1,1);
		INSERT INTO detection_runs (server_id,type,requested_at) VALUES (1,'sni',1);
		INSERT INTO sni_detection_results (server_id,host,status,detected_at) VALUES (1,'example.org','ok',1)`)
	expectConstraint(test, database, `UPDATE detection_runs SET type='unknown'`)
	expectConstraint(test, database, `UPDATE sni_detection_results SET status='unknown'`)
	expectConstraint(test, database, `INSERT INTO sni_detection_results (server_id,host,status,detected_at) VALUES (1,'example.org','warn',2)`)
	for range 2 {
		execute(test, database, `INSERT INTO visit_daily_domains (day,user_id,node_id,server_id,dest_host,hits,upload,download)
			VALUES (0,1,1,1,'example.org',1,10,20) ON CONFLICT (day,user_id,node_id,dest_host)
			DO UPDATE SET hits=hits+1, upload=upload+excluded.upload, download=download+excluded.download`)
	}
	execute(test, database, `DELETE FROM servers`)
	expectNumber(test, database, `SELECT COUNT(*) FROM sni_detection_results`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM detection_runs`, 0)
	expectNumber(test, database, `SELECT COUNT(*) FROM visit_daily_domains WHERE hits=2 AND upload=20 AND download=40`, 1)
}
