package repo_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func resetTestTime(y int, m time.Month, d int, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestComputeNextTrafficReset(t *testing.T) {
	base := resetTestTime(2026, 6, 15, 10, 30)
	equal := func(got *time.Time, want time.Time, label string) {
		t.Helper()
		if got == nil || !got.Equal(want) {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
	}

	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, base), resetTestTime(2026, 7, 1, 0, 0), "calendar mid-month")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, resetTestTime(2026, 7, 1, 0, 0)), resetTestTime(2026, 8, 1, 0, 0), "calendar on boundary advances")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyCalendar, nil, resetTestTime(2026, 12, 15, 0, 0)), resetTestTime(2027, 1, 1, 0, 0), "calendar year boundary")

	start := resetTestTime(2026, 1, 31, 8, 0)
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, resetTestTime(2026, 1, 31, 0, 0)), resetTestTime(2026, 2, 28, 0, 0), "anniversary clamped into February")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, resetTestTime(2026, 2, 28, 0, 0)), resetTestTime(2026, 3, 31, 0, 0), "anniversary clamp must not move the anchor")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, resetTestTime(2028, 1, 31, 0, 0)), resetTestTime(2028, 2, 29, 0, 0), "anniversary leap year")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, resetTestTime(2026, 4, 10, 0, 0)), resetTestTime(2026, 4, 30, 0, 0), "anniversary clamped to April")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, &start, resetTestTime(2026, 4, 30, 5, 0)), resetTestTime(2026, 5, 31, 0, 0), "anniversary after anchor advances")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetMonthlyAnniversary, nil, base), resetTestTime(2026, 7, 15, 0, 0), "anniversary without anchor falls back to ref day")

	equal(repo.ComputeNextTrafficReset(repo.TrafficResetYearly, nil, base), resetTestTime(2027, 1, 1, 0, 0), "yearly")
	equal(repo.ComputeNextTrafficReset(repo.TrafficResetYearly, nil, resetTestTime(2026, 1, 1, 0, 0)), resetTestTime(2027, 1, 1, 0, 0), "yearly on boundary advances")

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

	started := resetTestTime(2026, 1, 20, 9, 0)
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

	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetYearly}); err != nil {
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

	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetNone}); err != nil {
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

func TestUserUpdateUnchangedResetFieldsKeepSchedule(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	id, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-keep", Username: "keep-user", TokenHash: "hash-keep", Status: repo.UserStatusActive,
		TransferEnable: 100, TrafficResetMode: repo.TrafficResetMonthlyCalendar,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	staleDue := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	if _, err := r.DB.Exec(`UPDATE users SET u = 90, d = 95, next_reset_at = ? WHERE id = ?`, staleDue.Unix(), id); err != nil {
		t.Fatalf("seed due schedule: %v", err)
	}

	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetMonthlyCalendar}); err != nil {
		t.Fatalf("re-send mode: %v", err)
	}
	u, err := r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(staleDue) {
		t.Fatalf("an unchanged mode must not move a due schedule, got %v want %v", u.NextResetAt, staleDue)
	}
	reset, err := r.ResetDueUsers(ctx, time.Now().UTC().Add(time.Minute), 0)
	if err != nil || reset != 1 {
		t.Fatalf("the due period must still reset: reset=%d err=%v", reset, err)
	}

	firstStart := resetTestTime(2026, 1, 15, 9, 0)
	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetTrafficResetMode: true, TrafficResetMode: repo.TrafficResetMonthlyAnniversary, SetStartedAt: true, StartedAt: &firstStart}); err != nil {
		t.Fatalf("set anchor: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	firstNext := u.NextResetAt
	if firstNext == nil || firstNext.Day() != 15 {
		t.Fatalf("anniversary must anchor on started_at's day, got %v", firstNext)
	}

	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetStartedAt: true, StartedAt: &firstStart}); err != nil {
		t.Fatalf("re-send started_at: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(*firstNext) {
		t.Fatalf("an unchanged started_at must not move the schedule, got %v want %v", u.NextResetAt, firstNext)
	}

	secondStart := resetTestTime(2026, 2, 25, 9, 0)
	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetStartedAt: true, StartedAt: &secondStart}); err != nil {
		t.Fatalf("move anchor: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt == nil || u.NextResetAt.Day() != 25 {
		t.Fatalf("a changed started_at must re-anchor the schedule, got %v", u.NextResetAt)
	}
}

