package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	_ "embed"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
)

const SchemaVersion = 34

//go:embed migrations/0033_baseline.sql
var baselineSQL string

//go:embed migrations/0034_node_protocols.sql
var nodeProtocolsSQL string

func (database *DB) Migrate(ctx context.Context) error {
	// Rebuilding nodes with foreign keys enabled would cascade-delete assignments.
	// Use a single connection and restore enforcement before returning it to the pool.
	conn, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	defer func() {
		if _, err := conn.ExecContext(context.Background(), "PRAGMA foreign_keys=ON"); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	transaction, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin schema check: %w", err)
	}
	defer transaction.Rollback()

	actual, err := readSchema(ctx, transaction)
	if err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	if len(actual) == 0 {
		if _, err := transaction.ExecContext(ctx, baselineSQL+nodeProtocolsSQL); err != nil {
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
	isPrevious := maps.Equal(actual, expected.previous)
	if !isPrevious && !maps.Equal(actual, expected.current) {
		return fmt.Errorf("unsupported or incomplete panel database: expected schema %04d", SchemaVersion)
	}
	var version int64
	if err := transaction.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM main.schema_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version == 33 && isPrevious {
		if _, err := transaction.ExecContext(ctx, nodeProtocolsSQL); err != nil {
			return fmt.Errorf("upgrade node protocols: %w", err)
		}
		var violations int
		if err := transaction.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
			return err
		}
		if violations != 0 {
			return fmt.Errorf("foreign key violation during node protocol upgrade")
		}
		if _, err := transaction.ExecContext(ctx, "INSERT INTO schema_migrations VALUES (?, unixepoch())", SchemaVersion); err != nil {
			return err
		}
		return transaction.Commit()
	}
	if version != SchemaVersion || isPrevious {
		if isPrevious {
			return fmt.Errorf("panel database schema 0033 carries version marker %d: expected 0033 or %04d", version, SchemaVersion)
		}
		return fmt.Errorf("unsupported panel database version %d: expected %04d", version, SchemaVersion)
	}
	return transaction.Commit()
}

type schemas struct {
	previous, current map[string]string
}

var baselineSchema = sync.OnceValues(func() (*schemas, error) {
	reference, err := Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer reference.Close()
	if _, err := reference.Exec(baselineSQL); err != nil {
		return nil, err
	}
	previous, err := readSchema(context.Background(), reference)
	if err != nil {
		return nil, err
	}
	if _, err := reference.Exec(nodeProtocolsSQL); err != nil {
		return nil, err
	}
	current, err := readSchema(context.Background(), reference)
	return &schemas{previous, current}, err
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
