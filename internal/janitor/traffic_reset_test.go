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

func newResetFixture(t *testing.T) (*db.DB, *repo.Repo) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return d, repo.New(d.DB)
}

func seedDueUser(t *testing.T, d *db.DB, uuid string, due time.Time) {
	t.Helper()
	if _, err := d.ExecContext(context.Background(),
		`INSERT INTO users (uuid, username, token_hash, status, transfer_enable, u, d, traffic_reset_mode, next_reset_at, created_at, updated_at)
		 VALUES (?, ?, ?, 'active', 100, 60, 40, 'monthly_calendar', ?, 1, 1)`,
		uuid, "user-"+uuid, "hash-"+uuid, due.Unix()); err != nil {
		t.Fatalf("seed due user: %v", err)
	}
}

func loadResetUser(t *testing.T, d *db.DB, uuid string) (u, dBytes, resetCount, nextResetAt int64) {
	t.Helper()
	if err := d.QueryRowContext(context.Background(),
		`SELECT u, d, reset_count, next_reset_at FROM users WHERE uuid = ?`, uuid).Scan(&u, &dBytes, &resetCount, &nextResetAt); err != nil {
		t.Fatalf("load user: %v", err)
	}
	return u, dBytes, resetCount, nextResetAt
}

func TestTrafficResetterResetDue(t *testing.T) {
	d, store := newResetFixture(t)
	ctx := context.Background()

	due := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	seedDueUser(t, d, "uuid-tr", due)

	resetter := NewTrafficResetter(store, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	resetter.now = func() time.Time { return now }
	reset, err := resetter.ResetDue(ctx)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 1 {
		t.Fatalf("expected 1 reset, got %d", reset)
	}

	u, dBytes, resetCount, nextResetAt := loadResetUser(t, d, "uuid-tr")
	if u != 0 || dBytes != 0 || resetCount != 1 {
		t.Fatalf("counters must reset once: u=%d d=%d count=%d", u, dBytes, resetCount)
	}
	if nextResetAt != time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("schedule must advance to the first boundary after the sweep, got %d", nextResetAt)
	}

	reset, err = resetter.ResetDue(ctx)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if reset != 0 {
		t.Fatalf("second pass must be a no-op, reset %d", reset)
	}
}

func TestTrafficResetterDrainsEveryDueUserInOneTick(t *testing.T) {
	d, store := newResetFixture(t)
	ctx := context.Background()

	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		seedDueUser(t, d, "uuid-drain-"+string(rune('a'+i)), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	}

	resetter := NewTrafficResetter(store, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithBatchSize(2)
	resetter.now = func() time.Time { return now }
	reset, err := resetter.ResetDue(ctx)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 5 {
		t.Fatalf("one tick must drain every due user, reset %d", reset)
	}
	for i := 0; i < 5; i++ {
		if _, _, resetCount, nextResetAt := loadResetUser(t, d, "uuid-drain-"+string(rune('a'+i))); resetCount != 1 || nextResetAt <= now.Unix() {
			t.Fatalf("user %d must reset exactly once into a future boundary: count=%d next=%d", i, resetCount, nextResetAt)
		}
	}
}
