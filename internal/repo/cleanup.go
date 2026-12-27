package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (r *Repo) DeleteTrafficRecordsBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM traffic_records WHERE id IN (SELECT id FROM traffic_records WHERE created_at < ? LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteExpiredAdminSessionsBatch(ctx context.Context, now time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM admin_sessions WHERE rowid IN (SELECT rowid FROM admin_sessions WHERE expires_at < ? LIMIT ?)`,
		now.Unix(), limit)
}

func (r *Repo) DeleteTrafficBatchesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	// Keep each agent's highest accepted sequence and its ACK even after a
	// long disconnect. A lost ACK can leave that batch pending indefinitely.
	return r.execDeleteBatch(ctx,
		`DELETE FROM traffic_batches WHERE rowid IN (
			SELECT b.rowid FROM traffic_batches b WHERE b.received_at < ?
			AND EXISTS (SELECT 1 FROM traffic_batches newer WHERE newer.agent_id = b.agent_id AND newer.seq > b.seq)
			LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteDeviceBatchesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	// Keep each agent's highest accepted sequence so a lost ACK after a long
	// idle/disconnect window still deduplicates cleanly on replay.
	return r.execDeleteBatch(ctx,
		`DELETE FROM device_batches WHERE rowid IN (
			SELECT b.rowid FROM device_batches b WHERE b.received_at < ?
			AND EXISTS (SELECT 1 FROM device_batches newer WHERE newer.agent_id = b.agent_id AND newer.seq > b.seq)
			LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteSubscriptionAccessBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx, `DELETE FROM subscription_access WHERE id IN (SELECT id FROM subscription_access WHERE at < ? LIMIT ?)`, cutoff.Unix(), limit)
}

func (r *Repo) DeleteVisitRecordsBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM visit_records WHERE id IN (SELECT id FROM visit_records WHERE created_at < ? LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteVisitDailyDomainsBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM visit_daily_domains WHERE rowid IN (SELECT rowid FROM visit_daily_domains WHERE day < ? LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteVisitBatchesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	// Keep each agent's highest accepted sequence so a lost ACK after a long
	// idle/disconnect window still deduplicates cleanly on replay.
	return r.execDeleteBatch(ctx,
		`DELETE FROM visit_batches WHERE rowid IN (
			SELECT b.rowid FROM visit_batches b WHERE b.received_at < ?
			AND EXISTS (SELECT 1 FROM visit_batches newer WHERE newer.agent_id = b.agent_id AND newer.seq > b.seq)
			LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteServerSamplesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM server_samples WHERE (server_id, at) IN (
			SELECT server_id, at FROM server_samples WHERE at < ? LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) DeleteHealthSamplesBatch(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM health_samples WHERE (node_id, at) IN (
			SELECT node_id, at FROM health_samples WHERE at < ? LIMIT ?)`,
		cutoff.Unix(), limit)
}

func (r *Repo) CountTrafficRecords(ctx context.Context) (int64, error) {
	return r.execCount(ctx, `SELECT COUNT(*) FROM traffic_records`)
}

// TrafficRecordsCapCutoffID returns the id of the newest traffic_records row
// beyond the keep-newest cap, or ok=false when the table is already within cap.
// Resolving this boundary once per sweep keeps multi-batch cap enforcement
// O(excess) instead of repeating an O(keep) DESC OFFSET scan per batch.
func (r *Repo) TrafficRecordsCapCutoffID(ctx context.Context, keep int64) (int64, bool, error) {
	var cutoff int64
	offset := keep
	if offset < 0 {
		offset = 0
	}
	err := r.DB.QueryRowContext(ctx,
		`SELECT id FROM traffic_records ORDER BY id DESC LIMIT 1 OFFSET ?`, offset).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, mapErr(err)
	}
	return cutoff, true, nil
}

// DeleteTrafficRecordsUpToIDBatch deletes up to limit rows with id <= cutoffID
// in ascending id order.
func (r *Repo) DeleteTrafficRecordsUpToIDBatch(ctx context.Context, cutoffID, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM traffic_records WHERE id IN (SELECT id FROM traffic_records WHERE id <= ? ORDER BY id LIMIT ?)`,
		cutoffID, limit)
}

// DeleteTrafficRecordsBeyondCap deletes up to limit of the oldest rows beyond
// the keep-newest cap. The boundary is resolved once per call via a primary-key
// DESC seek (the id of the newest row to delete), so each batch deletes by an
// indexed id range instead of scanning OFFSET rows.
func (r *Repo) DeleteTrafficRecordsBeyondCap(ctx context.Context, keep, limit int64) (int64, error) {
	cutoff, ok, err := r.TrafficRecordsCapCutoffID(ctx, keep)
	if err != nil || !ok {
		return 0, err
	}
	return r.DeleteTrafficRecordsUpToIDBatch(ctx, cutoff, limit)
}

func (r *Repo) CountVisitRecords(ctx context.Context) (int64, error) {
	return r.execCount(ctx, `SELECT COUNT(*) FROM visit_records`)
}

// VisitRecordsCapCutoffID returns the id of the newest visit_records row
// beyond the keep-newest cap, or ok=false when the table is already within cap.
func (r *Repo) VisitRecordsCapCutoffID(ctx context.Context, keep int64) (int64, bool, error) {
	var cutoff int64
	offset := keep
	if offset < 0 {
		offset = 0
	}
	err := r.DB.QueryRowContext(ctx,
		`SELECT id FROM visit_records ORDER BY id DESC LIMIT 1 OFFSET ?`, offset).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, mapErr(err)
	}
	return cutoff, true, nil
}

// DeleteVisitRecordsUpToIDBatch deletes up to limit visit_records rows with
// id <= cutoffID in ascending id order.
func (r *Repo) DeleteVisitRecordsUpToIDBatch(ctx context.Context, cutoffID, limit int64) (int64, error) {
	return r.execDeleteBatch(ctx,
		`DELETE FROM visit_records WHERE id IN (SELECT id FROM visit_records WHERE id <= ? ORDER BY id LIMIT ?)`,
		cutoffID, limit)
}

// Optimize runs SQLite's lightweight PRAGMA optimize to refresh query-planner
// statistics after retention sweeps.
func (r *Repo) Optimize(ctx context.Context) error {
	_, err := r.DB.ExecContext(ctx, `PRAGMA optimize`)
	return mapErr(err)
}

func (r *Repo) execCount(ctx context.Context, query string) (int64, error) {
	var n int64
	if err := r.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

func (r *Repo) execDeleteBatch(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := r.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.RowsAffected()
}