func TestGroupUserUnchangedStartedAtKeepsDueReset(t *testing.T) {
	started := resetTestTime(2025, 1, 15, 9, 0)
	for _, tc := range []struct {
		name      string
		startedAt *time.Time
	}{
		{"explicit", &started},
		{"null", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRepo(t)
			ctx := context.Background()
			groupID := mustCreateTemplateGroup(t, r, "monthly", nil, templateParams(100, repo.TrafficResetMonthlyAnniversary, 0, 0))
			id := mustCreateUserWithSubscription(t, r, "uuid-due-group", []int64{groupID}, repo.TrafficSourceGroup)
			patch := repo.UserPatch{SetStartedAt: true, StartedAt: tc.startedAt}
			if _, err := r.UpdateUserAndBump(ctx, id, patch); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Truncate(time.Second)
			due := now.Add(-time.Hour)
			if _, err := r.DB.Exec(`UPDATE users SET u = 60, d = 40, next_reset_at = ? WHERE id = ?`, due.Unix(), id); err != nil {
				t.Fatal(err)
			}

			u, err := r.UpdateUserAndBump(ctx, id, patch)
			if err != nil {
				t.Fatal(err)
			}
			if u.NextResetAt == nil || !u.NextResetAt.Equal(due) {
				t.Fatalf("re-sending started_at moved the due reset from %v to %v", due, u.NextResetAt)
			}
			if reset, err := r.ResetDueUsers(ctx, now, 10); err != nil || reset != 1 {
				t.Fatalf("reset due: reset=%d err=%v", reset, err)
			}
			u, err = r.GetUser(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if u.UsedBytes() != 0 || u.ResetCount != 1 || u.TrafficSource != repo.TrafficSourceGroup {
				t.Fatalf("expected one reset for the group member: %+v", u)
			}
		})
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

	due := resetTestTime(2026, 7, 1, 0, 0)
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
	if u.NextResetAt == nil || !u.NextResetAt.Equal(resetTestTime(2026, 8, 1, 0, 0)) {
		t.Fatalf("next reset must be the first boundary after the sweep, got %v", u.NextResetAt)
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

func TestResetDueUsersStaleScheduleKeepsCreationAnchor(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	created := resetTestTime(2026, 1, 31, 12, 0)
	id, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-stale", Username: "stale-user", TokenHash: "hash-stale", Status: repo.UserStatusActive,
		TransferEnable: 100, TrafficResetMode: repo.TrafficResetMonthlyAnniversary,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := r.DB.Exec(`UPDATE users SET u = 70, d = 30, created_at = ?, next_reset_at = ? WHERE id = ?`,
		created.Unix(), resetTestTime(2026, 3, 1, 0, 0).Unix(), id); err != nil {
		t.Fatalf("seed stale schedule: %v", err)
	}

	now := resetTestTime(2026, 12, 10, 10, 0)
	reset, err := r.ResetDueUsers(ctx, now, 0)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 1 {
		t.Fatalf("a stale schedule must clear exactly once, reset %d", reset)
	}
	u, err := r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.U != 0 || u.D != 0 || u.ResetCount != 1 {
		t.Fatalf("stale user must be cleared once: %+v", u)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(resetTestTime(2026, 12, 31, 0, 0)) {
		t.Fatalf("a stale sweep must keep the creation-day anchor, got %v", u.NextResetAt)
	}

	reset, err = r.ResetDueUsers(ctx, now.Add(time.Minute), 0)
	if err != nil || reset != 0 {
		t.Fatalf("missed periods must not be replayed: reset=%d err=%v", reset, err)
	}
}

func TestResetDueUsersReactivationCatchUp(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	due := resetTestTime(2026, 7, 1, 0, 0)
	now := resetTestTime(2026, 12, 10, 10, 0)
	id, err := r.CreateUser(ctx, repo.NewUser{UUID: "uuid-off", Username: "off-user", TokenHash: "hash-off", Status: repo.UserStatusDisabled, TransferEnable: 100})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := r.DB.Exec(`UPDATE users SET u = 60, d = 45, traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Unix(), id); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	reset, err := r.ResetDueUsers(ctx, now, 0)
	if err != nil {
		t.Fatalf("reset due: %v", err)
	}
	if reset != 0 {
		t.Fatalf("inactive users must be skipped, reset %d", reset)
	}
	u, err := r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.U != 60 || u.D != 45 || u.ResetCount != 0 {
		t.Fatalf("skipped user must keep its usage: %+v", u)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(due) {
		t.Fatalf("skipped user must keep its due schedule, got %v", u.NextResetAt)
	}

	if _, err := r.UpdateUserAndBump(ctx, id, repo.UserPatch{SetStatus: true, Status: repo.UserStatusActive}); err != nil {
		t.Fatalf("activate: %v", err)
	}
	reset, err = r.ResetDueUsers(ctx, now.Add(time.Minute), 0)
	if err != nil || reset != 1 {
		t.Fatalf("a reactivated user with a due schedule must reset once: reset=%d err=%v", reset, err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.U != 0 || u.D != 0 || u.ResetCount != 1 {
		t.Fatalf("reactivated user must be cleared once: %+v", u)
	}
	if u.NextResetAt == nil || !u.NextResetAt.After(now) {
		t.Fatalf("reactivated user must land on a future boundary, got %v", u.NextResetAt)
	}
}

func TestResetDueUsersConcurrentWorkersResetEachUserOnce(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	due := resetTestTime(2026, 7, 1, 0, 0)
	now := resetTestTime(2026, 12, 10, 10, 0)
	ids := []int64{}
	for i := 0; i < 40; i++ {
		id, err := r.CreateUser(ctx, repo.NewUser{
			UUID: "uuid-race-" + string(rune('a'+i/26)) + string(rune('a'+i%26)), Username: "race-" + string(rune('A'+i/26)) + string(rune('A'+i%26)),
			TokenHash: "hash-race-" + string(rune('A'+i/26)) + string(rune('A'+i%26)), Status: repo.UserStatusActive, TransferEnable: 100,
			TrafficResetMode: repo.TrafficResetMonthlyCalendar,
		})
		if err != nil {
			t.Fatalf("create user %d: %v", i, err)
		}
		ids = append(ids, id)
	}
	if _, err := r.DB.Exec(`UPDATE users SET u = 10, d = 20, next_reset_at = ? WHERE traffic_reset_mode = ?`, due.Unix(), repo.TrafficResetMonthlyCalendar); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	const workers = 4
	results := make([]int64, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			results[w], errs[w] = r.ResetDueUsers(ctx, now, 0)
		}(w)
	}
	wg.Wait()
	var total int64
	for w := 0; w < workers; w++ {
		if errs[w] != nil {
			t.Fatalf("worker %d: %v", w, errs[w])
		}
		total += results[w]
	}
	if total != int64(len(ids)) {
		t.Fatalf("concurrent workers must reset each user exactly once, total %d want %d", total, len(ids))
	}
	var once, sum int64
	if err := r.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE reset_count = 1`).Scan(&once); err != nil {
		t.Fatalf("count: %v", err)
	}
	if err := r.DB.QueryRow(`SELECT COALESCE(SUM(reset_count), 0) FROM users`).Scan(&sum); err != nil {
		t.Fatalf("sum: %v", err)
	}
	if once != int64(len(ids)) || sum != int64(len(ids)) {
		t.Fatalf("every user must be reset once: once=%d sum=%d", once, sum)
	}
}

func TestResetDueUsersSkipsBumpWhenQuotaRemains(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "srv")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-quota")
	if _, err := r.SetUserNodesAndBump(ctx, userID, []int64{nodeID}); err != nil {
		t.Fatalf("grant node: %v", err)
	}
	revBefore, err := r.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatalf("read revision: %v", err)
	}

	due := resetTestTime(2026, 7, 1, 0, 0)
	if _, err := r.DB.Exec(`UPDATE users SET u = 10, d = 20, traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Unix(), userID); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}

	reset, err := r.ResetDueUsers(ctx, due.Add(time.Minute), 0)
	if err != nil || reset != 1 {
		t.Fatalf("reset due: reset=%d err=%v", reset, err)
	}
	if rev, _ := r.GetServerRevision(ctx, serverID); rev != revBefore {
		t.Fatalf("a user that still has quota must not bump the server, %d -> %d", revBefore, rev)
	}
}

func TestResetUserTrafficBumpsOnlyWhenDepleted(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "srv")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-manual")
	if _, err := r.SetUserNodesAndBump(ctx, userID, []int64{nodeID}); err != nil {
		t.Fatalf("grant node: %v", err)
	}
	revBefore, err := r.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatalf("read revision: %v", err)
	}

	if _, err := r.DB.Exec(`UPDATE users SET u = 30, d = 40 WHERE id = ?`, userID); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	if _, err := r.ResetUserTrafficAndBump(ctx, userID); err != nil {
		t.Fatalf("manual reset: %v", err)
	}
	if rev, _ := r.GetServerRevision(ctx, serverID); rev != revBefore {
		t.Fatalf("a manual reset below the quota must not bump the server, %d -> %d", revBefore, rev)
	}

	if _, err := r.DB.Exec(`UPDATE users SET u = 60, d = 60 WHERE id = ?`, userID); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	if _, err := r.ResetUserTrafficAndBump(ctx, userID); err != nil {
		t.Fatalf("manual reset: %v", err)
	}
	if rev, _ := r.GetServerRevision(ctx, serverID); rev != revBefore+1 {
		t.Fatalf("bringing an exhausted user back must bump the server, %d -> %d", revBefore, rev)
	}
	u, err := r.GetUser(ctx, userID)
	if err != nil || u.ResetCount != 2 {
		t.Fatalf("every manual reset must be counted: %+v %v", u, err)
	}
}

func TestResetUserTrafficAdvancesOnlyOverdueSchedule(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	id, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-sched", Username: "sched-user", TokenHash: "hash-sched", Status: repo.UserStatusActive,
		TransferEnable: 100, TrafficResetMode: repo.TrafficResetMonthlyCalendar,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	future := time.Now().UTC().Add(7 * 24 * time.Hour).Truncate(time.Second)
	if _, err := r.DB.Exec(`UPDATE users SET next_reset_at = ? WHERE id = ?`, future.Unix(), id); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	if _, err := r.ResetUserTrafficAndBump(ctx, id); err != nil {
		t.Fatalf("manual reset: %v", err)
	}
	u, err := r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt == nil || !u.NextResetAt.Equal(future) {
		t.Fatalf("a future schedule must be kept, got %v want %v", u.NextResetAt, future)
	}

	overdue := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if _, err := r.DB.Exec(`UPDATE users SET next_reset_at = ? WHERE id = ?`, overdue.Unix(), id); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	if _, err := r.ResetUserTrafficAndBump(ctx, id); err != nil {
		t.Fatalf("manual reset: %v", err)
	}
	u, err = r.GetUser(ctx, id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.NextResetAt == nil || !u.NextResetAt.After(time.Now()) {
		t.Fatalf("an overdue schedule must advance to a future boundary, got %v", u.NextResetAt)
	}
	if reset, err := r.ResetDueUsers(ctx, time.Now().UTC().Add(time.Minute), 0); err != nil || reset != 0 {
		t.Fatalf("the sweep must not clear again after the overdue period was consumed: reset=%d err=%v", reset, err)
	}
	if u.ResetCount != 2 {
		t.Fatalf("manual resets must be counted once each: %+v", u)
	}

	if _, err := r.ResetUserTrafficAndBump(ctx, 99999); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("unknown user must be not found, got %v", err)
	}
}

func TestResetDueUsersSkipsFailingUserAndContinues(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	due := resetTestTime(2026, 7, 1, 0, 0)
	now := resetTestTime(2026, 12, 10, 10, 0)
	blockedID, err := r.CreateUser(ctx, repo.NewUser{UUID: "uuid-blocked", Username: "blocked-user", TokenHash: "hash-blocked", Status: repo.UserStatusActive, TransferEnable: 100})
	if err != nil {
		t.Fatalf("create blocked user: %v", err)
	}
	healthyID, err := r.CreateUser(ctx, repo.NewUser{UUID: "uuid-healthy", Username: "healthy-user", TokenHash: "hash-healthy", Status: repo.UserStatusActive, TransferEnable: 100})
	if err != nil {
		t.Fatalf("create healthy user: %v", err)
	}
	// The blocked user is due first, so an abort would strand the healthy one.
	if _, err := r.DB.Exec(`UPDATE users SET u = 10, d = 20, traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Unix(), blockedID); err != nil {
		t.Fatalf("seed blocked schedule: %v", err)
	}
	if _, err := r.DB.Exec(`UPDATE users SET u = 10, d = 20, traffic_reset_mode = ?, next_reset_at = ? WHERE id = ?`,
		repo.TrafficResetMonthlyCalendar, due.Add(24*time.Hour).Unix(), healthyID); err != nil {
		t.Fatalf("seed healthy schedule: %v", err)
	}
	if _, err := r.DB.Exec(fmt.Sprintf(`CREATE TRIGGER trg_block_reset BEFORE UPDATE ON users WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'blocked'); END`, blockedID)); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	reset, err := r.ResetDueUsers(ctx, now, 0)
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("the failing user must be reported, got %v", err)
	}
	if reset != 1 {
		t.Fatalf("a failing user must not abort the batch, reset %d", reset)
	}
	u, err := r.GetUser(ctx, healthyID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.U != 0 || u.D != 0 || u.ResetCount != 1 {
		t.Fatalf("the healthy user must still be reset: %+v", u)
	}
}

func TestIngestTrafficBatchAppliesDueResetBeforeUsage(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	now := resetTestTime(2026, 3, 2, 0, 5)
	r.Now = func() time.Time { return now }

	server := mustCreateServer(t, r, "ingest-reset-srv")
	node := mustCreateNode(t, r, server, "ingest-reset-node", 9301)
	under, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-ingest-under", Username: "ingest-under", TokenHash: "hash-ingest-under",
		Status: repo.UserStatusActive, TransferEnable: 1000, TrafficResetMode: repo.TrafficResetMonthlyCalendar,
	})
	if err != nil {
		t.Fatalf("create under user: %v", err)
	}
	exhausted, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "uuid-ingest-exhausted", Username: "ingest-exhausted", TokenHash: "hash-ingest-exhausted",
		Status: repo.UserStatusActive, TransferEnable: 1000, TrafficResetMode: repo.TrafficResetMonthlyCalendar,
	})
	if err != nil {
		t.Fatalf("create exhausted user: %v", err)
	}
	for _, id := range []int64{under, exhausted} {
		if _, err := r.SetUserNodesAndBump(ctx, id, []int64{node}); err != nil {
			t.Fatalf("authorize user %d: %v", id, err)
		}
	}
	agent, err := r.CreateAgent(ctx, server, "agent-ingest-reset", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	// The March boundary already passed and the sweep has not run yet.
	due := resetTestTime(2026, 3, 1, 0, 0)
	if _, err := r.DB.Exec(`UPDATE users SET u = 900, d = 50, next_reset_at = ? WHERE id = ?`, due.Unix(), under); err != nil {
		t.Fatalf("seed under user: %v", err)
	}
	if _, err := r.DB.Exec(`UPDATE users SET u = 1000, d = 0, next_reset_at = ? WHERE id = ?`, due.Unix(), exhausted); err != nil {
		t.Fatalf("seed exhausted user: %v", err)
	}
	rev0, err := r.GetServerRevision(ctx, server)
	if err != nil {
		t.Fatal(err)
	}

	if _, dup, err := r.IngestTrafficBatch(ctx, agent, 1, []repo.NewTrafficRecord{
		{UserID: under, NodeID: node, ServerID: server, U: 100, D: 20, CreatedAt: now},
		{UserID: exhausted, NodeID: node, ServerID: server, U: 10, CreatedAt: now},
	}); err != nil || dup {
		t.Fatalf("ingest: dup=%v err=%v", dup, err)
	}

	wantNext := resetTestTime(2026, 4, 1, 0, 0)
	for _, tc := range []struct {
		id    int64
		wantU int64
		wantD int64
	}{
		{under, 100, 20},
		{exhausted, 10, 0},
	} {
		u, err := r.GetUser(ctx, tc.id)
		if err != nil {
			t.Fatalf("get user %d: %v", tc.id, err)
		}
		if u.U != tc.wantU || u.D != tc.wantD {
			t.Fatalf("user %d must carry only the new period: u=%d d=%d want u=%d d=%d", tc.id, u.U, u.D, tc.wantU, tc.wantD)
		}
		if u.ResetCount != 1 || u.LastResetAt == nil || !u.LastResetAt.Equal(now) {
			t.Fatalf("user %d must record the reset once at the ingest instant: %+v", tc.id, u)
		}
		if u.NextResetAt == nil || !u.NextResetAt.Equal(wantNext) {
			t.Fatalf("user %d next reset = %v, want %v", tc.id, u.NextResetAt, wantNext)
		}
	}

	// Restoring the quota-exhausted user must reach the agents.
	if rev, err := r.GetServerRevision(ctx, server); err != nil || rev != rev0+1 {
		t.Fatalf("revision=%d want %d err=%v", rev, rev0+1, err)
	}

	// The sweep must find nothing left to clear, so the batch stays counted.
	if reset, err := r.ResetDueUsers(ctx, now.Add(time.Minute), 0); err != nil || reset != 0 {
		t.Fatalf("sweep after ingest: reset=%d err=%v", reset, err)
	}
	u, err := r.GetUser(ctx, under)
	if err != nil {
		t.Fatalf("get under user: %v", err)
	}
	if u.U != 100 || u.D != 20 {
		t.Fatalf("the sweep must not clear the acknowledged batch: %+v", u)
	}
}
