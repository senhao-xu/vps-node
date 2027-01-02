package janitor

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

func newInternalJanitor(t *testing.T) *Janitor {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return New(repo.New(d.DB), time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestDrainAtRestoreEpochStopsAfterRestore(t *testing.T) {
	j := newInternalJanitor(t)
	epoch := repo.RestoreEpoch()

	var calls int
	total, err := j.drainAtRestoreEpoch(context.Background(), epoch, func(limit int64) (int64, error) {
		calls++
		if calls == 1 {
			// A restore commits between two delete batches, so the boundary
			// this sweep resolved no longer describes the rows it would hit.
			repo.BumpRestoreEpoch()
			return limit, nil // a full batch keeps the loop going
		}
		return 0, nil
	})
	if err != nil {
		t.Fatalf("a restore must end the sweep quietly: %v", err)
	}
	if calls != 1 {
		t.Fatalf("the sweep must stop at the first batch after a restore, got %d batches", calls)
	}
	if total != j.batchSize {
		t.Fatalf("deleted %d rows, want the first batch's %d", total, j.batchSize)
	}
}

func TestDrainAtRestoreEpochContinuesWithoutRestore(t *testing.T) {
	j := newInternalJanitor(t)
	epoch := repo.RestoreEpoch()

	var calls int
	total, err := j.drainAtRestoreEpoch(context.Background(), epoch, func(limit int64) (int64, error) {
		calls++
		if calls == 1 {
			return limit, nil
		}
		return 0, nil
	})
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if calls != 2 || total != j.batchSize {
		t.Fatalf("an undisturbed sweep must drain until a short batch: calls=%d total=%d", calls, total)
	}
}
