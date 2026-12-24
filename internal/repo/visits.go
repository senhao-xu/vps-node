package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type NewVisitRecord struct {
	UserID    int64
	NodeID    int64
	ServerID  int64
	DestHost  string
	DestPort  int
	Network   string
	ClientIP  string
	Upload    int64
	Download  int64
	CreatedAt time.Time
}

type VisitRecord struct {
	ID         int64
	UserID     int64
	Username   string
	NodeID     int64
	NodeName   string
	ServerID   int64
	ServerName string
	DestHost   string
	DestPort   int
	Network    string
	ClientIP   string
	Upload     int64
	Download   int64
	CreatedAt  time.Time
}

type VisitFilter struct {
	UserID   int64
	ServerID int64
	NodeID   int64
	Host     string
	Hosts    []string
	ClientIP string
	From     *time.Time
	To       *time.Time
	Page     int
	PageSize int
}

// VisitTopMetric selects the ranking metric for TopVisitHosts.
type VisitTopMetric string

const (
	// TopMetricHits ranks hosts by connection count (default).
	TopMetricHits VisitTopMetric = "hits"
	// TopMetricTraffic ranks hosts by upload+download bytes.
	TopMetricTraffic VisitTopMetric = "traffic"
)

type TopHost struct {
	DestHost string
	Hits     int64
	Upload   int64
	Download int64
}

func visitDay(t time.Time) int64 {
	return time.Unix(t.Unix(), 0).UTC().Truncate(24 * time.Hour).Unix()
}

const (
	// Keep each multi-row INSERT well below SQLite's SQLITE_MAX_VARIABLE_NUMBER (32766):
	//   - visit_records carries 10 params/row       -> 3000 rows/chunk (30000)
	//   - visit_daily_domains carries 8 params/row  -> 3500 rows/chunk (28000)
	visitRecordChunkRows = 3000
	visitDailyChunkRows  = 3500
)

type visitDailyKey struct {
	day      int64
	userID   int64
	nodeID   int64
	destHost string
}

type visitDailyAgg struct {
	key      visitDailyKey
	hits     int64
	upload   int64
	download int64
}

