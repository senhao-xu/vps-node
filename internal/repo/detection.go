package repo

import (
	"context"
	"database/sql"
	"time"
)

const (
	DetectionTypeIP        = "ip"
	DetectionTypeUnlock    = "unlock"
	DetectionTypeBackRoute = "back_route"
	DetectionTypeSNI       = "sni"
	DetectionTypeWarp      = "warp"

	DetectionStatePending   = "pending"
	DetectionStateRunning   = "running"
	DetectionStateCompleted = "completed"
	DetectionStateFailed    = "failed"

	staleDetectionRunError = "detection run timed out"
)

const detectionRunSelect = `SELECT id, server_id, type, params_json, state, error, requested_at, started_at, finished_at FROM detection_runs`

type DetectionRun struct {
	ID          int64
	ServerID    int64
	Type        string
	ParamsJSON  string
	State       string
	Error       string
	RequestedAt time.Time
	StartedAt   time.Time
	FinishedAt  time.Time
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDetectionRun(rs rowScanner) (DetectionRun, error) {
	var (
		run         DetectionRun
		requestedAt int64
		startedAt   int64
		finishedAt  int64
	)
	if err := rs.Scan(&run.ID, &run.ServerID, &run.Type, &run.ParamsJSON, &run.State, &run.Error, &requestedAt, &startedAt, &finishedAt); err != nil {
		return DetectionRun{}, mapErr(err)
	}
	run.RequestedAt = toTime(requestedAt)
	run.StartedAt = toTime(startedAt)
	run.FinishedAt = toTime(finishedAt)
	return run, nil
}

func (r *Repo) CreateDetectionRun(ctx context.Context, serverID int64, typ string, paramsJSON string, now time.Time) (DetectionRun, error) {
	var run DetectionRun
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO detection_runs (server_id, type, params_json, state, error, requested_at)
			 VALUES (?, ?, ?, 'pending', '', ?)`,
			serverID, typ, paramsJSON, now.Unix())
		if err != nil {
			return mapErr(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO server_detection_epochs (server_id, epoch, updated_at) VALUES (?, 1, ?)
			 ON CONFLICT (server_id) DO UPDATE SET epoch = epoch + 1, updated_at = excluded.updated_at`,
			serverID, now.Unix()); err != nil {
			return mapErr(err)
		}
		run, err = scanDetectionRun(tx.QueryRowContext(ctx, detectionRunSelect+` WHERE id = ?`, id))
		return err
	})
	return run, err
}

func (r *Repo) ListActiveDetectionRuns(ctx context.Context, serverID int64, typ string) ([]DetectionRun, error) {
	return r.queryDetectionRuns(ctx, detectionRunSelect+
		` WHERE server_id = ? AND type = ? AND state IN ('pending', 'running') ORDER BY requested_at ASC, id ASC`, serverID, typ)
}

func (r *Repo) ListPendingDetectionRuns(ctx context.Context, serverID int64) ([]DetectionRun, error) {
	return r.queryDetectionRuns(ctx, detectionRunSelect+
		` WHERE server_id = ? AND state IN ('pending', 'running') ORDER BY requested_at ASC, id ASC`, serverID)
}

func (r *Repo) ListRecentDetectionRuns(ctx context.Context, serverID int64, limit int) ([]DetectionRun, error) {
	if limit <= 0 {
		limit = 10
	}
	return r.queryDetectionRuns(ctx, detectionRunSelect+
		` WHERE server_id = ? ORDER BY requested_at DESC, id DESC LIMIT ?`, serverID, limit)
}

