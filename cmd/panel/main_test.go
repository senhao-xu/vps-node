package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureDBDirAndHardenPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "dbdir")
	dbPath := filepath.Join(dir, "panel.db")

	if err := ensureDBDir(dbPath); err != nil {
		t.Fatalf("ensureDBDir: %v", err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat db dir: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("db dir perm = %o, want 0700", got)
	}

	// Simulate SQLite creating db + wal + shm with overly permissive modes.
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	if err := hardenDBPermissions(dbPath); err != nil {
		t.Fatalf("hardenDBPermissions: %v", err)
	}
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("%s perm = %o, want 0600", p, got)
		}
	}

	// Memory paths must be no-ops.
	if err := ensureDBDir(":memory:"); err != nil {
		t.Fatalf("ensureDBDir(:memory:): %v", err)
	}
	if err := hardenDBPermissions(":memory:"); err != nil {
		t.Fatalf("hardenDBPermissions(:memory:): %v", err)
	}
}
