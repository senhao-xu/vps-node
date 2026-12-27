package repo

import (
	"context"
	"time"
)

func (r *Repo) CountUsersTotal(ctx context.Context) (int64, error) {
	return r.CountUsers(ctx)
}

func (r *Repo) CountUsersOnline(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT user_id) FROM online_devices`).Scan(&n)
	return n, mapErr(err)
}

func (r *Repo) CountOnlineDevices(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM (SELECT 1 FROM online_devices GROUP BY user_id, ip)`).Scan(&n)
	return n, mapErr(err)
}

type ServerCounts struct {
	Total, Online, Offline, Disabled, Pending int64
}

func (r *Repo) CountServerStates(ctx context.Context, cutoff time.Time) (ServerCounts, error) {
	var counts ServerCounts
	err := r.DB.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE status != 'disabled' AND last_seen_at >= ?),
		       COUNT(*) FILTER (WHERE status != 'disabled' AND last_seen_at < ?),
		       COUNT(*) FILTER (WHERE status = 'disabled'),
		       COUNT(*) FILTER (WHERE status != 'disabled' AND last_seen_at IS NULL)
		FROM servers`, cutoff.Unix(), cutoff.Unix()).
		Scan(&counts.Total, &counts.Online, &counts.Offline, &counts.Disabled, &counts.Pending)
	return counts, mapErr(err)
}

func (r *Repo) CountNodesTotal(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&n)
	return n, mapErr(err)
}

func (r *Repo) CountGroupsTotal(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM permission_groups`).Scan(&n)
	return n, mapErr(err)
}

func (r *Repo) SumTrafficSince(ctx context.Context, since time.Time) (upload, download int64, err error) {
	err = r.DB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(u), 0), COALESCE(SUM(d), 0)
		 FROM traffic_records WHERE created_at >= ?`, since.Unix()).Scan(&upload, &download)
	return upload, download, mapErr(err)
}

type UserTrafficSum struct {
	UserID int64
	U      int64
	D      int64
}

func (r *Repo) SumTrafficByUser(ctx context.Context, f TrafficFilter) ([]UserTrafficSum, error) {
	whereSQL, args := trafficWhere(f)
	rows, err := r.DB.QueryContext(ctx,
		`SELECT user_id, COALESCE(SUM(u), 0), COALESCE(SUM(d), 0)
		 FROM traffic_records WHERE `+whereSQL+` GROUP BY user_id ORDER BY user_id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	sums := []UserTrafficSum{}
	for rows.Next() {
		var s UserTrafficSum
		if err := rows.Scan(&s.UserID, &s.U, &s.D); err != nil {
			return nil, mapErr(err)
		}
		sums = append(sums, s)
	}
	return sums, rows.Err()
}

type UserNodeTrafficSum struct {
	UserID     int64
	NodeID     int64
	NodeName   string
	ServerID   int64
	ServerName string
	U          int64
	D          int64
}

func (r *Repo) SumTrafficByUserNode(ctx context.Context, f TrafficFilter) ([]UserNodeTrafficSum, error) {
	whereSQL, args := trafficWherePrefixed(f, "tr")
	rows, err := r.DB.QueryContext(ctx,
		`SELECT tr.user_id, tr.node_id, COALESCE(n.name, ''), tr.server_id, COALESCE(s.name, ''),
		        COALESCE(SUM(tr.u), 0), COALESCE(SUM(tr.d), 0)
		 FROM traffic_records tr
		 LEFT JOIN nodes n ON n.id = tr.node_id
		 LEFT JOIN servers s ON s.id = tr.server_id
		 WHERE `+whereSQL+` GROUP BY tr.user_id, tr.node_id, tr.server_id ORDER BY tr.user_id, tr.node_id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	sums := []UserNodeTrafficSum{}
	for rows.Next() {
		var s UserNodeTrafficSum
		if err := rows.Scan(&s.UserID, &s.NodeID, &s.NodeName, &s.ServerID, &s.ServerName, &s.U, &s.D); err != nil {
			return nil, mapErr(err)
		}
		sums = append(sums, s)
	}
	return sums, rows.Err()
}