func (r *Repo) queryDetectionRuns(ctx context.Context, query string, args ...any) ([]DetectionRun, error) {
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	runs := []DetectionRun{}
	for rows.Next() {
		run, err := scanDetectionRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (r *Repo) GetDetectionRun(ctx context.Context, runID int64) (DetectionRun, error) {
	return scanDetectionRun(r.DB.QueryRowContext(ctx, detectionRunSelect+` WHERE id = ?`, runID))
}

func (r *Repo) ClaimDetectionRun(ctx context.Context, runID int64, now time.Time) error {
	if _, err := r.DB.ExecContext(ctx,
		`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
		now.Unix(), runID); err != nil {
		return mapErr(err)
	}
	return nil
}

func (r *Repo) CompleteDetectionRun(ctx context.Context, runID int64, errMsg string, now time.Time) error {
	state := DetectionStateCompleted
	if errMsg != "" {
		state = DetectionStateFailed
	}
	if _, err := r.DB.ExecContext(ctx,
		`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
		state, errMsg, now.Unix(), runID); err != nil {
		return mapErr(err)
	}
	return nil
}

func (r *Repo) GetDetectionEpoch(ctx context.Context, serverID int64) (int64, error) {
	var epoch int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT epoch FROM server_detection_epochs WHERE server_id = ?`, serverID).Scan(&epoch)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, mapErr(err)
	}
	return epoch, nil
}

// FailStaleDetectionRuns moves pending/running runs older than the given
// horizon to the failed terminal state so the per-(server,type) active-run
// slot frees up and the rows become retention candidates.
func (r *Repo) FailStaleDetectionRuns(ctx context.Context, before time.Time) (int64, error) {
	now := r.CurrentTime()
	res, err := r.DB.ExecContext(ctx,
		`UPDATE detection_runs SET state = 'failed', error = ?, finished_at = ?
		 WHERE state IN ('pending', 'running')
		   AND COALESCE(NULLIF(started_at, 0), requested_at) < ?`,
		staleDetectionRunError, now.Unix(), before.Unix())
	if err != nil {
		return 0, mapErr(err)
	}
	return res.RowsAffected()
}

// DeleteOldDetectionRuns deletes up to batchSize terminal runs whose end time
// (finished_at, falling back to started_at/requested_at) precedes the cutoff.
func (r *Repo) DeleteOldDetectionRuns(ctx context.Context, before time.Time, batchSize int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM detection_runs WHERE id IN (
			SELECT id FROM detection_runs
			WHERE state IN ('completed', 'failed')
			  AND COALESCE(NULLIF(finished_at, 0), NULLIF(started_at, 0), requested_at) < ?
			LIMIT ?)`,
		before.Unix(), batchSize)
}

type IPDetectionResult struct {
	ServerID   int64
	Source     string
	IPVersion  string
	IP         string
	ASN        string
	ASOrg      string
	Country    string
	City       string
	IPType     string
	Native     string
	Latitude   float64
	Longitude  float64
	DetectedAt time.Time
}

func upsertIPDetectionRow(ctx context.Context, db execer, serverID int64, res IPDetectionResult, detectedAt time.Time) error {
	ipVersion := res.IPVersion
	if ipVersion == "" {
		ipVersion = "v4"
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO ip_detection_results
		 (server_id, source, ip_version, ip, asn, as_org, country, city, ip_type, native, latitude, longitude, detected_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (server_id, source, ip_version) DO UPDATE SET
		   ip = excluded.ip, asn = excluded.asn, as_org = excluded.as_org, country = excluded.country,
		   city = excluded.city, ip_type = excluded.ip_type, native = excluded.native,
		   latitude = excluded.latitude, longitude = excluded.longitude, detected_at = excluded.detected_at`,
		serverID, res.Source, ipVersion, res.IP, res.ASN, res.ASOrg, res.Country, res.City,
		res.IPType, res.Native, res.Latitude, res.Longitude, detectedAt.Unix())
	return mapErr(err)
}

func (r *Repo) UpsertIPDetectionResults(ctx context.Context, serverID int64, results []IPDetectionResult, detectedAt time.Time) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		for _, res := range results {
			if err := upsertIPDetectionRow(ctx, tx, serverID, res, detectedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// CompleteIPDetectionRun claims the run, stores the snapshots and moves the run
// to its terminal state in one transaction. It reports false when the run was
// already terminal, in which case nothing is written.
func (r *Repo) CompleteIPDetectionRun(ctx context.Context, run DetectionRun, results []IPDetectionResult, detectedAt time.Time, errMsg string, now time.Time) (bool, error) {
	terminal := DetectionStateCompleted
	if errMsg != "" {
		terminal = DetectionStateFailed
	}
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx,
			`SELECT state FROM detection_runs WHERE id = ?`, run.ID).Scan(&state); err != nil {
			return mapErr(err)
		}
		if state == DetectionStateCompleted || state == DetectionStateFailed {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
			now.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		if errMsg == "" {
			for _, res := range results {
				if err := upsertIPDetectionRow(ctx, tx, run.ServerID, res, detectedAt); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
			terminal, errMsg, detectedAt.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *Repo) ListIPDetectionResults(ctx context.Context, serverID int64) ([]IPDetectionResult, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT server_id, source, ip_version, ip, asn, as_org, country, city, ip_type, native, latitude, longitude, detected_at
		 FROM ip_detection_results WHERE server_id = ? ORDER BY source`, serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	results := []IPDetectionResult{}
	for rows.Next() {
		var res IPDetectionResult
		var detectedAt int64
		if err := rows.Scan(&res.ServerID, &res.Source, &res.IPVersion, &res.IP, &res.ASN, &res.ASOrg,
			&res.Country, &res.City, &res.IPType, &res.Native, &res.Latitude, &res.Longitude, &detectedAt); err != nil {
			return nil, mapErr(err)
		}
		res.DetectedAt = toTime(detectedAt)
		results = append(results, res)
	}
	return results, rows.Err()
}

type UnlockResult struct {
	ServerID   int64
	Platform   string
	Status     string
	Region     string
	DetectedAt time.Time
}

func upsertUnlockDetectionRow(ctx context.Context, db execer, serverID int64, res UnlockResult, detectedAt time.Time) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO unlock_detection_results (server_id, platform, status, region, detected_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (server_id, platform) DO UPDATE SET
		   status = excluded.status, region = excluded.region, detected_at = excluded.detected_at`,
		serverID, res.Platform, res.Status, res.Region, detectedAt.Unix())
	return mapErr(err)
}

func (r *Repo) UpsertUnlockDetectionResults(ctx context.Context, serverID int64, results []UnlockResult, detectedAt time.Time) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		for _, res := range results {
			if err := upsertUnlockDetectionRow(ctx, tx, serverID, res, detectedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// CompleteUnlockDetectionRun claims the run, stores the platform snapshots and
// moves the run to its terminal state in one transaction. It reports false when
// the run was already terminal, in which case nothing is written.
func (r *Repo) CompleteUnlockDetectionRun(ctx context.Context, run DetectionRun, results []UnlockResult, detectedAt time.Time, errMsg string, now time.Time) (bool, error) {
	terminal := DetectionStateCompleted
	if errMsg != "" {
		terminal = DetectionStateFailed
	}
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx,
			`SELECT state FROM detection_runs WHERE id = ?`, run.ID).Scan(&state); err != nil {
			return mapErr(err)
		}
		if state == DetectionStateCompleted || state == DetectionStateFailed {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
			now.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		if errMsg == "" {
			for _, res := range results {
				if err := upsertUnlockDetectionRow(ctx, tx, run.ServerID, res, detectedAt); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
			terminal, errMsg, detectedAt.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *Repo) ListUnlockDetectionResults(ctx context.Context, serverID int64) ([]UnlockResult, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT server_id, platform, status, region, detected_at
		 FROM unlock_detection_results WHERE server_id = ? ORDER BY platform`, serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	results := []UnlockResult{}
	for rows.Next() {
		var res UnlockResult
		var detectedAt int64
		if err := rows.Scan(&res.ServerID, &res.Platform, &res.Status, &res.Region, &detectedAt); err != nil {
			return nil, mapErr(err)
		}
		res.DetectedAt = toTime(detectedAt)
		results = append(results, res)
	}
	return results, rows.Err()
}

type BackRouteResult struct {
	ServerID   int64
	City       string
	Telecom    string
	Unicom     string
	Mobile     string
	DetectedAt time.Time
}

func upsertBackRouteDetectionRow(ctx context.Context, db execer, serverID int64, res BackRouteResult, detectedAt time.Time) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO backroute_detection_results (server_id, city, telecom, unicom, mobile, detected_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (server_id, city) DO UPDATE SET
		   telecom = excluded.telecom, unicom = excluded.unicom, mobile = excluded.mobile,
		   detected_at = excluded.detected_at`,
		serverID, res.City, res.Telecom, res.Unicom, res.Mobile, detectedAt.Unix())
	return mapErr(err)
}

func (r *Repo) UpsertBackRouteDetectionResults(ctx context.Context, serverID int64, results []BackRouteResult, detectedAt time.Time) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		for _, res := range results {
			if err := upsertBackRouteDetectionRow(ctx, tx, serverID, res, detectedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// CompleteBackRouteDetectionRun claims the run, stores the per-city snapshots
// and moves the run to its terminal state in one transaction. It reports false
// when the run was already terminal, in which case nothing is written.
func (r *Repo) CompleteBackRouteDetectionRun(ctx context.Context, run DetectionRun, results []BackRouteResult, detectedAt time.Time, errMsg string, now time.Time) (bool, error) {
	terminal := DetectionStateCompleted
	if errMsg != "" {
		terminal = DetectionStateFailed
	}
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx,
			`SELECT state FROM detection_runs WHERE id = ?`, run.ID).Scan(&state); err != nil {
			return mapErr(err)
		}
		if state == DetectionStateCompleted || state == DetectionStateFailed {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
			now.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		if errMsg == "" {
			for _, res := range results {
				if err := upsertBackRouteDetectionRow(ctx, tx, run.ServerID, res, detectedAt); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
			terminal, errMsg, detectedAt.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *Repo) ListBackRouteDetectionResults(ctx context.Context, serverID int64) ([]BackRouteResult, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT server_id, city, telecom, unicom, mobile, detected_at
		 FROM backroute_detection_results WHERE server_id = ?
		 ORDER BY CASE city WHEN 'shanghai' THEN 0 WHEN 'beijing' THEN 1 WHEN 'guangzhou' THEN 2 ELSE 3 END, city`,
		serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	results := []BackRouteResult{}
	for rows.Next() {
		var res BackRouteResult
		var detectedAt int64
		if err := rows.Scan(&res.ServerID, &res.City, &res.Telecom, &res.Unicom, &res.Mobile, &detectedAt); err != nil {
			return nil, mapErr(err)
		}
		res.DetectedAt = toTime(detectedAt)
		results = append(results, res)
	}
	return results, rows.Err()
}

type SNIResult struct {
	ServerID     int64
	Host         string
	Status       string
	TLSVersion   string
	ALPN         string
	HTTPStatus   int
	RedirectHost string
	CDN          string
	Notes        string
	RTTMS        float64
	DetectedAt   time.Time
}

func upsertSNIDetectionRow(ctx context.Context, db execer, serverID int64, res SNIResult, detectedAt time.Time) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO sni_detection_results
		 (server_id, host, status, tls_version, alpn, http_status, redirect_host, cdn, notes, rtt_ms, detected_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (server_id, host) DO UPDATE SET
		   status = excluded.status, tls_version = excluded.tls_version, alpn = excluded.alpn,
		   http_status = excluded.http_status, redirect_host = excluded.redirect_host,
		   cdn = excluded.cdn, notes = excluded.notes, rtt_ms = excluded.rtt_ms,
		   detected_at = excluded.detected_at`,
		serverID, res.Host, res.Status, res.TLSVersion, res.ALPN, res.HTTPStatus,
		res.RedirectHost, res.CDN, res.Notes, res.RTTMS, detectedAt.Unix())
	return mapErr(err)
}

func (r *Repo) UpsertSNIDetectionResults(ctx context.Context, serverID int64, results []SNIResult, detectedAt time.Time) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		for _, res := range results {
			if err := upsertSNIDetectionRow(ctx, tx, serverID, res, detectedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// CompleteSNIDetectionRun claims the run, stores the host snapshots and moves
// the run to its terminal state in one transaction. It reports false when the
// run was already terminal, in which case nothing is written.
func (r *Repo) CompleteSNIDetectionRun(ctx context.Context, run DetectionRun, results []SNIResult, detectedAt time.Time, errMsg string, now time.Time) (bool, error) {
	terminal := DetectionStateCompleted
	if errMsg != "" {
		terminal = DetectionStateFailed
	}
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx,
			`SELECT state FROM detection_runs WHERE id = ?`, run.ID).Scan(&state); err != nil {
			return mapErr(err)
		}
		if state == DetectionStateCompleted || state == DetectionStateFailed {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
			now.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		if errMsg == "" {
			for _, res := range results {
				if err := upsertSNIDetectionRow(ctx, tx, run.ServerID, res, detectedAt); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
			terminal, errMsg, detectedAt.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		applied = true
		return nil
	})
	return applied, err
}

type WarpProbeResult struct {
	AccountID  int64
	ServerID   *int64
	ServerName string
	Status     string
	WarpMode   string
	ExitIP     string
	Loc        string
	Colo       string
	RTTMS      float64
	Error      string
	CheckedAt  time.Time
}

func upsertWarpProbeRow(ctx context.Context, db execer, serverID int64, res WarpProbeResult, checkedAt time.Time) error {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM warp_accounts WHERE id = ?`, res.AccountID).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return mapErr(err)
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO warp_account_probes
		 (account_id, server_id, status, warp_mode, exit_ip, loc, colo, rtt_ms, error, checked_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (account_id) DO UPDATE SET
		   server_id = excluded.server_id, status = excluded.status, warp_mode = excluded.warp_mode,
		   exit_ip = excluded.exit_ip, loc = excluded.loc, colo = excluded.colo,
		   rtt_ms = excluded.rtt_ms, error = excluded.error, checked_at = excluded.checked_at`,
		res.AccountID, serverID, res.Status, res.WarpMode, res.ExitIP, res.Loc, res.Colo,
		res.RTTMS, res.Error, checkedAt.Unix())
	return mapErr(err)
}

// CompleteWarpDetectionRun claims the run, persists the account's latest probe
// snapshot (including detector-level failures when fallbackAccountID > 0), and
// moves the run to its terminal state in one transaction.
func (r *Repo) CompleteWarpDetectionRun(ctx context.Context, run DetectionRun, results []WarpProbeResult, fallbackAccountID int64, checkedAt time.Time, errMsg string, now time.Time) (bool, error) {
	terminal := DetectionStateCompleted
	if errMsg != "" {
		terminal = DetectionStateFailed
	}
	applied := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx,
			`SELECT state FROM detection_runs WHERE id = ?`, run.ID).Scan(&state); err != nil {
			return mapErr(err)
		}
		if state == DetectionStateCompleted || state == DetectionStateFailed {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = 'running', started_at = ? WHERE id = ? AND state = 'pending'`,
			now.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		if errMsg == "" {
			for _, res := range results {
				if err := upsertWarpProbeRow(ctx, tx, run.ServerID, res, checkedAt); err != nil {
					return err
				}
			}
		} else if fallbackAccountID > 0 {
			if err := upsertWarpProbeRow(ctx, tx, run.ServerID, WarpProbeResult{
				AccountID: fallbackAccountID,
				Status:    "fail",
				Error:     errMsg,
			}, checkedAt); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE detection_runs SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state IN ('pending', 'running')`,
			terminal, errMsg, checkedAt.Unix(), run.ID); err != nil {
			return mapErr(err)
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *Repo) ListWarpAccountProbes(ctx context.Context) (map[int64]WarpProbeResult, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT p.account_id, p.server_id, COALESCE(s.name, ''), p.status, p.warp_mode, p.exit_ip, p.loc, p.colo, p.rtt_ms, p.error, p.checked_at
		 FROM warp_account_probes p
		 LEFT JOIN servers s ON s.id = p.server_id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	probes := map[int64]WarpProbeResult{}
	for rows.Next() {
		var (
			res       WarpProbeResult
			serverID  sql.NullInt64
			checkedAt int64
		)
		if err := rows.Scan(&res.AccountID, &serverID, &res.ServerName, &res.Status, &res.WarpMode,
			&res.ExitIP, &res.Loc, &res.Colo, &res.RTTMS, &res.Error, &checkedAt); err != nil {
			return nil, mapErr(err)
		}
		if serverID.Valid {
			v := serverID.Int64
			res.ServerID = &v
		}
		res.CheckedAt = toTime(checkedAt)
		probes[res.AccountID] = res
	}
	return probes, rows.Err()
}

func (r *Repo) GetWarpAccountProbe(ctx context.Context, accountID int64) (*WarpProbeResult, error) {
	var (
		res       WarpProbeResult
		serverID  sql.NullInt64
		checkedAt int64
	)
	err := r.DB.QueryRowContext(ctx,
		`SELECT p.account_id, p.server_id, COALESCE(s.name, ''), p.status, p.warp_mode, p.exit_ip, p.loc, p.colo, p.rtt_ms, p.error, p.checked_at
		 FROM warp_account_probes p
		 LEFT JOIN servers s ON s.id = p.server_id
		 WHERE p.account_id = ?`, accountID).Scan(
		&res.AccountID, &serverID, &res.ServerName, &res.Status, &res.WarpMode,
		&res.ExitIP, &res.Loc, &res.Colo, &res.RTTMS, &res.Error, &checkedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if serverID.Valid {
		v := serverID.Int64
		res.ServerID = &v
	}
	res.CheckedAt = toTime(checkedAt)
	return &res, nil
}

func (r *Repo) ListActiveWarpProbeRuns(ctx context.Context) ([]DetectionRun, error) {
	return r.queryDetectionRuns(ctx, detectionRunSelect+
		` WHERE type = ? AND state IN ('pending', 'running') ORDER BY requested_at DESC, id DESC`, DetectionTypeWarp)
}

func (r *Repo) ListSNIDetectionResults(ctx context.Context, serverID int64) ([]SNIResult, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT server_id, host, status, tls_version, alpn, http_status, redirect_host, cdn, notes, rtt_ms, detected_at
		 FROM sni_detection_results WHERE server_id = ?
		 ORDER BY CASE status WHEN 'ok' THEN 0 WHEN 'warn' THEN 1 ELSE 2 END, rtt_ms, host`,
		serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	results := []SNIResult{}
	for rows.Next() {
		var res SNIResult
		var detectedAt int64
		if err := rows.Scan(&res.ServerID, &res.Host, &res.Status, &res.TLSVersion, &res.ALPN,
			&res.HTTPStatus, &res.RedirectHost, &res.CDN, &res.Notes, &res.RTTMS, &detectedAt); err != nil {
			return nil, mapErr(err)
		}
		res.DetectedAt = toTime(detectedAt)
		results = append(results, res)
	}
	return results, rows.Err()
}
