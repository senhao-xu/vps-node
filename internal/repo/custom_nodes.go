package repo

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"vps-node/internal/db"
)

// Custom node sources: administrator-maintained external nodes merged into
// user subscriptions. They belong to no server/agent, never bump server
// revisions, and never participate in traffic or device accounting.

const (
	CustomNodeSourceLinks        = "links"
	CustomNodeSourceSubscription = "subscription"

	CustomNodeStatusActive   = "active"
	CustomNodeStatusDisabled = "disabled"

	MinCustomNodeAutoRefreshMinutes     = 5
	MaxCustomNodeAutoRefreshMinutes     = 43200
	DefaultCustomNodeAutoRefreshMinutes = 360
)

type CustomNode struct {
	ID                         int64
	Name                       string
	SourceType                 string
	UserAgent                  string
	InsecureSkipVerify         bool
	AutoRefreshEnabled         bool
	AutoRefreshIntervalMinutes int
	ContentEnc                 []byte
	CachedContent              string
	CachedUserinfo             string
	FetchedAt                  time.Time
	Status                     string
	CreatedAt                  time.Time
	UpdatedAt                  time.Time
}

type NewCustomNode struct {
	Name                       string
	SourceType                 string
	UserAgent                  string
	InsecureSkipVerify         bool
	AutoRefreshEnabled         bool
	AutoRefreshIntervalMinutes int
	ContentEnc                 []byte
	Status                     string
}

type UpdateCustomNodeParams struct {
	Name                       string
	ContentEnc                 []byte
	Status                     string
	UserAgent                  string
	InsecureSkipVerify         bool
	AutoRefreshEnabled         bool
	AutoRefreshIntervalMinutes int
	InvalidateCache            bool
}

const customNodeSelect = `SELECT id, name, source_type, content_enc, cached_content, cached_userinfo, fetched_at, status, created_at, updated_at, user_agent, insecure_skip_verify, auto_refresh_enabled, auto_refresh_interval_minutes FROM custom_nodes`

func customNodeFlagInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (r *Repo) CreateCustomNode(ctx context.Context, n NewCustomNode) (int64, error) {
	if n.Status == "" {
		n.Status = CustomNodeStatusActive
	}
	interval := n.AutoRefreshIntervalMinutes
	if interval <= 0 {
		interval = DefaultCustomNodeAutoRefreshMinutes
	}
	now := nowUnix()
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO custom_nodes (name, source_type, content_enc, status, created_at, updated_at, user_agent, insecure_skip_verify, auto_refresh_enabled, auto_refresh_interval_minutes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.Name, n.SourceType, n.ContentEnc, n.Status, now, now, n.UserAgent, customNodeFlagInt(n.InsecureSkipVerify), customNodeFlagInt(n.AutoRefreshEnabled), interval)
	if err != nil {
		return 0, mapErr(err)
	}
	BumpContentEpoch()
	return res.LastInsertId()
}

func (r *Repo) GetCustomNode(ctx context.Context, id int64) (CustomNode, error) {
	row := r.DB.QueryRowContext(ctx, customNodeSelect+` WHERE id = ?`, id)
	return scanCustomNode(row.Scan)
}