func (r *Repo) IngestVisitBatch(ctx context.Context, agentID, seq, serverID int64, records []NewVisitRecord) (int64, bool, error) {
	var (
		count     int64
		duplicate bool
	)
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`SELECT records FROM visit_batches WHERE agent_id = ? AND seq = ?`, agentID, seq).Scan(&count)
		if err == nil {
			duplicate = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}

		// Chunked multi-row INSERT into visit_records while pre-aggregating
		// daily domain rollups by (day, user_id, node_id, dest_host).
		dailyIndex := make(map[visitDailyKey]int, len(records))
		dailyRows := make([]visitDailyAgg, 0, len(records))
		for start := 0; start < len(records); start += visitRecordChunkRows {
			chunk := records[start:min(start+visitRecordChunkRows, len(records))]
			var sb strings.Builder
			args := make([]any, 0, len(chunk)*10)
			for i, rec := range chunk {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString("(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
				args = append(args, rec.UserID, rec.NodeID, serverID, rec.DestHost, rec.DestPort, rec.Network, rec.ClientIP, rec.Upload, rec.Download, rec.CreatedAt.Unix())

				key := visitDailyKey{
					day:      visitDay(rec.CreatedAt),
					userID:   rec.UserID,
					nodeID:   rec.NodeID,
					destHost: rec.DestHost,
				}
				if idx, ok := dailyIndex[key]; ok {
					dailyRows[idx].hits++
					dailyRows[idx].upload += rec.Upload
					dailyRows[idx].download += rec.Download
				} else {
					dailyIndex[key] = len(dailyRows)
					dailyRows = append(dailyRows, visitDailyAgg{
						key:      key,
						hits:     1,
						upload:   rec.Upload,
						download: rec.Download,
					})
				}
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO visit_records (user_id, node_id, server_id, dest_host, dest_port, network, client_ip, upload, download, created_at)
				 VALUES `+sb.String(), args...); err != nil {
				return mapErr(err)
			}
		}

		// Chunked multi-row UPSERT into visit_daily_domains; server_id is
		// written on first insert and ignored on conflict per contract.
		for start := 0; start < len(dailyRows); start += visitDailyChunkRows {
			chunk := dailyRows[start:min(start+visitDailyChunkRows, len(dailyRows))]
			var sb strings.Builder
			args := make([]any, 0, len(chunk)*8)
			for i, agg := range chunk {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString("(?, ?, ?, ?, ?, ?, ?, ?)")
				args = append(args, agg.key.day, agg.key.userID, agg.key.nodeID, serverID, agg.key.destHost, agg.hits, agg.upload, agg.download)
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO visit_daily_domains (day, user_id, node_id, server_id, dest_host, hits, upload, download)
				 VALUES `+sb.String()+`
				 ON CONFLICT (day, user_id, node_id, dest_host) DO UPDATE SET
				   hits = hits + excluded.hits,
				   upload = upload + excluded.upload,
				   download = download + excluded.download`,
				args...); err != nil {
				return mapErr(err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO visit_batches (agent_id, seq, received_at, records) VALUES (?, ?, ?, ?)`,
			agentID, seq, nowUnix(), len(records)); err != nil {
			return mapErr(err)
		}
		count = int64(len(records))
		return nil
	})
	return count, duplicate, err
}

func (r *Repo) LastVisitSeq(ctx context.Context, agentID int64) (int64, error) {
	return r.lastBatchSeq(ctx, "visit_batches", agentID)
}

func (r *Repo) VisitBatchCount(ctx context.Context, agentID, seq int64) (int64, bool, error) {
	var count int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT records FROM visit_batches WHERE agent_id = ? AND seq = ?`, agentID, seq).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, mapErr(err)
	}
	return count, true, nil
}

func visitWhere(f VisitFilter) (string, []any) {
	where := []string{"1 = 1"}
	args := []any{}
	if f.UserID != 0 {
		where = append(where, "vr.user_id = ?")
		args = append(args, f.UserID)
	}
	if f.ServerID != 0 {
		where = append(where, "vr.server_id = ?")
		args = append(args, f.ServerID)
	}
	if f.NodeID != 0 {
		where = append(where, "vr.node_id = ?")
		args = append(args, f.NodeID)
	}
	if f.Host != "" {
		where = append(where, `vr.dest_host LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(strings.ToLower(f.Host))+"%")
	}
	if f.ClientIP != "" {
		where = append(where, `vr.client_ip LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(strings.ToLower(f.ClientIP))+"%")
	}
	if f.From != nil {
		where = append(where, "vr.created_at >= ?")
		args = append(args, f.From.Unix())
	}
	if f.To != nil {
		where = append(where, "vr.created_at < ?")
		args = append(args, f.To.Unix())
	}
	if f.Hosts != nil {
		if len(f.Hosts) == 0 {
			where = append(where, "1 = 0")
		} else {
			raw, _ := json.Marshal(f.Hosts)
			where = append(where, "vr.dest_host IN (SELECT value FROM json_each(?))")
			args = append(args, string(raw))
		}
	}
	return strings.Join(where, " AND "), args
}

func (r *Repo) ListVisits(ctx context.Context, f VisitFilter) ([]VisitRecord, int64, error) {
	page, size := normalizePage(f.Page, f.PageSize)
	whereSQL, args := visitWhere(f)

	var total int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM visit_records vr WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}

	rows, err := r.DB.QueryContext(ctx,
		`SELECT vr.id, vr.user_id, COALESCE(u.username, ''), vr.node_id, COALESCE(n.name, ''), vr.server_id, COALESCE(s.name, ''),
		        vr.dest_host, vr.dest_port, vr.network, vr.client_ip, vr.upload, vr.download, vr.created_at
		 FROM visit_records vr
		 LEFT JOIN users u ON u.id = vr.user_id
		 LEFT JOIN nodes n ON n.id = vr.node_id
		 LEFT JOIN servers s ON s.id = vr.server_id
		 WHERE `+whereSQL+` ORDER BY vr.created_at DESC, vr.id DESC LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()

	visits := []VisitRecord{}
	for rows.Next() {
		var v VisitRecord
		var createdAt int64
		if err := rows.Scan(&v.ID, &v.UserID, &v.Username, &v.NodeID, &v.NodeName, &v.ServerID, &v.ServerName,
			&v.DestHost, &v.DestPort, &v.Network, &v.ClientIP, &v.Upload, &v.Download, &createdAt); err != nil {
			return nil, 0, mapErr(err)
		}
		v.CreatedAt = toTime(createdAt)
		visits = append(visits, v)
	}
	return visits, total, rows.Err()
}

func (r *Repo) ListDistinctVisitHosts(ctx context.Context, f VisitFilter) ([]string, error) {
	whereSQL, args := visitWhere(f)
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT vr.dest_host FROM visit_records vr WHERE `+whereSQL, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	hosts := []string{}
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, mapErr(err)
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

// TopVisitHosts aggregates per-host hits and bytes over the daily table.
// metric selects the ranking column (hits by default, upload+download for
// traffic); both sums are always returned so callers can display either.
func (r *Repo) TopVisitHosts(ctx context.Context, f VisitFilter, sinceDay int64, limit int, metric VisitTopMetric) ([]TopHost, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	where := []string{"day >= ?"}
	args := []any{sinceDay}
	if f.UserID != 0 {
		where = append(where, "user_id = ?")
		args = append(args, f.UserID)
	}
	if f.ServerID != 0 {
		where = append(where, "server_id = ?")
		args = append(args, f.ServerID)
	}
	if f.NodeID != 0 {
		where = append(where, "node_id = ?")
		args = append(args, f.NodeID)
	}
	if f.Host != "" {
		where = append(where, `dest_host LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(strings.ToLower(f.Host))+"%")
	}

	orderBy := "SUM(hits)"
	if metric == TopMetricTraffic {
		orderBy = "SUM(upload + download)"
	}

	rows, err := r.DB.QueryContext(ctx,
		`SELECT dest_host, COALESCE(SUM(hits), 0), COALESCE(SUM(upload), 0), COALESCE(SUM(download), 0)
		 FROM visit_daily_domains
		 WHERE `+strings.Join(where, " AND ")+`
		 GROUP BY dest_host ORDER BY `+orderBy+` DESC, dest_host ASC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	hosts := []TopHost{}
	for rows.Next() {
		var h TopHost
		if err := rows.Scan(&h.DestHost, &h.Hits, &h.Upload, &h.Download); err != nil {
			return nil, mapErr(err)
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}
