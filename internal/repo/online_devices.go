package repo

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

type OnlineDevice struct {
	ID         int64
	UserID     int64
	NodeID     int64
	ServerID   int64
	IP         string
	Online     int
	LastSeenAt time.Time
	CreatedAt  time.Time
}

type NewOnlineDevice struct {
	UserID int64
	NodeID int64
	IP     string
	Online int
}

func (r *Repo) ListDevicesByUser(ctx context.Context, userID int64) ([]OnlineDevice, error) {
	rows, err := r.DB.QueryContext(ctx, onlineDeviceSelect+` WHERE user_id = ? ORDER BY last_seen_at DESC, id`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectOnlineDevices(rows)
}

func (r *Repo) ListDevicesByNode(ctx context.Context, nodeID int64) ([]OnlineDevice, error) {
	rows, err := r.DB.QueryContext(ctx, onlineDeviceSelect+` WHERE node_id = ? ORDER BY last_seen_at DESC, id`, nodeID)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectOnlineDevices(rows)
}

func (r *Repo) DeleteStaleDevicesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	var deleted int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, user_id FROM online_devices WHERE last_seen_at < ? LIMIT ?`, cutoff.Unix(), limit)
		if err != nil {
			return mapErr(err)
		}
		ids := []any{}
		affected := map[int64]bool{}
		for rows.Next() {
			var id, userID int64
			if err := rows.Scan(&id, &userID); err != nil {
				rows.Close()
				return mapErr(err)
			}
			ids = append(ids, id)
			affected[userID] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return mapErr(err)
		}
		if len(ids) == 0 {
			return nil
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		res, err := tx.ExecContext(ctx, `DELETE FROM online_devices WHERE id IN (`+placeholders+`)`, ids...)
		if err != nil {
			return mapErr(err)
		}
		deleted = rowsAffected(res)
		for userID := range affected {
			if err := refreshOnlineCountExec(ctx, tx, userID); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}

func (r *Repo) ListPeerDeviceIPsForServer(ctx context.Context, serverID int64, serverCutoff time.Time) (map[int64][]string, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT od.user_id, od.ip
		 FROM online_devices od
		 JOIN users u ON u.id = od.user_id
		 JOIN servers s ON s.id = od.server_id
		 JOIN `+effectiveUserNodesByServerSQL()+` un ON un.user_id = od.user_id
		 WHERE od.server_id != ?
		   AND u.device_limit > 0
		   AND s.status != 'disabled'
		   AND s.last_seen_at IS NOT NULL
		   AND s.last_seen_at >= ?
		 GROUP BY od.user_id, od.ip
		 ORDER BY od.user_id, od.ip`,
		serverID, serverID, serverID, serverCutoff.Unix())
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := map[int64][]string{}
	for rows.Next() {
		var userID int64
		var ip string
		if err := rows.Scan(&userID, &ip); err != nil {
			return nil, mapErr(err)
		}
		if ip != "" {
			out[userID] = append(out[userID], ip)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ClearOfflineServerDevices removes online_devices rows belonging to servers
// that are disabled, offline (last_seen_at < serverCutoff), or have never sent
// a heartbeat and whose device rows are older than deviceCutoff, refreshing
// users.online_count for every affected user. When no rows qualify it returns
// without opening a write transaction.
func (r *Repo) ClearOfflineServerDevices(ctx context.Context, serverCutoff, deviceCutoff time.Time) (int64, error) {
	var exists int
	err := r.DB.QueryRowContext(ctx,
		`SELECT 1
		 FROM online_devices od
		 JOIN servers s ON s.id = od.server_id
		 WHERE s.status = 'disabled'
		    OR (s.last_seen_at IS NOT NULL AND s.last_seen_at < ?)
		    OR (s.last_seen_at IS NULL AND od.last_seen_at < ?)
		 LIMIT 1`,
		serverCutoff.Unix(), deviceCutoff.Unix()).Scan(&exists)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, mapErr(err)
	}

	var deleted int64
	err = Tx(ctx, r.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT od.id, od.user_id
			 FROM online_devices od
			 JOIN servers s ON s.id = od.server_id
			 WHERE s.status = 'disabled'
			    OR (s.last_seen_at IS NOT NULL AND s.last_seen_at < ?)
			    OR (s.last_seen_at IS NULL AND od.last_seen_at < ?)`,
			serverCutoff.Unix(), deviceCutoff.Unix())
		if err != nil {
			return mapErr(err)
		}
		ids := []any{}
		affected := map[int64]bool{}
		for rows.Next() {
			var id, userID int64
			if err := rows.Scan(&id, &userID); err != nil {
				rows.Close()
				return mapErr(err)
			}
			ids = append(ids, id)
			affected[userID] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return mapErr(err)
		}
		if len(ids) == 0 {
			return nil
		}
		const chunkSize = 500
		for start := 0; start < len(ids); start += chunkSize {
			chunk := ids[start:min(start+chunkSize, len(ids))]
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			res, err := tx.ExecContext(ctx, `DELETE FROM online_devices WHERE id IN (`+placeholders+`)`, chunk...)
			if err != nil {
				return mapErr(err)
			}
			deleted += rowsAffected(res)
		}
		for userID := range affected {
			if err := refreshOnlineCountExec(ctx, tx, userID); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}

func clearServerDevicesExec(ctx context.Context, q execer, serverID int64) error {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT user_id FROM online_devices WHERE server_id = ?`, serverID)
	if err != nil {
		return mapErr(err)
	}
	affected := []int64{}
	for rows.Next() {
		var userID int64
		if err := rows.Scan(&userID); err != nil {
			rows.Close()
			return mapErr(err)
		}
		affected = append(affected, userID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	if len(affected) == 0 {
		return nil
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM online_devices WHERE server_id = ?`, serverID); err != nil {
		return mapErr(err)
	}
	for _, userID := range affected {
		if err := refreshOnlineCountExec(ctx, q, userID); err != nil {
			return err
		}
	}
	return nil
}

func refreshOnlineCountExec(ctx context.Context, q execer, userID int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE users SET online_count = (SELECT COUNT(DISTINCT od.ip) FROM online_devices od WHERE od.user_id = users.id), updated_at = ? WHERE id = ?`,
		nowUnix(), userID)
	return mapErr(err)
}

// pruneUserChunkSize bounds the user IN-list of pruneUnauthorizedDevicesExec
// so it stays under SQLite's host-parameter limit (SQLITE_MAX_VARIABLE_NUMBER
// = 32766); a group can have more members than that.
const pruneUserChunkSize = 10000

// unauthorizedDeviceScope renders `FROM online_devices od WHERE ...` for the
// rows of the given users whose node no longer carries an effective grant:
// neither a direct user_nodes row nor a permission-group grant. Both branches
// stay unfiltered on purpose (see effectiveUserNodesByServerSQL): a revocation
// must not make SQLite materialize every grant in the system.
func unauthorizedDeviceScope(userCount int) string {
	return ` FROM online_devices od
		 WHERE od.user_id IN (` + inPlaceholders(userCount) + `)
		   AND NOT EXISTS (SELECT 1 FROM user_nodes un WHERE un.user_id = od.user_id AND un.node_id = od.node_id)
		   AND NOT EXISTS (SELECT 1 FROM user_groups ug
			 JOIN group_nodes gn ON gn.group_id = ug.group_id
			 WHERE ug.user_id = od.user_id AND gn.node_id = od.node_id)`
}

// pruneUnauthorizedDevicesExec deletes the online_devices rows of the given
// users whose node they no longer reach through any grant path, refreshing
// only the affected users' online_count. Callers run it inside the
// transaction that revokes a grant, so a revoked device frees its device_limit
// slot and leaves peer_device_ips at once instead of lingering until the next
// agent snapshot or cleanup sweep. Rows the user still holds through another
// path (a second direct grant or a group) are kept.
func pruneUnauthorizedDevicesExec(ctx context.Context, q execer, userIDs []int64) error {
	users := dedupeInt64(userIDs)
	for start := 0; start < len(users); start += pruneUserChunkSize {
		chunk := users[start:min(start+pruneUserChunkSize, len(users))]
		args := int64Args(chunk)
		scope := unauthorizedDeviceScope(len(chunk))
		affected, err := queryInt64s(ctx, q, `SELECT DISTINCT od.user_id`+scope, args...)
		if err != nil {
			return err
		}
		if len(affected) == 0 {
			continue
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM online_devices WHERE id IN (SELECT od.id`+scope+`)`, args...); err != nil {
			return mapErr(err)
		}
		for _, userID := range affected {
			if err := refreshOnlineCountExec(ctx, q, userID); err != nil {
				return err
			}
		}
	}
	return nil
}

const onlineDeviceSelect = `SELECT id, user_id, node_id, server_id, ip, online, last_seen_at, created_at FROM online_devices`

func collectOnlineDevices(rows *sql.Rows) ([]OnlineDevice, error) {
	defer rows.Close()
	devices := []OnlineDevice{}
	for rows.Next() {
		var d OnlineDevice
		var lastSeenAt, createdAt int64
		if err := rows.Scan(&d.ID, &d.UserID, &d.NodeID, &d.ServerID, &d.IP, &d.Online, &lastSeenAt, &createdAt); err != nil {
			return nil, mapErr(err)
		}
		d.LastSeenAt = toTime(lastSeenAt)
		d.CreatedAt = toTime(createdAt)
		devices = append(devices, d)
	}
	return devices, rows.Err()
}