func (r *Repo) ListCustomNodes(ctx context.Context) ([]CustomNode, error) {
	rows, err := r.DB.QueryContext(ctx, customNodeSelect+` ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectCustomNodes(rows)
}

func (r *Repo) ListCustomNodesByIDs(ctx context.Context, ids []int64) ([]CustomNode, error) {
	if len(ids) == 0 {
		return []CustomNode{}, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := r.DB.QueryContext(ctx, customNodeSelect+` WHERE id IN (`+placeholders+`) ORDER BY id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectCustomNodes(rows)
}

// ListAutoRefreshCustomNodes returns active subscription sources with
// background auto-refresh enabled, ordered by id.
func (r *Repo) ListAutoRefreshCustomNodes(ctx context.Context) ([]CustomNode, error) {
	rows, err := r.DB.QueryContext(ctx,
		customNodeSelect+` WHERE source_type = ? AND status = ? AND auto_refresh_enabled = 1 ORDER BY id`,
		CustomNodeSourceSubscription, CustomNodeStatusActive)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectCustomNodes(rows)
}

// ListActiveCustomNodesByUser returns the active custom nodes authorized for
// the given user, ordered by id so subscription output is stable.
func (r *Repo) ListActiveCustomNodesByUser(ctx context.Context, userID int64) ([]CustomNode, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT c.id, c.name, c.source_type, c.content_enc, c.cached_content, c.cached_userinfo, c.fetched_at, c.status, c.created_at, c.updated_at, c.user_agent, c.insecure_skip_verify, c.auto_refresh_enabled, c.auto_refresh_interval_minutes
		 FROM custom_nodes c
		 JOIN `+effectiveUserCustomNodesSQL+` ucn ON ucn.custom_node_id = c.id
		 WHERE ucn.user_id = ? AND c.status = ? ORDER BY c.id`, userID, CustomNodeStatusActive)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectCustomNodes(rows)
}

// UpdateCustomNode applies a full edit. When ContentEnc is nil the stored
// content is kept; when it changes it is replaced. The fetch cache is
// invalidated only when ContentEnc changes or InvalidateCache is requested
// (e.g. User-Agent or TLS verification changes), never merely for toggling
// auto-refresh settings.
func (r *Repo) UpdateCustomNode(ctx context.Context, id int64, p UpdateCustomNodeParams) error {
	if err := updateCustomNodeExec(ctx, r.DB, id, p); err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// UpdateCustomNodeAndBump applies a full edit and bumps the revision of every
// server whose nodes chain through this source, in the SAME transaction so the
// agent re-render is atomic with the edit. Unknown id → ErrNotFound.
func (r *Repo) UpdateCustomNodeAndBump(ctx context.Context, id int64, p UpdateCustomNodeParams) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if err := updateCustomNodeExec(ctx, tx, id, p); err != nil {
			return err
		}
		return bumpServersChainingCustomNodeExec(ctx, tx, id)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func updateCustomNodeExec(ctx context.Context, q execer, id int64, p UpdateCustomNodeParams) error {
	interval := p.AutoRefreshIntervalMinutes
	if interval <= 0 {
		interval = DefaultCustomNodeAutoRefreshMinutes
	}
	sets := []string{
		"name = ?",
		"user_agent = ?",
		"insecure_skip_verify = ?",
		"auto_refresh_enabled = ?",
		"auto_refresh_interval_minutes = ?",
		"status = ?",
		"updated_at = ?",
	}
	args := []any{
		p.Name,
		p.UserAgent,
		customNodeFlagInt(p.InsecureSkipVerify),
		customNodeFlagInt(p.AutoRefreshEnabled),
		interval,
		p.Status,
		nowUnix(),
	}
	if p.ContentEnc != nil {
		sets = append(sets, "content_enc = ?")
		args = append(args, p.ContentEnc)
	}
	if p.ContentEnc != nil || p.InvalidateCache {
		sets = append(sets, "cached_content = ''", "cached_userinfo = ''", "fetched_at = 0")
	}
	args = append(args, id)
	res, err := q.ExecContext(ctx,
		`UPDATE custom_nodes SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrStaleCustomNodeCache is returned by UpdateCustomNodeCacheAndBump when its
// optimistic concurrency condition matched no row: a concurrent lazy fetch,
// background refresh, or admin edit already advanced (or deleted) the row past
// the caller's snapshot, so the caller's write must be skipped instead of
// clobbering the winner. Callers must treat it as "another writer won", never
// as a fetch failure.
var ErrStaleCustomNodeCache = errors.New("custom node cache update skipped: concurrent change")

// UpdateCustomNodeCacheAndBump stores a successful upstream fetch and — in the
// SAME transaction — bumps the revision of every server whose nodes chain
// through this source when the fetched content differs from prev's cache. The
// write is a compare-and-swap on the caller's snapshot (prev): it only lands
// while the row still carries exactly prev's edit stamp, stored content, fetch
// options, and fetch stamp (fetched_at = prev.FetchedAt, 0 = never fetched),
// so a slow fetch that raced a faster writer can never overwrite the winner or
// an admin edit. RowsAffected == 0 yields ErrStaleCustomNodeCache with the row
// left untouched. Lazy render fetches, the admin manual refresh, and the
// background auto-refresh worker all share this one method, so exactly one
// writer lands the cache and its bump.
func (r *Repo) UpdateCustomNodeCacheAndBump(ctx context.Context, id int64, prev CustomNode, content, userinfo string, fetchedAt int64) error {
	prevFetchedAt := int64(0)
	if !prev.FetchedAt.IsZero() {
		prevFetchedAt = prev.FetchedAt.Unix()
	}
	// Only refreshed content that actually differs from the previous cache
	// invalidates cached subscription bodies; silent no-op refreshes (the
	// common case for the background worker) must leave the epoch untouched.
	changed := content != prev.CachedContent
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE custom_nodes SET cached_content = ?, cached_userinfo = ?, fetched_at = ?
			 WHERE id = ? AND source_type = ? AND updated_at = ? AND content_enc = ?
			   AND user_agent = ? AND insecure_skip_verify = ? AND fetched_at = ?`,
			content, userinfo, fetchedAt,
			id, CustomNodeSourceSubscription, prev.UpdatedAt.Unix(), prev.ContentEnc,
			prev.UserAgent, customNodeFlagInt(prev.InsecureSkipVerify), prevFetchedAt)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrStaleCustomNodeCache
		}
		if changed {
			return bumpServersChainingCustomNodeExec(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed {
		BumpContentEpoch()
	}
	return nil
}

// UpdateCustomNodeCache stores the last successful upstream fetch and its
// canonicalized Subscription-Userinfo header (empty when absent/invalid).
// Failures here must not fail the subscription render that produced the content.
func (r *Repo) UpdateCustomNodeCache(ctx context.Context, id int64, content, userinfo string, fetchedAt int64) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE custom_nodes SET cached_content = ?, cached_userinfo = ?, fetched_at = ? WHERE id = ?`,
		content, userinfo, fetchedAt, id)
	return mapErr(err)
}

// RefreshCustomExitRevisions makes running agents fetch corrected routes on
// their next poll. Commit the marker and revision bumps together, once.
func (r *Repo) RefreshCustomExitRevisions(ctx context.Context) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES ('routing.custom_exit_version', '1', ?)
			 ON CONFLICT (key) DO NOTHING`, nowUnix())
		if err != nil {
			return mapErr(err)
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if inserted == 0 {
			return nil
		}
		return bumpServersChainingCustomNodeExec(ctx, tx, 0)
	})
}

// bumpServersChainingCustomNodeExec bumps, inside the caller's transaction,
// every server owning a node bound to a ruleset that references the source as
// a custom exit. A zero ID selects all custom exits for a renderer refresh.
func bumpServersChainingCustomNodeExec(ctx context.Context, q execer, customNodeID int64) error {
	query := `SELECT DISTINCT n.server_id
		 FROM routing_ruleset_exits e
		 JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
		 JOIN routing_ruleset_nodes rn ON rn.ruleset_id = e.ruleset_id
		 JOIN nodes n ON n.id = rn.node_id
		 WHERE e.custom_node_id IS NOT NULL`
	var args []any
	if customNodeID != 0 {
		query += " AND e.custom_node_id = ?"
		args = append(args, customNodeID)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return mapErr(err)
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return mapErr(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return mapErr(err)
	}
	// Close before the caller's revision writes: SQLite allows only one
	// statement at a time per connection.
	if err := rows.Close(); err != nil {
		return mapErr(err)
	}
	for _, serverID := range ids {
		if err := bumpRevisionExec(ctx, q, serverID); err != nil {
			return err
		}
	}
	return nil
}

type CustomNodeEntryOverride struct {
	CustomNodeID   int64
	EntryKey       string
	NameOverride   string
	ServerOverride string
	UpdatedAt      time.Time
}

func (r *Repo) ListCustomNodeEntryOverrides(ctx context.Context, customNodeID int64) (map[string]CustomNodeEntryOverride, error) {
	bySource, err := r.ListCustomNodeEntryOverridesByIDs(ctx, []int64{customNodeID})
	if err != nil {
		return nil, err
	}
	if overrides := bySource[customNodeID]; overrides != nil {
		return overrides, nil
	}
	return map[string]CustomNodeEntryOverride{}, nil
}

func (r *Repo) ListCustomNodeEntryOverridesByIDs(ctx context.Context, customNodeIDs []int64) (map[int64]map[string]CustomNodeEntryOverride, error) {
	unique := dedupeInt64(customNodeIDs)
	if len(unique) == 0 {
		return map[int64]map[string]CustomNodeEntryOverride{}, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(unique)), ",")
	args := make([]any, len(unique))
	for i, id := range unique {
		args[i] = id
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT custom_node_id, entry_key, name_override, server_override, updated_at
		 FROM custom_node_entry_overrides
		 WHERE custom_node_id IN (`+placeholders+`)
		 ORDER BY custom_node_id, entry_key`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := map[int64]map[string]CustomNodeEntryOverride{}
	for rows.Next() {
		var ov CustomNodeEntryOverride
		var updatedAt int64
		if err := rows.Scan(&ov.CustomNodeID, &ov.EntryKey, &ov.NameOverride, &ov.ServerOverride, &updatedAt); err != nil {
			return nil, mapErr(err)
		}
		ov.UpdatedAt = toTime(updatedAt)
		if out[ov.CustomNodeID] == nil {
			out[ov.CustomNodeID] = map[string]CustomNodeEntryOverride{}
		}
		out[ov.CustomNodeID][ov.EntryKey] = ov
	}
	return out, rows.Err()
}

