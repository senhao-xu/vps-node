package backup

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
)

// Local to the destination. Every restore creates a new configuration history.
const ConfigGenerationSetting = "backup.config_generation"

var sequencedTables = []string{
	"users", "servers", "nodes", "permission_groups", "routing_rulesets",
	"warp_accounts", "detection_runs", "traffic_records", "visit_records",
}

func readSequences(ctx context.Context, transaction *sql.Tx) (map[string]int64, error) {
	sequences := make(map[string]int64, len(sequencedTables))
	for _, name := range sequencedTables {
		var sequence int64
		if err := transaction.QueryRowContext(ctx, `SELECT MAX(COALESCE((SELECT MAX(seq) FROM sqlite_sequence WHERE name=?),0), COALESCE(MAX(id),0)) FROM `+name, name).Scan(&sequence); err != nil {
			return nil, err
		}
		sequences[name] = sequence
	}
	for name, field := range map[string]string{"users": "user_id", "nodes": "node_id", "servers": "server_id"} {
		for _, table := range []string{"traffic_records", "visit_records", "visit_daily_domains", "server_traffic_daily"} {
			if table == "server_traffic_daily" && name != "servers" {
				continue
			}
			var historical int64
			if err := transaction.QueryRowContext(ctx, `SELECT COALESCE(MAX(`+field+`),0) FROM `+table).Scan(&historical); err != nil {
				return nil, err
			}
			sequences[name] = max(sequences[name], historical)
		}
	}
	if !validSequences(sequences) {
		return nil, ErrInvalid
	}
	return sequences, nil
}

func validSequences(sequences map[string]int64) bool {
	if len(sequences) != len(sequencedTables) {
		return false
	}
	for name, sequence := range sequences {
		if !slices.Contains(sequencedTables, name) || sequence < 0 || sequence == math.MaxInt64 {
			return false
		}
	}
	return true
}

