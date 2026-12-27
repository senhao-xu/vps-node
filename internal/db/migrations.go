package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
)

const SchemaVersion = 35

//go:embed migrations/0035_baseline.sql
var baselineSQL string

//go:embed migrations/monitor.sql
var monitorSQL string

func (database *DB) Migrate(ctx context.Context) error {
	transaction, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin schema check: %w", err)
	}
	defer transaction.Rollback()

	actual, err := readSchema(ctx, transaction)
	if err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	if len(actual) == 0 {
		if _, err := transaction.ExecContext(ctx, baselineSQL+monitorSQL); err != nil {
			return fmt.Errorf("initialize panel database: %w", err)
		}
		if _, err := transaction.ExecContext(ctx, `INSERT INTO main.schema_migrations (version, applied_at) VALUES (?, unixepoch())`, SchemaVersion); err != nil {
			return fmt.Errorf("record schema version: %w", err)
		}
		return transaction.Commit()
	}
	expected, err := baselineSchema()
	if err != nil {
		return fmt.Errorf("load panel baseline: %w", err)
	}
	// Only an unmodified v35 database (with any subset of optional local
	// extension tables missing) is eligible for this in-place upgrade.
	upgrade := !maps.Equal(actual, expected)
	if upgrade {
		optionalTables := map[string]bool{
			"table:subscription_access":      true,
			"index:subscription_access_at":   true,
			"index:subscription_access_user": true,
			"table:node_health":              true,
			"table:health_samples":           true,
			"trigger:reset_node_health":      true,
			"table:server_samples":           true,
			"table:node_tests":               true,
			"table:tls_certificates":         true,
		}
		eligible := true
		for k, v := range actual {
			if exp, ok := expected[k]; !ok || exp != v {
				eligible = false
				break
			}
		}
		if eligible {
			for k := range expected {
				if _, ok := actual[k]; !ok && !optionalTables[k] {
					eligible = false
					break
				}
			}
		}
		if !eligible {
			return fmt.Errorf("unsupported or incomplete panel database: expected schema %04d", SchemaVersion)
		}
	}
	var version int64
	if err := transaction.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM main.schema_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version != SchemaVersion {
		return fmt.Errorf("unsupported panel database version %d: expected %04d", version, SchemaVersion)
	}
	if upgrade {
		if _, err := transaction.ExecContext(ctx, monitorSQL); err != nil {
			return fmt.Errorf("add monitoring tables: %w", err)
		}
	}
	return transaction.Commit()
}

var baselineSchema = sync.OnceValues(func() (map[string]string, error) {
	reference, err := Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer reference.Close()
	if _, err := reference.Exec(baselineSQL + monitorSQL); err != nil {
		return nil, err
	}
	return readSchema(context.Background(), reference)
})

var schemaToken = regexp.MustCompile(`'(?:''|[^'])*'|"(?:""|[^"])*"|[\w]+|\S`)

func readSchema(ctx context.Context, database interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[string]string, error) {
	rows, err := database.QueryContext(ctx, `SELECT type, name, sql FROM main.sqlite_schema WHERE name NOT GLOB 'sqlite_*' OR name = 'sqlite_sequence'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	definitions := make(map[string]string)
	for rows.Next() {
		var kind, name, definition string
		if err := rows.Scan(&kind, &name, &definition); err != nil {
			return nil, err
		}
		if kind == "table" {
			definition = strings.Replace(definition, `CREATE TABLE "`+name+`"`, `CREATE TABLE `+name, 1)
		}
		definitions[kind+":"+name] = strings.Join(schemaToken.FindAllString(definition, -1), " ")
	}
	return definitions, rows.Err()
}