// UpsertCustomNodeEntryOverride saves per-entry display name and/or server
// overrides. When both overrides are empty the row is removed instead of
// storing a no-op entry.
func (r *Repo) UpsertCustomNodeEntryOverride(ctx context.Context, customNodeID int64, entryKey, nameOverride, serverOverride string) error {
	if nameOverride == "" && serverOverride == "" {
		return r.DeleteCustomNodeEntryOverride(ctx, customNodeID, entryKey)
	}
	_, err := r.DB.ExecContext(ctx,
		`INSERT INTO custom_node_entry_overrides (custom_node_id, entry_key, name_override, server_override, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (custom_node_id, entry_key) DO UPDATE SET
		     name_override = excluded.name_override,
		     server_override = excluded.server_override,
		     updated_at = excluded.updated_at`,
		customNodeID, entryKey, nameOverride, serverOverride, nowUnix())
	return mapErr(err)
}

func (r *Repo) DeleteCustomNodeEntryOverride(ctx context.Context, customNodeID int64, entryKey string) error {
	_, err := r.DB.ExecContext(ctx,
		`DELETE FROM custom_node_entry_overrides WHERE custom_node_id = ? AND entry_key = ?`,
		customNodeID, entryKey)
	return mapErr(err)
}

// UpsertCustomNodeEntryOverrideAndBump saves a per-entry override and bumps
// the revision of every chained server in the SAME transaction. When the
// parent custom node has been concurrently deleted (missing row or failed FK)
// the write surfaces as ErrNotFound so the handler answers 404, never a 500.
func (r *Repo) UpsertCustomNodeEntryOverrideAndBump(ctx context.Context, customNodeID int64, entryKey, nameOverride, serverOverride string) error {
	return r.SaveCustomNodeEntryOverrideAndBump(ctx, customNodeID, entryKey, "", nameOverride, serverOverride)
}

