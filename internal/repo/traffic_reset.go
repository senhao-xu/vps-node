package repo

import (
	"context"
	"database/sql"
	"time"
)

// dueReset is one scheduled reset pulled from the due-scan query.
type dueReset struct {
	id          int64
	mode        string
	startedAt   sql.NullInt64
	nextResetAt int64
}

// ComputeNextTrafficReset returns the first reset boundary strictly after ref
// for the given mode, in UTC midnight alignment (calendar month 1st, the
// anniversary day-of-month clamped to shorter months, or January 1st). The
// anniversary anchor is startedAt's day-of-month, falling back to ref's own
// day when the user has no start date. Modes outside the known set yield nil.
func ComputeNextTrafficReset(mode string, startedAt *time.Time, ref time.Time) *time.Time {
	ref = ref.UTC()
	var next time.Time
	switch mode {
	case TrafficResetMonthlyCalendar:
		next = monthDayAfter(ref, 1)
	case TrafficResetMonthlyAnniversary:
		day := ref.Day()
		if startedAt != nil {
			day = startedAt.UTC().Day()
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

// ResetDueUsers clears u/d for every active user whose scheduled reset is due,
// advancing next_reset_at from the due boundary (never from the sweep time, so
// late sweeps do not drift the schedule). Each user is reset in its own
// transaction guarded by the exact due value, bumping the revisions of every
// server the user is authorized on so agents re-sync the payload (u/d are part
// of the agent user DTO). Returns the number of users reset.
func (r *Repo) ResetDueUsers(ctx context.Context, now time.Time, limit int64) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT id, traffic_reset_mode, started_at, next_reset_at FROM users
		 WHERE status = ? AND traffic_reset_mode != ? AND next_reset_at IS NOT NULL AND next_reset_at <= ?
		 ORDER BY next_reset_at LIMIT ?`,
		UserStatusActive, TrafficResetNone, now.Unix(), limit)
	if err != nil {
		return 0, mapErr(err)
	}
	due := []dueReset{}
	for rows.Next() {
		var d dueReset
		if err := rows.Scan(&d.id, &d.mode, &d.startedAt, &d.nextResetAt); err != nil {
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
	for _, d := range due {
		// Advance from the sweep instant, not the due boundary: a user whose
		// schedule went stale while disabled gets one clear now and the next
		// future boundary, instead of being chased period by period.
		next := ComputeNextTrafficReset(d.mode, toTimePtr(d.startedAt), now)
		if next == nil {
			continue
		}
		applied, err := r.resetOneUser(ctx, d, *next, now)
		if err != nil {
			return reset, err
		}
		if applied {
			reset++
		}
	}
	return reset, nil
}

func (r *Repo) resetOneUser(ctx context.Context, d dueReset, next time.Time, now time.Time) (bool, error) {
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET u = 0, d = 0, last_reset_at = ?, reset_count = reset_count + 1,
			 next_reset_at = ?, updated_at = ?
			 WHERE id = ? AND status = ? AND next_reset_at = ?`,
			now.Unix(), next.Unix(), nowUnix(), d.id, UserStatusActive, d.nextResetAt)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return nil
		}
		serverIDs, err := listServerIDsByUserExec(ctx, tx, d.id)
		if err != nil {
			return err
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
		}
		applied = true
		return nil
	})
	return applied, err
}