func clearBusiness(ctx context.Context, transaction *sql.Tx, tables []tableSpec) error {
	if _, err := transaction.ExecContext(ctx, `DELETE FROM online_devices`); err != nil {
		return err
	}
	for _, table := range slices.Backward(tables) {
		query := `DELETE FROM ` + table.name
		if table.name == "settings" {
			query += settingsFilter
		}
		if _, err := transaction.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	return nil
}

func finalize(ctx context.Context, transaction *sql.Tx, appKey []byte, manifest header, previous int64) error {
	if err := validateBusiness(ctx, transaction); err != nil {
		return err
	}
	// Vault IDs are local to the source panel. Restored nodes keep their own
	// encrypted PEM copies until an administrator binds a local certificate.
	if _, err := transaction.ExecContext(ctx, `UPDATE nodes
		SET protocol_settings = json_remove(protocol_settings, '$.cert_id')
		WHERE json_type(protocol_settings, '$.cert_id') IS NOT NULL`); err != nil {
		return err
	}
	highWater, err := readSequences(ctx, transaction)
	if err != nil {
		return err
	}
	for _, name := range sequencedTables {
		sequence := max(manifest.Sequences[name], highWater[name])
		if _, err := transaction.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq) SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name=?)`, name, sequence, name); err != nil {
			return err
		}
		if _, err := transaction.ExecContext(ctx, `UPDATE sqlite_sequence SET seq=? WHERE name=?`, sequence, name); err != nil {
			return err
		}
	}
	if previous >= math.MaxInt64-1 {
		return ErrInvalid
	}
	// A restore can bring in servers whose visibility was set on a different panel.
	if _, err := transaction.ExecContext(ctx, `DELETE FROM settings WHERE key='local.public_status'`); err != nil {
		return err
	}
	// Older agents only compare numeric revisions. Move them past ordinary
	// edits made on the source panel since the snapshot was taken.
	revisionFloor := max(previous+1, time.Now().UnixMicro())
	if _, err := transaction.ExecContext(ctx, `INSERT INTO server_revisions(server_id,revision,updated_at)
		SELECT id,?,unixepoch() FROM servers WHERE 1 ON CONFLICT(server_id) DO UPDATE SET
		revision=MAX(server_revisions.revision+1,excluded.revision),updated_at=excluded.updated_at`, revisionFloor); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,unixepoch())
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, ConfigGenerationSetting, rand.Text()); err != nil {
		return err
	}
	wrapped, err := secrets.Encrypt(appKey, manifest.Identity)
	if err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,unixepoch())
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, identitySetting, base64.StdEncoding.EncodeToString(wrapped)); err != nil {
		return err
	}
	var result string
	if err := transaction.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return ErrInvalid
	}
	return nil
}

func validateBusiness(ctx context.Context, transaction *sql.Tx) error {
	checks := []string{
		`SELECT 1 FROM pragma_foreign_key_check`,
		`SELECT 1 FROM settings WHERE key GLOB 'hy2_backend.[1-9]*'
			AND NOT EXISTS (SELECT 1 FROM servers WHERE settings.key = 'hy2_backend.' || servers.id)`,
		`SELECT 1 FROM sqlite_sequence WHERE typeof(seq)<>'integer' OR seq<0 OR seq=9223372036854775807`,
		`SELECT 1 FROM sqlite_sequence GROUP BY name HAVING COUNT(*)>1`,
		`SELECT 1 FROM server_revisions WHERE revision < 0 OR revision >= 9223372036854775807`,
		`SELECT 1 FROM users WHERE u<0 OR d<0 OR transfer_enable<0 OR speed_limit<0 OR device_limit<0`,
		`SELECT 1 FROM nodes WHERE rate<=0 OR NOT json_valid(protocol_settings) OR NOT json_valid(tags)`,
		`SELECT 1 FROM user_custom_node_entries AS entries LEFT JOIN user_custom_nodes AS grants USING(user_id,custom_node_id) WHERE grants.user_id IS NULL`,
		`SELECT 1 FROM group_custom_node_entries AS entries LEFT JOIN group_custom_nodes AS grants USING(group_id,custom_node_id) WHERE grants.group_id IS NULL`,
		`SELECT 1 FROM (SELECT entry_key FROM user_custom_node_entries UNION ALL SELECT entry_key FROM group_custom_node_entries UNION ALL SELECT entry_key FROM custom_node_entry_overrides) WHERE length(entry_key)<>64 OR entry_key GLOB '*[^0-9a-f]*'`,
	}
	for _, query := range checks {
		var invalid bool
		if err := transaction.QueryRowContext(ctx, `SELECT EXISTS(`+query+`)`).Scan(&invalid); err != nil {
			return err
		}
		if invalid {
			return ErrInvalid
		}
	}
	rows, err := transaction.QueryContext(ctx, `SELECT id, default_exit, rules FROM routing_rulesets`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rulesetID int64
		var rawDefault, rawRules string
		if err := rows.Scan(&rulesetID, &rawDefault, &rawRules); err != nil {
			return err
		}
		defaultExit, err := singbox.ParseExitTarget(json.RawMessage(rawDefault))
		if err != nil || defaultExit.Type == singbox.ExitReject {
			return ErrInvalid
		}
		var ruleValues []any
		decoder := json.NewDecoder(strings.NewReader(rawRules))
		decoder.UseNumber()
		if !json.Valid([]byte(rawRules)) || decoder.Decode(&ruleValues) != nil {
			return ErrInvalid
		}
		rules, err := singbox.ParseRuleSetRules(ruleValues)
		if err != nil {
			return ErrInvalid
		}
		expected := map[int]singbox.ExitTarget{-1: defaultExit}
		for index, rule := range rules {
			if rule.Exit.Type != singbox.ExitReject {
				expected[index] = rule.Exit
			}
		}
		if err := checkProjection(ctx, transaction, rulesetID, expected); err != nil {
			return err
		}
	}
	return rows.Err()
}

func checkProjection(ctx context.Context, transaction *sql.Tx, rulesetID int64, expected map[int]singbox.ExitTarget) error {
	rows, err := transaction.QueryContext(ctx, `SELECT rule_index,exit_type,COALESCE(node_id,0),COALESCE(custom_node_id,0),entry_key FROM routing_ruleset_exits WHERE ruleset_id=?`, rulesetID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var actual singbox.ExitTarget
		if err := rows.Scan(&index, &actual.Type, &actual.NodeID, &actual.CustomNodeID, &actual.EntryKey); err != nil {
			return err
		}
		if expected[index] != actual {
			return ErrInvalid
		}
		delete(expected, index)
	}
	if len(expected) != 0 {
		return ErrInvalid
	}
	return rows.Err()
}