// SaveCustomNodeEntryOverrideAndBump retires the earlier row atomically so
// resetting a renamed entry cannot make its previous override reappear.
func (r *Repo) SaveCustomNodeEntryOverrideAndBump(ctx context.Context, customNodeID int64, entryKey, previousKey, nameOverride, serverOverride string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Deterministic existence check inside the tx: a concurrent delete must
		// map to 404 not_found instead of a raw FOREIGN KEY constraint error.
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM custom_nodes WHERE id = ?`, customNodeID).Scan(&one); err != nil {
			return mapErr(err)
		}
		if previousKey != "" && previousKey != entryKey {
			if _, err := tx.ExecContext(ctx, `DELETE FROM custom_node_entry_overrides WHERE custom_node_id = ? AND entry_key = ?`, customNodeID, previousKey); err != nil {
				return mapErr(err)
			}
		}
		if err := upsertCustomNodeEntryOverrideExec(ctx, tx, customNodeID, entryKey, nameOverride, serverOverride); err != nil {
			if db.IsFKViolation(err) {
				return ErrNotFound
			}
			return err
		}
		return bumpServersChainingCustomNodeExec(ctx, tx, customNodeID)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// DeleteCustomNodeEntryOverrideAndBump removes a per-entry override (idempotent)
// and bumps the revision of every chained server in the SAME transaction.
func (r *Repo) DeleteCustomNodeEntryOverrideAndBump(ctx context.Context, customNodeID int64, entryKey string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM custom_node_entry_overrides WHERE custom_node_id = ? AND entry_key = ?`,
			customNodeID, entryKey); err != nil {
			return mapErr(err)
		}
		return bumpServersChainingCustomNodeExec(ctx, tx, customNodeID)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func upsertCustomNodeEntryOverrideExec(ctx context.Context, q execer, customNodeID int64, entryKey, nameOverride, serverOverride string) error {
	if nameOverride == "" && serverOverride == "" {
		_, err := q.ExecContext(ctx,
			`DELETE FROM custom_node_entry_overrides WHERE custom_node_id = ? AND entry_key = ?`,
			customNodeID, entryKey)
		return mapErr(err)
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO custom_node_entry_overrides (custom_node_id, entry_key, name_override, server_override, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (custom_node_id, entry_key) DO UPDATE SET
		     name_override = excluded.name_override,
		     server_override = excluded.server_override,
		     updated_at = excluded.updated_at`,
		customNodeID, entryKey, nameOverride, serverOverride, nowUnix())
	return mapErr(err)
}

func (r *Repo) DeleteCustomNode(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Re-check inside the write transaction: a source still referenced as
		// a routing exit must not be deleted (409 semantics).
		var ref int
		txErr := tx.QueryRowContext(ctx,
			`SELECT 1 FROM routing_ruleset_exits WHERE custom_node_id = ? LIMIT 1`, id).Scan(&ref)
		switch {
		case txErr == nil:
			return ErrChainTargetReferenced
		case errors.Is(txErr, sql.ErrNoRows):
		default:
			return mapErr(txErr)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM custom_nodes WHERE id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// --- user_custom_nodes authorization (mirrors user_nodes.go semantics) ---

func (r *Repo) SetUserCustomNodes(ctx context.Context, userID int64, customNodeIDs []int64) error {
	unique := dedupeInt64(customNodeIDs)
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_custom_nodes WHERE user_id = ?`, userID); err != nil {
			return mapErr(err)
		}
		now := nowUnix()
		for _, customNodeID := range unique {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_custom_nodes (user_id, custom_node_id, created_at) VALUES (?, ?, ?)`,
				userID, customNodeID, now); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) AuthorizeUserCustomNode(ctx context.Context, userID, customNodeID int64) error {
	_, err := r.DB.ExecContext(ctx,
		`INSERT INTO user_custom_nodes (user_id, custom_node_id, created_at) VALUES (?, ?, ?)
		 ON CONFLICT (user_id, custom_node_id) DO NOTHING`,
		userID, customNodeID, nowUnix())
	if err != nil {
		return mapErr(err)
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) RevokeUserCustomNode(ctx context.Context, userID, customNodeID int64) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM user_custom_nodes WHERE user_id = ? AND custom_node_id = ?`, userID, customNodeID)
	if err != nil {
		return mapErr(err)
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) ListCustomNodeIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT custom_node_id FROM user_custom_nodes WHERE user_id = ? ORDER BY custom_node_id`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListCustomNodeEntryKeysByUser returns the per-source entry-key whitelists
// authorized for a user. Sources without a whitelist (meaning every entry is
// allowed) are omitted, so a missing key must be treated as "all entries".
func (r *Repo) ListCustomNodeEntryKeysByUser(ctx context.Context, userID int64) (map[int64]map[string]struct{}, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT custom_node_id, entry_key FROM user_custom_node_entries WHERE user_id = ? ORDER BY custom_node_id, entry_key`,
		userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	entries := map[int64]map[string]struct{}{}
	for rows.Next() {
		var customNodeID int64
		var entryKey string
		if err := rows.Scan(&customNodeID, &entryKey); err != nil {
			return nil, mapErr(err)
		}
		if entries[customNodeID] == nil {
			entries[customNodeID] = map[string]struct{}{}
		}
		entries[customNodeID][entryKey] = struct{}{}
	}
	return entries, rows.Err()
}

// SetUserCustomNodesAndEntries replaces a user's whole custom-node
// authorization in one transaction: the authorized source set plus the
// per-source entry-key whitelists. A source without a non-empty whitelist
// allows every one of its entries. Entry keys are validated by the caller;
// this method only drops blanks and duplicates.
func (r *Repo) SetUserCustomNodesAndEntries(ctx context.Context, userID int64, customNodeIDs []int64, entries map[int64][]string) error {
	unique := dedupeInt64(customNodeIDs)
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_custom_nodes WHERE user_id = ?`, userID); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_custom_node_entries WHERE user_id = ?`, userID); err != nil {
			return mapErr(err)
		}
		now := nowUnix()
		for _, customNodeID := range unique {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_custom_nodes (user_id, custom_node_id, created_at) VALUES (?, ?, ?)`,
				userID, customNodeID, now); err != nil {
				return mapErr(err)
			}
		}
		// Whitelists only make sense for an authorized source; an entry for an
		// unauthorized id is ignored rather than written as an orphan.
		for _, customNodeID := range unique {
			for _, entryKey := range dedupeStrings(entries[customNodeID]) {
				if entryKey == "" {
					continue
				}
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO user_custom_node_entries (user_id, custom_node_id, entry_key, created_at) VALUES (?, ?, ?, ?)`,
					userID, customNodeID, entryKey, now); err != nil {
					return mapErr(err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func dedupeStrings(values []string) []string {
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	out := make([]string, 0, len(sorted))
	for i, v := range sorted {
		if i > 0 && v == sorted[i-1] {
			continue
		}
		out = append(out, v)
	}
	return out
}

func collectCustomNodes(rows *sql.Rows) ([]CustomNode, error) {
	defer rows.Close()
	nodes := []CustomNode{}
	for rows.Next() {
		n, err := scanCustomNode(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func scanCustomNode(scan func(dest ...any) error) (CustomNode, error) {
	var n CustomNode
	var contentEnc []byte
	var fetchedAt, createdAt, updatedAt int64
	var insecureSkipVerify, autoRefreshEnabled int
	err := scan(&n.ID, &n.Name, &n.SourceType, &contentEnc, &n.CachedContent, &n.CachedUserinfo, &fetchedAt, &n.Status, &createdAt, &updatedAt, &n.UserAgent, &insecureSkipVerify, &autoRefreshEnabled, &n.AutoRefreshIntervalMinutes)
	if err != nil {
		return CustomNode{}, mapErr(err)
	}
	n.ContentEnc = contentEnc
	n.InsecureSkipVerify = insecureSkipVerify != 0
	n.AutoRefreshEnabled = autoRefreshEnabled != 0
	if fetchedAt > 0 {
		n.FetchedAt = toTime(fetchedAt)
	}
	n.CreatedAt = toTime(createdAt)
	n.UpdatedAt = toTime(updatedAt)
	return n, nil
}
