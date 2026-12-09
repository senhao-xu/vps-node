package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (r *Repo) GetServerRevision(ctx context.Context, serverID int64) (int64, error) {
	var revision int64
	err := r.DB.QueryRowContext(ctx, `SELECT revision FROM server_revisions WHERE server_id = ?`, serverID).Scan(&revision)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, mapErr(err)
	}
	return revision, nil
}

func (r *Repo) BumpServerRevision(ctx context.Context, serverID int64) (int64, error) {
	if err := bumpRevisionExec(ctx, r.DB, serverID); err != nil {
		return 0, err
	}
	return r.GetServerRevision(ctx, serverID)
}

// ReconcileServerExpiry bumps the server revision once per checkpoint window
// when an active user's expiry/start boundary crossed inside it. The common
// heartbeat case (checkpoint still current) is answered with a plain read:
// the DSN opens write transactions eagerly, so the write tx is only entered
// when the revision row is missing or the checkpoint must advance.
func (r *Repo) ReconcileServerExpiry(ctx context.Context, serverID int64, now time.Time) (int64, error) {
	var revision, checkedAt int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT revision, expiry_checked_at FROM server_revisions WHERE server_id = ?`, serverID).Scan(&revision, &checkedAt)
	switch {
	case err == nil:
		if now.Unix() <= checkedAt {
			return revision, nil
		}
	case errors.Is(err, sql.ErrNoRows):
		// Missing revision row: agents still read revision 0; the tx below
		// seeds the row and reconciles any pending boundary change.
	default:
		return 0, mapErr(err)
	}
	return r.reconcileServerExpiryTx(ctx, serverID, now)
}

func (r *Repo) reconcileServerExpiryTx(ctx context.Context, serverID int64, now time.Time) (int64, error) {
	var revision int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO server_revisions (server_id, revision, updated_at)
			 VALUES (?, 0, ?) ON CONFLICT (server_id) DO NOTHING`, serverID, now.Unix()); err != nil {
			return mapErr(err)
		}
		var checkedAt int64
		if err := tx.QueryRowContext(ctx, `SELECT revision, expiry_checked_at FROM server_revisions WHERE server_id = ?`, serverID).Scan(&revision, &checkedAt); err != nil {
			return mapErr(err)
		}
		if now.Unix() <= checkedAt {
			return nil
		}
		var expired bool
		// Two EXISTS branches (direct UNION group, each pre-filtered to this
		// server) keep first-row short-circuit inside the write lock instead
		// of materializing the whole effective-grant UNION.
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM users u JOIN user_nodes un ON un.user_id = u.id JOIN nodes n ON n.id = un.node_id
			WHERE n.server_id = ? AND u.status = 'active'
			  AND ((u.expires_at > ? AND u.expires_at <= ?) OR (u.started_at > ? AND u.started_at <= ?))
		) OR EXISTS (
			SELECT 1 FROM users u JOIN user_groups ug ON ug.user_id = u.id
				JOIN group_nodes gn ON gn.group_id = ug.group_id JOIN nodes n ON n.id = gn.node_id
			WHERE n.server_id = ? AND u.status = 'active'
			  AND ((u.expires_at > ? AND u.expires_at <= ?) OR (u.started_at > ? AND u.started_at <= ?))
		)`, serverID, checkedAt, now.Unix(), checkedAt, now.Unix(),
			serverID, checkedAt, now.Unix(), checkedAt, now.Unix()).Scan(&expired); err != nil {
			return mapErr(err)
		}
		if expired {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
			revision++
		}
		_, err := tx.ExecContext(ctx, `UPDATE server_revisions SET expiry_checked_at = ? WHERE server_id = ?`, now.Unix(), serverID)
		return mapErr(err)
	})
	return revision, err
}
