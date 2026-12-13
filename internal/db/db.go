package db

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	busyTimeoutMS = 5000
	maxOpenConns  = 4
	maxIdleConns  = 4
)

type DB struct {
	*sql.DB
}

func Open(path string) (*DB, error) {
	isMemory := path == ":memory:"
	sqlDB, err := sql.Open("sqlite", buildDSN(path, isMemory))
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if isMemory {
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	} else {
		sqlDB.SetMaxOpenConns(maxOpenConns)
		sqlDB.SetMaxIdleConns(maxIdleConns)
	}
	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite %s: %w", path, err)
	}
	if !isMemory {
		// Set WAL journal mode once at open rather than per-connection in the
		// DSN so new pooled connections do not contend for a write lock on open.
		if _, err := sqlDB.Exec(`PRAGMA journal_mode = WAL`); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("enable wal sqlite %s: %w", path, err)
		}
	}
	return &DB{DB: sqlDB}, nil
}

func buildDSN(path string, isMemory bool) string {
	if isMemory {
		return fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_txlock=immediate", path, busyTimeoutMS)
	}
	return fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_txlock=immediate", path, busyTimeoutMS)
}

func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// IsFKViolation reports whether err is a SQLite FOREIGN KEY constraint
// failure. Callers use it to translate a parent row deleted concurrently into
// 404 not_found instead of 500 internal.
func IsFKViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}
