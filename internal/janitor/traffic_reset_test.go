package janitor_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"vps-node/internal/janitor"
	"vps-node/internal/repo"
)

func TestTrafficResetterResetDue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	due := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	if _, err := f.repo.CreateUser(ctx, repo.NewUser{UUID: "uuid-tr", Username: "reset-user", TokenHash: "hash-tr", Status: repo.UserStatusActive, TransferEnable: 100}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := f.db.ExecContext(ctx,
		`UPDATE users SET u = 60, d = 40, traffic_reset_mode = ?, next_reset_at = ? WHERE uuid = 'uuid-tr'`,
		repo.TrafficResetMonthlyCalendar, due.Unix()); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	resetter := janitor.NewTrafficResetter(f.repo, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reset, err := resetter.ResetDue(ctx)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 1 {
		t.Fatalf("expected 1 reset, got %d", reset)
	}

	var u, d, resetCount int64
	var nextResetAt int64
	if err := f.db.QueryRowContext(ctx,
		`SELECT u, d, reset_count, next_reset_at FROM users WHERE uuid = 'uuid-tr'`).Scan(&u, &d, &resetCount, &nextResetAt); err != nil {
		t.Fatalf("load user: %v", err)
	}
	if u != 0 || d != 0 || resetCount != 1 {
		t.Fatalf("counters must reset once: u=%d d=%d count=%d", u, d, resetCount)
	}
	if nextResetAt != repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, time.Now()).Unix() {
		t.Fatalf("schedule must advance to the first future boundary, got %d", nextResetAt)
	}

	reset, err = resetter.ResetDue(ctx)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if reset != 0 {
		t.Fatalf("second pass must be a no-op, reset %d", reset)
	}
}
