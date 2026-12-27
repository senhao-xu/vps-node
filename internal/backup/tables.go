package backup

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
)

var tableOrder = []string{
	"settings", "traffic_records", "server_traffic_daily", "visit_records", "visit_daily_domains",
	"users", "user_subscriptions", "servers", "agents", "nodes", "user_nodes", "server_revisions",
	"custom_nodes", "custom_node_entry_overrides", "user_custom_nodes", "user_custom_node_entries",
	"permission_groups", "user_groups", "group_nodes", "group_custom_nodes", "group_custom_node_entries",
	"routing_rulesets", "routing_ruleset_nodes", "routing_ruleset_exits", "warp_accounts", "warp_account_probes",
	"traffic_batches", "device_batches", "visit_batches", "server_detection_epochs", "detection_runs",
	"ip_detection_results", "unlock_detection_results", "backroute_detection_results", "sni_detection_results",
}

var historyTables = []string{
	"traffic_records", "visit_records", "visit_daily_domains",
	"detection_runs", "ip_detection_results", "unlock_detection_results",
	"backroute_detection_results", "sni_detection_results",
}

var omittedColumns = map[string][]string{
	"servers":      {"cpu_percent", "memory_percent", "disk_percent", "uptime_seconds", "agent_version", "last_seen_at", "last_device_seen_at", "observed_ip", "observed_ipv6", "last_apply_error"},
	"agents":       {"version", "last_seen_at"},
	"users":        {"online_count", "last_online_at"},
	"custom_nodes": {"cached_content", "fetched_at", "cached_userinfo"},
}

var settings = []string{
	"retention.aggregate_days", "retention.visit_days", "retention.visit_aggregate_days",
	"server.offline_after_seconds", "collection.visits", "alert.rules", "subscribe_urls", "subscribe_path",
	"subscribe_name", "clash_meta_template", "sing_box_template", "warp_api_params",
}

var settingsFilter = ` WHERE key IN ('` + strings.Join(settings, `','`) + `') OR key GLOB 'hy2_backend.[1-9]*'`

type column struct {
	name     string
	kind     string
	required bool
}

type tableSpec struct {
	name      string
	columns   []column
	selectSQL string
	insertSQL string
}

