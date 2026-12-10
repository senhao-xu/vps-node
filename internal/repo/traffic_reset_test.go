package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestComputeNextTrafficReset(t *testing.T) {
	base := time.Date(2026, 6, 15, 10, 30, 0, 0, time.UTC)
	utc := func(y int, m time.Month, d int, h, min int) time.Time {
		return time.Date(y, m, d, h, min, 0, 0, time.UTC)
	}
	equal := func(got *time.Time, want time.Time, label string) {
		t.Helper()
		if got == nil || !got.Equal(want) {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
	}

	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, base), utc(2026, 7, 1, 0, 0), "calendar mid-month")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, utc(2026, 7, 1, 0, 0)), utc(2026, 8, 1, 0, 0), "calendar on boundary advances")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, utc(2026, 12, 15, 0, 0)), utc(2027, 1, 1, 0, 0), "calendar year boundary")

	start := utc(2026, 1, 31, 8, 0)
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, utc(2026, 4, 10, 0, 0)), utc(2026, 4, 30, 0, 0), "anniversary clamped to April")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, utc(2026, 4, 30, 5, 0)), utc(2026, 5, 31, 0, 0), "anniversary after anchor advances")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, nil, base), utc(2026, 7, 15, 0, 0), "anniversary without start anchors on ref day")

	equal(repo.ComputeNextTrafficReset(repo.TrafficResetYearly, nil, base), utc(2027, 1, 1, 0, 0), "yearly")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetYearly, nil, utc(2026, 1, 1, 0, 0)), utc(2027, 1, 1, 0, 0), "yearly on boundary advances")

	if got := repo.ComputeNextTrafficReset(repo.TrafficResetNone, &start, base); got != nil {
		t.Fatalf("none must schedule nothing, got %v", got)
	}
	if got := repo.ComputeNextTrafficReset("weekly", &start, base); got != nil {
		t.Fatalf("unknown mode must schedule nothing, got %v", got)
	}
}

func TestUserTrafficResetScheduleOnCreateAndUpdate(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	started := time.Date(2026, 1, 20, 9, 0, 0, 0, time.UTC)
	id, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-mode", Username: "mode-user", TokenHash: "hash-mode", Status: repo.UserStatusActive,
		TransferEnable: 100, TrafficResetMode: repo.TrafficResetMonthlyAnniversary, StartedAt: &started,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	u, err := r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.TrafficResetMode != repo.TrafficResetMonthlyAnniversary {
		t.Fatalf("mode not persisted: %+v", u)
	}
	if u.NextResetAt == nil || u.NextResetAt.Day() != 20 || u.NextResetAt.Hour() != 0 || !u.NextResetAt.After(time.Now().UTC()) {
		t.Fatalf("create must schedule the anniversary boundary after now, got %v", u.NextResetAt)
	}

	patch := repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetYearly}
	if _, err := r.UpdateUserAndBump(ctx, id, patch); err != nil {
		t.Fatalf("update mode: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.TrafficResetMode != repo.TrafficResetYearly {
		t.Fatalf("mode update not persisted: %+v", u)
	}
	if u.NextResetAt == nil || u.NextResetAt.Month() != time.January || u.NextResetAt.Day() != 1 {
		t.Fatalf("mode update must recompute next reset to Jan 1, got %v", u.NextResetAt)
	}

	patch = repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetNone}
	if _, err := r.UpdateUserAndBump(ctx, id, patch); err != nil {
		t.Fatalf("clear mode: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt != nil {
		t.Fatalf("clearing the mode must clear next_reset_at, got %v", u.NextResetAt)
	}
}

func TestResetDueUsersResetsActiveAndBumpsServers(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "srv")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-due")
	if _, err := r.SetUserNodesAndBump(ctx, userID, []int64{nodeID}); err != nil {
		t.Fatalf("grant node: %v", err)
	}
	revBefore, err := r.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatalf("read revision: %v", err)
	}

	due := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if _, err := r.DB.Exec(`UPDATE users SET u = 90, d = 95, traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Unix(), userID); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	reset, err := r.ResetDueUsers(ctx, due.Add(3*time.Minute), 0)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 1 {
		t.Fatalf("expected 1 reset user, got %d", reset)
	}

	u, err := r.GetUser(ctx, userID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.U != 0 || u.D != 0 || u.ResetCount != 1 {
		t.Fatalf("counters must be reset once: %+v", u)
	}
	if u.LastResetAt == nil {
		t.Fatalf("last_reset_at must be recorded")
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("next reset must advance from the due boundary, got %v", u.NextResetAt)
	}
	revAfter, err := r.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatalf("read revision: %v", err)
	}
	if revAfter <= revBefore {
		t.Fatalf("reset must bump the user's server revision, %d -> %d", revBefore, revAfter)
	}

	reset, err = r.ResetDueUsers(ctx, due.Add(6*time.Minute), 0)
	if err != nil {
		t.Fatalf("second reset pass: %v", err)
	}
	if reset != 0 {
		t.Fatalf("second pass must be a no-op, reset %d", reset)
	}
	if u, err = r.GetUser(ctx, userID); err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.ResetCount != 1 {
		t.Fatalf("second pass must not double count, reset_count=%d", u.ResetCount)
	}
}

func TestResetDueUsersSkipsInactive(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	due := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	disabledID, err := r.CreateUser(ctx, repo.NewUser{UUID: "uuid-dis", Username: "disabled-user", TokenHash: "hash-dis", Status: repo.UserStatusDisabled, TransferEnable: 100})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := r.DB.Exec(`UPDATE users SET traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Unix(), disabledID); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	reset, err := r.ResetDueUsers(ctx, due.Add(time.Minute), 0)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 0 {
		t.Fatalf("inactive users must be skipped, reset %d", reset)
	}
	u, err := r.GetUser(ctx, disabledID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.ResetCount != 0 || u.U != 0 || u.D != 0 {
		t.Fatalf("skipped user must stay untouched: %+v", u)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(due) {
		t.Fatalf("skipped user schedule must stay due, got %v", u.NextResetAt)
	}
}
