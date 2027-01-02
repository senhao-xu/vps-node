package repo

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
)

type UserNodePair struct {
	UserID int64
	NodeID int64
}

type UserTrafficDelta struct {
	U int64
	D int64
}

func (r *Repo) AuthorizedUsernames(ctx context.Context, serverID int64) (map[UserNodePair]string, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT un.user_id,un.node_id,u.username FROM `+effectiveUserNodesByServerSQL()+` un JOIN users u ON u.id=un.user_id`, serverID, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make(map[UserNodePair]string)
	for rows.Next() {
		var pair UserNodePair
		var username string
		if err := rows.Scan(&pair.UserID, &pair.NodeID, &username); err != nil {
			return nil, err
		}
		users[pair] = username
	}
	return users, rows.Err()
}

func (r *Repo) ListUserNodePairsByServer(ctx context.Context, serverID int64) ([]UserNodePair, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT un.user_id, un.node_id FROM `+effectiveUserNodesByServerSQL()+` un
		 ORDER BY un.user_id, un.node_id`, serverID, serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	pairs := []UserNodePair{}
	for rows.Next() {
		var p UserNodePair
		if err := rows.Scan(&p.UserID, &p.NodeID); err != nil {
			return nil, mapErr(err)
		}
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}

// Set-based statement chunk sizes. Every statement must stay under SQLite's
// default host-parameter limit (SQLITE_MAX_VARIABLE_NUMBER = 32766, which
// modernc.org/sqlite compiles in):
//   - traffic record INSERTs carry 6 params per row  -> 5000 rows/chunk (30000)
//   - user delta VALUES tuples carry 3 params per row -> 10000 rows/chunk (30000)
//   - node-id IN lists carry 1 param per id           -> 10000 ids/chunk
//
// Agent batches are capped at 1000 records upstream (maxAgentBatchRecords), so
// the production path is a single multi-row INSERT + a single set-based user
// update; the chunking only guards unusual direct callers.
const (
	trafficRecordChunkRows = 5000
	trafficDeltaChunkRows  = 10000
	trafficNodeChunkSize   = 10000
)

// trafficDeltaRow is one user's rate-scaled batch delta for the VALUES-derived
// table consumed by the set-based user usage update.
type trafficDeltaRow struct {
	userID int64
	u, d   int64
}

// trafficDeltaValues renders delta rows as a `(?, ?, ?), ...` VALUES list
// (user_id, du, dd) plus its bind arguments.
func trafficDeltaValues(rows []trafficDeltaRow) (string, []any) {
	var sb strings.Builder
	args := make([]any, 0, len(rows)*3)
	for i, row := range rows {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString("(?, ?, ?)")
		args = append(args, row.userID, row.u, row.d)
	}
	return sb.String(), args
}

// trafficDeltaDerivedTable wraps the VALUES list in a derived table with
// stable column names for JOIN positions. Do NOT use it in UPDATE ... FROM:
// parameters inside a FROM subquery do not bind in textual order there (see
// the CTE comment inside IngestTrafficBatch).
func trafficDeltaDerivedTable(rows []trafficDeltaRow) (string, []any) {
	valuesSQL, args := trafficDeltaValues(rows)
	return `(SELECT column1 AS user_id, column2 AS du, column3 AS dd FROM (VALUES ` + valuesSQL + `)) AS v`, args
}

// listQuotaCrossedServersExec returns, in one query, every server owning a
// node granted (directly or via groups) to a user that crossed its quota with
// the given per-user deltas: the user was eligible before the delta (active,
// unexpired, quota > 0, u + d < transfer_enable computed on the pre-update
// u/d) and is depleted after it (u + d >= transfer_enable on the updated
// row). users.status / expires_at / transfer_enable are untouched by the
// usage update, so reading them post-update is equivalent to the previous
// per-user pre-check. Equivalent to the old loop of
// SELECT eligible -> UPDATE -> SELECT depleted -> list servers per user.
func listQuotaCrossedServersExec(ctx context.Context, q execer, rows []trafficDeltaRow, now int64) ([]int64, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	deltaTable, args := trafficDeltaDerivedTable(rows)
	dbRows, err := q.QueryContext(ctx,
		`SELECT DISTINCT n.server_id
		 FROM users us
		 JOIN `+deltaTable+` ON v.user_id = us.id
		 JOIN `+effectiveUserNodesSQL+` un ON un.user_id = us.id
		 JOIN nodes n ON n.id = un.node_id
		 WHERE us.status = 'active'
		   AND (us.expires_at IS NULL OR us.expires_at > ?)
		   AND us.transfer_enable > 0
		   AND (us.u + us.d - v.du - v.dd) < us.transfer_enable
		   AND (us.u + us.d) >= us.transfer_enable`,
		append(args, now)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer dbRows.Close()

	ids := []int64{}
	for dbRows.Next() {
		var id int64
		if err := dbRows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		ids = append(ids, id)
	}
	return ids, dbRows.Err()
}

func (r *Repo) IngestTrafficBatch(ctx context.Context, agentID, seq int64, records []NewTrafficRecord) (int64, bool, error) {
	var (
		count     int64
		duplicate bool
	)
	now := r.CurrentTime()
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		count, duplicate, err = trafficBatchCount(ctx, tx, agentID, seq)
		if err != nil || duplicate {
			return err
		}

		// Node rates in one set-based lookup per distinct node (unchanged
		// semantics: a node row missing from the IN result leaves the map
		// entry unset, and scaleBytes' zero-value / <=0 / ==1 branches all
		// return the value unscaled — exactly the old rate = 1.0 fallback).
		nodeIDs := make([]int64, 0, len(records))
		seenNodes := make(map[int64]bool, len(records))
		for _, rec := range records {
			if !seenNodes[rec.NodeID] {
				seenNodes[rec.NodeID] = true
				nodeIDs = append(nodeIDs, rec.NodeID)
			}
		}
		rates := map[int64]float64{}
		for start := 0; start < len(nodeIDs); start += trafficNodeChunkSize {
			batch := nodeIDs[start:min(start+trafficNodeChunkSize, len(nodeIDs))]
			rows, err := tx.QueryContext(ctx,
				`SELECT id, rate FROM nodes WHERE id IN (`+inPlaceholders(len(batch))+`)`,
				int64Args(batch)...)
			if err != nil {
				return mapErr(err)
			}
			for rows.Next() {
				var id int64
				var rate float64
				if err := rows.Scan(&id, &rate); err != nil {
					rows.Close()
					return mapErr(err)
				}
				rates[id] = rate
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return mapErr(err)
			}
			rows.Close()
		}

		// Multi-row INSERT per chunk (AFTER INSERT triggers on
		// traffic_records fire per inserted row exactly as with the old
		// per-record loop), preserving record order for rowid assignment.
		userDeltas := map[int64]UserTrafficDelta{}
		for start := 0; start < len(records); start += trafficRecordChunkRows {
			chunk := records[start:min(start+trafficRecordChunkRows, len(records))]
			var sb strings.Builder
			args := make([]any, 0, len(chunk)*6)
			for i, rec := range chunk {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString("(?, ?, ?, ?, ?, ?)")
				u := scaleBytes(rec.U, rates[rec.NodeID])
				d := scaleBytes(rec.D, rates[rec.NodeID])
				args = append(args, rec.UserID, rec.NodeID, rec.ServerID, u, d, rec.CreatedAt.Unix())
				delta := userDeltas[rec.UserID]
				delta.U = addClamped(delta.U, u)
				delta.D = addClamped(delta.D, d)
				userDeltas[rec.UserID] = delta
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO traffic_records (user_id, node_id, server_id, u, d, created_at)
				 VALUES `+sb.String(), args...); err != nil {
				return mapErr(err)
			}
		}

		if len(userDeltas) > 0 {
			// Set-based per-user usage update (was: per-user SELECT
			// eligibility + UPDATE + SELECT depleted loop). Unknown users
			// match no row, same as the old ErrNoRows -> continue.
			userIDs := make([]int64, 0, len(userDeltas))
			for id := range userDeltas {
				userIDs = append(userIDs, id)
			}
			sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })

			// A scheduled reset that already fell due is applied here, ahead
			// of this batch's usage and in the same transaction. Committing
			// the usage first and letting the sweep clear u/d afterwards
			// would drop traffic the agent has already been acknowledged
			// for; resetting first keeps the batch in the new period. A
			// failure aborts the ingest so the agent retries the batch
			// instead of losing it.
			due, err := dueResetsForUsersExec(ctx, tx, userIDs, now)
			if err != nil {
				return err
			}
			for _, d := range due {
				next := ComputeNextTrafficReset(d.mode, toTimePtr(d.anchor), now)
				if next == nil {
					continue
				}
				if _, err := resetUserExec(ctx, tx, d, *next, now); err != nil {
					return err
				}
			}

			affectedServers := []int64{}
			for start := 0; start < len(userIDs); start += trafficDeltaChunkRows {
				rows := make([]trafficDeltaRow, 0, min(trafficDeltaChunkRows, len(userIDs)-start))
				for _, id := range userIDs[start:min(start+trafficDeltaChunkRows, len(userIDs))] {
					delta := userDeltas[id]
					rows = append(rows, trafficDeltaRow{userID: id, u: delta.U, d: delta.D})
				}
				// Each user appears in exactly one chunk, so chunk-by-chunk
				// application yields the same final state as one statement.
				// The CTE form is load-bearing: in `UPDATE ... FROM (SELECT
				// ... FROM (VALUES (?, ?, ?)))`, SQLite assigns the SET-clause
				// parameter a LOWER index than the subquery parameters, so the
				// textually ordered args silently match nothing (the update
				// no-ops with rows_affected=0). With WITH...AS (VALUES ...)
				// UPDATE ... FROM delta, parameters bind in textual order
				// (verified against modernc.org/sqlite v1.64.0 / SQLite
				// 3.54.1).
				valuesSQL, deltaArgs := trafficDeltaValues(rows)
				if _, err := tx.ExecContext(ctx,
					`WITH delta(user_id, du, dd) AS (VALUES `+valuesSQL+`)
					 UPDATE users SET u = MIN(users.u + delta.du, 9223372036854775807),
					 d = MIN(users.d + delta.dd, 9223372036854775807), updated_at = ?
					 FROM delta
					 WHERE users.id = delta.user_id`,
					append(deltaArgs, now.Unix())...); err != nil {
					return mapErr(err)
				}
				servers, err := listQuotaCrossedServersExec(ctx, tx, rows, now.Unix())
				if err != nil {
					return err
				}
				affectedServers = unionInt64(affectedServers, servers)
			}
			for _, serverID := range affectedServers {
				if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
					return err
				}
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO traffic_batches (agent_id, seq, received_at, records) VALUES (?, ?, ?, ?)`,
			agentID, seq, nowUnix(), len(records)); err != nil {
			return mapErr(err)
		}
		count = int64(len(records))
		return nil
	})
	return count, duplicate, err
}

func scaleBytes(v int64, rate float64) int64 {
	if rate <= 0 || rate == 1 || v == 0 {
		return v
	}
	scaled := math.Round(float64(v) * rate)
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(scaled)
}

// addClamped sums two byte counters, saturating at MaxInt64 instead of
// wrapping into negatives when a batch of already-scaled records exceeds
// int64. The SQL side clamps the stored column the same way, so an
// overflowing addition never degrades it into a REAL.
func addClamped(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func (r *Repo) TrafficBatchCount(ctx context.Context, agentID, seq int64) (int64, bool, error) {
	return trafficBatchCount(ctx, r.DB, agentID, seq)
}

// Agents send batches in increasing order. If the exact ACK has expired,
// acknowledge an older sequence with zero records to prevent requeueing it.
func trafficBatchCount(ctx context.Context, q execer, agentID, seq int64) (int64, bool, error) {
	var count int64
	err := q.QueryRowContext(ctx,
		`SELECT CASE WHEN seq = ? THEN records ELSE 0 END FROM traffic_batches
		 WHERE agent_id = ? AND seq >= ? ORDER BY seq LIMIT 1`, seq, agentID, seq).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, mapErr(err)
	}
	return count, true, nil
}

func (r *Repo) IngestDeviceBatch(ctx context.Context, agentID, seq, serverID int64, devices []NewOnlineDevice, onlineByUser map[int64]int, seenAt int64) (int64, bool, error) {
	var (
		count     int64
		duplicate bool
	)
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`SELECT devices FROM device_batches WHERE agent_id = ? AND seq = ?`, agentID, seq).Scan(&count)
		if err == nil {
			duplicate = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}

		// Disabling a server clears its online_devices and refreshes
		// online_count (UpdateServerAndBump). A snapshot that was already in
		// flight — or sent by an Agent that has not applied the stop yet —
		// must not bring those rows back. Read inside the write transaction so
		// the check serializes with that cleanup.
		var serverStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM servers WHERE id = ?`, serverID).Scan(&serverStatus); err != nil {
			return mapErr(err)
		}
		serverDisabled := serverStatus == ServerStatusDisabled

		var latestSeenAt int64
		if err := tx.QueryRowContext(ctx,
			`SELECT MAX(
				COALESCE((SELECT last_device_seen_at FROM servers WHERE id = ?), 0),
				COALESCE((SELECT MAX(last_seen_at) FROM online_devices WHERE server_id = ?), 0)
			)`, serverID, serverID).Scan(&latestSeenAt); err != nil {
			return mapErr(err)
		}

		// Out-of-order / stale batches older than the server's latest ingested
		// device snapshot must not roll back online_devices or online_count;
		// still record the batch marker and advance users.last_online_at monotonically.
		if seenAt >= latestSeenAt && !serverDisabled {
			if _, err := tx.ExecContext(ctx,
				`UPDATE servers SET last_device_seen_at = MAX(last_device_seen_at, ?) WHERE id = ?`, seenAt, serverID); err != nil {
				return mapErr(err)
			}
			affected := map[int64]bool{}
			rows, err := tx.QueryContext(ctx, `SELECT DISTINCT user_id FROM online_devices WHERE server_id = ?`, serverID)
			if err != nil {
				return mapErr(err)
			}
			for rows.Next() {
				var userID int64
				if err := rows.Scan(&userID); err != nil {
					rows.Close()
					return mapErr(err)
				}
				affected[userID] = true
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return mapErr(err)
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM online_devices WHERE server_id = ? AND last_seen_at < ?`, serverID, seenAt); err != nil {
				return mapErr(err)
			}
			for _, d := range devices {
				// A late snapshot racing a node disable or grant removal must not
				// resurrect device rows. Filter per device so valid entries in the
				// same batch are still ingested.
				res, err := tx.ExecContext(ctx,
					`INSERT INTO online_devices (user_id, node_id, server_id, ip, online, last_seen_at, created_at)
					 SELECT ?, ?, ?, ?, ?, ?, ?
					 WHERE EXISTS (SELECT 1 FROM users WHERE id = ?)
					   AND EXISTS (
					       SELECT 1 FROM nodes n
					       JOIN `+effectiveUserNodesSQL+` un ON un.node_id = n.id
					       WHERE n.id = ? AND n.server_id = ? AND n.status = ? AND un.user_id = ?
					   )
					 ON CONFLICT (user_id, node_id, ip) DO UPDATE SET last_seen_at = excluded.last_seen_at, online = excluded.online
					 WHERE excluded.last_seen_at >= online_devices.last_seen_at`,
					d.UserID, d.NodeID, serverID, d.IP, d.Online, seenAt, nowUnix(),
					d.UserID, d.NodeID, serverID, NodeStatusActive, d.UserID)
				if err != nil {
					return mapErr(err)
				}
				inserted := rowsAffected(res)
				if inserted > 0 {
					affected[d.UserID] = true
				}
				count += inserted
			}
			for userID := range affected {
				if err := refreshOnlineCountExec(ctx, tx, userID); err != nil {
					return err
				}
			}
		}
		for userID, online := range onlineByUser {
			if online <= 0 {
				continue
			}
			// A retried stale batch must never roll last_online_at backwards.
			if _, err := tx.ExecContext(ctx, `UPDATE users SET last_online_at = MAX(COALESCE(last_online_at, 0), ?) WHERE id = ?`, seenAt, userID); err != nil {
				return mapErr(err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO device_batches (agent_id, seq, received_at, devices) VALUES (?, ?, ?, ?)`,
			agentID, seq, nowUnix(), count); err != nil {
			return mapErr(err)
		}
		return nil
	})
	return count, duplicate, err
}

func (r *Repo) DeviceBatchCount(ctx context.Context, agentID, seq int64) (int64, bool, error) {
	var count int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT devices FROM device_batches WHERE agent_id = ? AND seq = ?`, agentID, seq).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, mapErr(err)
	}
	return count, true, nil
}

func (r *Repo) LastTrafficSeq(ctx context.Context, agentID int64) (int64, error) {
	return r.lastBatchSeq(ctx, "traffic_batches", agentID)
}

func (r *Repo) LastDeviceSeq(ctx context.Context, agentID int64) (int64, error) {
	return r.lastBatchSeq(ctx, "device_batches", agentID)
}

func (r *Repo) lastBatchSeq(ctx context.Context, table string, agentID int64) (int64, error) {
	var seq int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM `+table+` WHERE agent_id = ?`, agentID).Scan(&seq); err != nil {
		return 0, mapErr(err)
	}
	return seq, nil
}