var catalog = sync.OnceValues(func() ([]tableSpec, error) {
	baseline, err := db.Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer baseline.Close()
	if err := baseline.Migrate(context.Background()); err != nil {
		return nil, err
	}
	var tables []tableSpec
	for _, name := range tableOrder {
		table, err := describeTable(baseline.DB, name)
		if err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	return tables, nil
})

func describeTable(database *sql.DB, name string) (tableSpec, error) {
	rows, err := database.Query(`SELECT name,type,"notnull" OR pk FROM pragma_table_info(?) ORDER BY cid`, name)
	if err != nil {
		return tableSpec{}, err
	}
	defer rows.Close()
	table := tableSpec{name: name}
	var names []string
	for rows.Next() {
		var field column
		if err := rows.Scan(&field.name, &field.kind, &field.required); err != nil {
			return tableSpec{}, err
		}
		if slices.Contains(omittedColumns[name], field.name) {
			continue
		}
		table.columns = append(table.columns, field)
		names = append(names, field.name)
	}
	if err := rows.Err(); err != nil {
		return tableSpec{}, err
	}
	if len(names) == 0 || len(names) >= maxColumns {
		return tableSpec{}, ErrInvalid
	}
	fields := strings.Join(names, ",")
	table.selectSQL = `SELECT ` + fields + ` FROM ` + name
	switch name {
	case "settings":
		table.selectSQL += settingsFilter
	case "detection_runs":
		table.selectSQL += ` WHERE state IN ('completed','failed')`
	}
	table.insertSQL = `INSERT INTO ` + name + ` (` + fields + `) VALUES (?` + strings.Repeat(",?", len(names)-1) + `)`
	return table, nil
}

func (table tableSpec) isHistory() bool {
	return slices.Contains(historyTables, table.name)
}

func (table tableSpec) exportEmpty(output io.Writer) error {
	_, err := io.WriteString(output, table.name+"\n.\n")
	return err
}

func (table tableSpec) export(ctx context.Context, transaction *sql.Tx, appKey []byte, output io.Writer, options ExportOptions, createdAt time.Time) error {
	if !options.IncludeHistory && table.isHistory() {
		return table.exportEmpty(output)
	}
	var args []any
	if !options.IncludeHistory && table.name == "server_traffic_daily" {
		// Current usage is derived from daily rows. Use the same UTC boundaries
		// as the server dashboard, including reset days beyond a short month.
		var starts [32]int64
		for day := 1; day <= 31; day++ {
			starts[day] = repo.ServerCycleStart(createdAt, day).Unix()
		}
		boundaries, err := json.Marshal(starts)
		if err != nil {
			return err
		}
		table.selectSQL += ` JOIN servers s ON s.id = server_traffic_daily.server_id
			JOIN json_each(?) cycle ON cycle.key = CASE WHEN s.traffic_reset_day BETWEEN 1 AND 31 THEN s.traffic_reset_day ELSE 1 END
			WHERE day >= cycle.value`
		args = append(args, string(boundaries))
	}
	rows, err := transaction.QueryContext(ctx, table.selectSQL, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if _, err := io.WriteString(output, table.name+"\n"); err != nil {
		return err
	}
	values := make([]any, len(table.columns))
	addresses := make([]any, len(values))
	for index := range values {
		addresses[index] = &values[index]
	}
	for rows.Next() {
		if err := rows.Scan(addresses...); err != nil {
			return err
		}
		for index, field := range table.columns {
			switch value := values[index].(type) {
			case []byte:
				if field.kind != "BLOB" {
					return ErrInvalid
				}
				values[index], err = secrets.Decrypt(appKey, value)
				if err != nil {
					return secrets.ErrCiphertext
				}
			case string:
				if field.kind != "TEXT" || !utf8.ValidString(value) {
					return ErrInvalid
				}
			case int64:
				if field.kind != "INTEGER" && field.kind != "REAL" {
					return ErrInvalid
				}
			case float64:
				if field.kind != "REAL" {
					return ErrInvalid
				}
			case nil:
				if field.required {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
		if !table.valid(values) {
			return ErrInvalid
		}
		data, err := json.Marshal(values)
		if err != nil {
			return err
		}
		if len(data) >= maxRecord {
			return ErrTooLarge
		}
		if _, err := output.Write(append(data, '\n')); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = io.WriteString(output, ".\n")
	return err
}

const maxColumns = 40

func (table tableSpec) read(ctx context.Context, transaction *sql.Tx, appKey []byte, scanner *bufio.Scanner) (int64, error) {
	if !scanner.Scan() || scanner.Text() != table.name {
		return 0, ErrInvalid
	}
	var statement *sql.Stmt
	if transaction != nil {
		if table.name == "server_traffic_daily" {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM server_traffic_daily`); err != nil {
				return 0, err
			}
		}
		var err error
		statement, err = transaction.PrepareContext(ctx, table.insertSQL)
		if err != nil {
			return 0, err
		}
		defer statement.Close()
	}
	var count int64
	var encoded [maxColumns]json.RawMessage
	values := make([]any, len(table.columns))
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		data := scanner.Bytes()
		if bytes.Equal(data, []byte(".")) {
			return count, nil
		}
		if len(data) < 2 || data[0] != '[' || !utf8.Valid(data) || json.Unmarshal(data, &encoded) != nil || encoded[len(values)] != nil {
			return 0, ErrInvalid
		}
		for index, field := range table.columns {
			value, err := field.decode(encoded[index])
			if err != nil {
				return 0, ErrInvalid
			}
			values[index] = value
		}
		if !table.valid(values) {
			return 0, ErrInvalid
		}
		if statement != nil {
			for index, value := range values {
				if plain, ok := value.([]byte); ok {
					ciphertext, err := secrets.Encrypt(appKey, plain)
					if err != nil {
						return 0, err
					}
					values[index] = ciphertext
				}
			}
			if _, err := statement.ExecContext(ctx, values...); err != nil {
				return 0, err
			}
		}
		count++
	}
	return 0, ErrInvalid
}

func (field column) decode(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, ErrInvalid
	}
	if !field.required && bytes.Equal(data, []byte("null")) {
		return nil, nil
	}
	switch field.kind {
	case "INTEGER":
		return strconv.ParseInt(string(data), 10, 64)
	case "REAL":
		return strconv.ParseFloat(string(data), 64)
	case "TEXT", "BLOB":
		var text string
		if data[0] != '"' || json.Unmarshal(data, &text) != nil {
			return nil, ErrInvalid
		}
		if field.kind == "BLOB" {
			return base64.StdEncoding.DecodeString(text)
		}
		return text, nil
	}
	return nil, ErrInvalid
}

func (table tableSpec) valid(values []any) bool {
	switch table.name {
	case "settings":
		key, _ := values[0].(string)
		if suffix, ok := strings.CutPrefix(key, "hy2_backend."); ok {
			id, err := strconv.ParseInt(suffix, 10, 64)
			return err == nil && id > 0 && strconv.FormatInt(id, 10) == suffix &&
				(values[1] == "manual" || values[1] == "iptables" || values[1] == "nftables")
		}
		return slices.Contains(settings, key)
	case "agents", "user_subscriptions":
		var token []byte
		var hash string
		for index, field := range table.columns {
			switch field.name {
			case "key_hash", "token_hash":
				hash, _ = values[index].(string)
			case "key_enc", "token_enc":
				token, _ = values[index].([]byte)
			}
		}
		return len(token) > 0 && hash == adminauth.HashToken(string(token))
	case "detection_runs":
		return values[4] == "completed" || values[4] == "failed"
	}
	return true
}
