package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// dueReset is one scheduled reset pulled from the due-scan query.
type dueReset struct {
	id          int64
	mode        string
	anchor      sql.NullInt64
	nextResetAt int64
}

// ComputeNextTrafficReset returns the first reset boundary strictly after ref
// for the given mode, in UTC midnight alignment (calendar month 1st, the
// anchor's day-of-month clamped to shorter months, or January 1st). The anchor
// is the user's started_at, or created_at when started_at is empty; a nil
// anchor falls back to ref's own day. Modes outside the known set yield nil.
func ComputeNextTrafficReset(mode string, anchor *time.Time, ref time.Time) *time.Time {
	ref = ref.UTC()
	var next time.Time
	switch mode {
	case TrafficResetMonthlyCalendar:
		next = monthDayAfter(ref, 1)
	case TrafficResetMonthlyAnniversary:
		day := ref.Day()
		if anchor != nil {
			day = anchor.UTC().Day()
		}
		next = monthDayAfter(ref, day)
	case TrafficResetYearly:
		next = time.Date(ref.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
		if !next.After(ref) {
			next = time.Date(ref.Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
		}
	default:
		return nil
	}
	return &next
}

// monthDayAfter returns midnight UTC on the given day-of-month, clamped to the
// month's last day, choosing the current month unless that instant is not
// strictly after ref (then the next month).
func monthDayAfter(ref time.Time, day int) time.Time {
	next := monthDayIn(ref.Year(), ref.Month(), day)
	if !next.After(ref) {
		next = monthDayIn(ref.Year(), ref.Month()+1, day)
	}
	return next
}

func monthDayIn(year int, month time.Month, day int) time.Time {
	last := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, -1).Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// resetAnchor is the day-of-month anchor for anniversary resets.
func resetAnchor(startedAt *time.Time, createdAt time.Time) *time.Time {
	if startedAt != nil {
		return startedAt
	}
	return &createdAt
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// resetBumpsAgents reports whether clearing u/d changes what agents receive:
// the agent user list only changes when a user kept out by an exhausted quota
// comes back, matching the telemetry depletion check.
func resetBumpsAgents(u User) bool {
	return u.TransferEnable > 0 && u.UsedBytes() >= u.TransferEnable
}

// ResetDueUsers clears u/d for every active user whose scheduled reset is due.
// Each user is reset in its own transaction guarded by the exact due value and
// mode, advancing next_reset_at to the first boundary after the sweep instant
// (a stale schedule is cleared once, not replayed period by period) and
// bumping the user's server revisions only when the reset brings a
// quota-exhausted user back. A failing user is skipped without aborting the
// batch; the first error is returned after the rest have been processed.
// Returns the number of users reset.
func (r *Repo) ResetDueUsers(ctx context.Context, now time.Time, limit int64) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT id, traffic_reset_mode, COALESCE(started_at, created_at), next_reset_at FROM users
		 WHERE status = ? AND (expires_at IS NULL OR expires_at > ?) AND traffic_reset_mode != ? AND next_reset_at IS NOT NULL AND next_reset_at <= ?
		 ORDER BY next_reset_at LIMIT ?`,
		UserStatusActive, now.Unix(), TrafficResetNone, now.Unix(), limit)
	if err != nil {
		return 0, mapErr(err)
	}
	due := []dueReset{}
	for rows.Next() {
		var d dueReset
		if err := rows.Scan(&d.id, &d.mode, &d.anchor, &d.nextResetAt); err != nil {
			_ = rows.Close()
			return 0, mapErr(err)
		}
		due = append(due, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, mapErr(err)
	}
	_ = rows.Close()

	var reset int64
	var firstErr error
	for _, d := range due {
		if err := ctx.Err(); err != nil {
			return reset, err
		}
		next := ComputeNextTrafficReset(d.mode, toTimePtr(d.anchor), now)
		if next == nil {
			continue
		}
		applied, err := r.resetOneUser(ctx, d, *next, now)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("reset user %d: %w", d.id, err)
			}
			continue
		}
		if applied {
			reset++
		}
	}
	return reset, firstErr
}

func (r *Repo) resetOneUser(ctx context.Context, d dueReset, next time.Time, now time.Time) (bool, error) {
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		applied, err = resetUserExec(ctx, tx, d, next, now)
		return err
	})
	return applied, err
}

// resetUserExec applies one due reset on the caller's connection, guarded by
// the exact due value and mode. It reports whether the row was reset. Shared
// by the sweep and by traffic ingestion, which must land a due reset before
// adding the batch's usage inside the same transaction.
func resetUserExec(ctx context.Context, q execer, d dueReset, next time.Time, now time.Time) (bool, error) {
	existing, err := getUserExec(ctx, q, d.id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	res, err := q.ExecContext(ctx,
		`UPDATE users SET u = 0, d = 0, last_reset_at = ?, reset_count = reset_count + 1,
		 next_reset_at = ?, updated_at = ?
		 WHERE id = ? AND status = ? AND (expires_at IS NULL OR expires_at > ?) AND traffic_reset_mode = ? AND next_reset_at = ?`,
		now.Unix(), next.Unix(), now.Unix(), d.id, UserStatusActive, now.Unix(), d.mode, d.nextResetAt)
	if err != nil {
		return false, mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return false, nil
	}
	if resetBumpsAgents(existing) {
		serverIDs, err := listServerIDsByUserExec(ctx, q, d.id)
		if err != nil {
			return false, err
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, q, serverID); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// dueResetsForUsersExec returns the scheduled resets already due at now for
// the given users, using the caller's connection so the read serializes with
// the caller's own writes. The selection matches ResetDueUsers minus the
// limit and ordering.
func dueResetsForUsersExec(ctx context.Context, q execer, userIDs []int64, now time.Time) ([]dueReset, error) {
	due := []dueReset{}
	for start := 0; start < len(userIDs); start += trafficDeltaChunkRows {
		batch := userIDs[start:min(start+trafficDeltaChunkRows, len(userIDs))]
		rows, err := q.QueryContext(ctx,
			`SELECT id, traffic_reset_mode, COALESCE(started_at, created_at), next_reset_at FROM users
			 WHERE id IN (`+inPlaceholders(len(batch))+`)
			   AND status = ? AND (expires_at IS NULL OR expires_at > ?) AND traffic_reset_mode != ? AND next_reset_at IS NOT NULL AND next_reset_at <= ?`,
			append(int64Args(batch), UserStatusActive, now.Unix(), TrafficResetNone, now.Unix())...)
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			var d dueReset
			if err := rows.Scan(&d.id, &d.mode, &d.anchor, &d.nextResetAt); err != nil {
				_ = rows.Close()
				return nil, mapErr(err)
			}
			due = append(due, d)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, mapErr(err)
		}
		_ = rows.Close()
	}
	return due, nil
}
