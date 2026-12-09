package repo

import (
	"context"
	"database/sql"
	"time"
)

// ServerCycleStart returns the current UTC monthly boundary. A reset day beyond
// a month's length falls on that month's last day.
func ServerCycleStart(now time.Time, resetDay int) time.Time {
	now = now.UTC()
	if resetDay < 1 || resetDay > 31 {
		resetDay = 1
	}
	boundary := func(year int, month time.Month) time.Time {
		last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
		day := resetDay
		if day > last {
			day = last
		}
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	current := boundary(now.Year(), now.Month())
	if !now.Before(current) {
		return current
	}
	previous := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	return boundary(previous.Year(), previous.Month())
}

func serverMonthlyRaw(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, serverID int64, since time.Time) (upload, download int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT COALESCE(SUM(u), 0), COALESCE(SUM(d), 0) FROM server_traffic_daily WHERE server_id = ? AND day >= ?`, serverID, since.Unix()).Scan(&upload, &download)
	return upload, download, mapErr(err)
}

func serverMonthlyTotal(s Server, upload, download int64) int64 {
	total := upload + download
	if s.TrafficAccounting == "max" && upload > download {
		total = upload
	}
	if s.TrafficAccounting == "max" && download >= upload {
		total = download
	}
	if total < 0 {
		return 0
	}
	return total
}

func (r *Repo) ServerMonthlyUsage(ctx context.Context, s Server, now time.Time) (upload, download, used int64, err error) {
	start := ServerCycleStart(now, s.TrafficResetDay)
	upload, download, err = serverMonthlyRaw(ctx, r.DB, s.ID, start)
	if err != nil {
		return 0, 0, 0, err
	}
	return upload, download, serverMonthlyTotal(s, upload, download), nil
}

// ServerMonthlyUsageRow is one server's current billing-window usage.
type ServerMonthlyUsageRow struct {
	UploadBytes   int64
	DownloadBytes int64
	UsedBytes     int64
}

// ServersMonthlyUsage aggregates the current billing window for many servers
// with one GROUP BY query per distinct cycle boundary, matching the
// per-server semantics of ServerMonthlyUsage.
func (r *Repo) ServersMonthlyUsage(ctx context.Context, servers []Server, now time.Time) (map[int64]ServerMonthlyUsageRow, error) {
	out := make(map[int64]ServerMonthlyUsageRow, len(servers))
	if len(servers) == 0 {
		return out, nil
	}
	byStart := map[time.Time][]Server{}
	for _, s := range servers {
		start := ServerCycleStart(now, s.TrafficResetDay)
		byStart[start] = append(byStart[start], s)
	}
	for start, group := range byStart {
		ids := make([]int64, 0, len(group))
		for _, s := range group {
			ids = append(ids, s.ID)
		}
		rows, err := r.DB.QueryContext(ctx,
			`SELECT server_id, COALESCE(SUM(u), 0), COALESCE(SUM(d), 0) FROM server_traffic_daily WHERE day >= ? AND server_id IN (`+inPlaceholders(len(ids))+`) GROUP BY server_id`,
			append([]any{start.Unix()}, int64Args(ids)...)...)
		if err != nil {
			return nil, mapErr(err)
		}
		uploadByID := make(map[int64]int64, len(group))
		downloadByID := make(map[int64]int64, len(group))
		for rows.Next() {
			var id, upload, download int64
			if err := rows.Scan(&id, &upload, &download); err != nil {
				rows.Close()
				return nil, mapErr(err)
			}
			uploadByID[id] = upload
			downloadByID[id] = download
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, mapErr(err)
		}
		rows.Close()
		for _, s := range group {
			upload, download := uploadByID[s.ID], downloadByID[s.ID]
			out[s.ID] = ServerMonthlyUsageRow{UploadBytes: upload, DownloadBytes: download, UsedBytes: serverMonthlyTotal(s, upload, download)}
		}
	}
	return out, nil
}
