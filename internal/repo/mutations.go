package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type UserPatch struct {
	SetUsername         bool
	Username            string
	SetStatus           bool
	Status              string
	SetTransferEnable   bool
	TransferEnable      int64
	SetSpeedLimit       bool
	SpeedLimit          int64
	SetDeviceLimit      bool
	DeviceLimit         int64
	SetStartedAt        bool
	StartedAt           *time.Time
	SetExpiresAt        bool
	ExpiresAt           *time.Time
	SetTrafficResetMode bool
	TrafficResetMode    string
	SetTrafficSource    bool
	TrafficSource       string
}

func bumpRevisionExec(ctx context.Context, q execer, serverID int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO server_revisions (server_id, revision, updated_at) VALUES (?, 1, ?)
		 ON CONFLICT (server_id) DO UPDATE SET revision = revision + 1, updated_at = excluded.updated_at`,
		serverID, nowUnix())
	return mapErr(err)
}

func listServerIDsByUserExec(ctx context.Context, q execer, userID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT DISTINCT n.server_id FROM `+effectiveUserNodesSQL+` un JOIN nodes n ON n.id = un.node_id WHERE un.user_id = ?`, userID)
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

func listServerIDsByNodesExec(ctx context.Context, q execer, nodeIDs []int64) ([]int64, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx,
		`SELECT DISTINCT server_id FROM nodes WHERE id IN (`+inPlaceholders(len(nodeIDs))+`)`,
		int64Args(nodeIDs)...)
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

func unionInt64(a, b []int64) []int64 {
	seen := make(map[int64]bool, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, v := range append(append([]int64{}, a...), b...) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func (r *Repo) CreateUserWithNodes(ctx context.Context, n NewUser, nodeIDs []int64) (int64, error) {
	unique := dedupeInt64(nodeIDs)
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = insertUserExec(ctx, tx, n)
		if err != nil {
			return err
		}
		now := nowUnix()
		for _, nodeID := range unique {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)`, id, nodeID, now); err != nil {
				return mapErr(err)
			}
		}
		serverIDs, err := listServerIDsByNodesExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (r *Repo) UpdateUserAndBump(ctx context.Context, userID int64, p UserPatch) (User, error) {
	var u User
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := getUserExec(ctx, tx, userID)
		if err != nil {
			return err
		}

		now := time.Now()
		status := existing.Status
		if p.SetStatus {
			status = p.Status
		} else if p.SetExpiresAt {
			if p.ExpiresAt != nil && p.ExpiresAt.Before(now) {
				status = UserStatusExpired
			} else if existing.Status == UserStatusExpired && (p.ExpiresAt == nil || p.ExpiresAt.After(now)) {
				status = UserStatusActive
			}
		}
		startedAt := existing.StartedAt
		if p.SetStartedAt {
			startedAt = p.StartedAt
		}
		expiresAt := existing.ExpiresAt
		if p.SetExpiresAt {
			expiresAt = p.ExpiresAt
		}
		username := existing.Username
		if p.SetUsername {
			username = p.Username
		}
		resetMode := existing.TrafficResetMode
		recomputeReset := p.SetStartedAt && !sameInstant(startedAt, existing.StartedAt)
		if p.SetTrafficResetMode && p.TrafficResetMode != existing.TrafficResetMode {
			resetMode = p.TrafficResetMode
			recomputeReset = true
		}
		source := existing.TrafficSource
		if p.SetTrafficSource {
			source = p.TrafficSource
		}
		// Editing any template-covered field detaches the user from the
		// group template; explicit per-field patches win over a source flip.
		if p.SetTransferEnable || p.SetSpeedLimit || p.SetDeviceLimit || p.SetTrafficResetMode {
			source = TrafficSourceCustom
		}
		quota := existing.TransferEnable
		if p.SetTransferEnable {
			quota = p.TransferEnable
		}
		speedLimit := existing.SpeedLimit
		if p.SetSpeedLimit {
			speedLimit = p.SpeedLimit
		}
		deviceLimit := existing.DeviceLimit
		if p.SetDeviceLimit {
			deviceLimit = p.DeviceLimit
		}
		nextReset := existing.NextResetAt
		if source == TrafficSourceGroup {
			// Materialize the owning group's template over the fields.
			groupIDs, err := queryInt64s(ctx, tx, `SELECT group_id FROM user_groups WHERE user_id = ?`, userID)
			if err != nil {
				return err
			}
			if len(groupIDs) == 1 {
				t, err := groupTemplateExec(ctx, tx, groupIDs[0])
				if err != nil {
					return err
				}
				quota = t.TransferEnable
				speedLimit = t.SpeedLimit
				deviceLimit = t.DeviceLimit
				resetMode = t.TrafficResetMode
				if resetMode == TrafficResetNone {
					nextReset = nil
				} else if resetMode != existing.TrafficResetMode || recomputeReset || existing.NextResetAt == nil {
					nextReset = ComputeNextTrafficReset(resetMode, resetAnchor(startedAt, existing.CreatedAt), now)
				}
				recomputeReset = false
			} else {
				source = TrafficSourceCustom
			}
		}
		if recomputeReset {
			nextReset = ComputeNextTrafficReset(resetMode, resetAnchor(startedAt, existing.CreatedAt), now)
		}

		res, err := tx.ExecContext(ctx,
			`UPDATE users SET username = ?, status = ?, transfer_enable = ?, speed_limit = ?, device_limit = ?, traffic_reset_mode = ?, next_reset_at = ?, started_at = ?, expires_at = ?, updated_at = ?, traffic_source = ? WHERE id = ?`,
			username, status, quota, speedLimit, deviceLimit, resetMode, timeArg(nextReset), timeArg(startedAt), timeArg(expiresAt), nowUnix(), source, userID)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}

		affectsAgentConfig := p.SetStatus || p.SetTransferEnable || p.SetStartedAt || p.SetExpiresAt ||
			p.SetDeviceLimit || p.SetSpeedLimit || p.SetTrafficSource
		if !affectsAgentConfig {
			u, err = getUserExec(ctx, tx, userID)
			return err
		}

		serverIDs, err := listServerIDsByUserExec(ctx, tx, userID)
		if err != nil {
			return err
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
		}
		u, err = getUserExec(ctx, tx, userID)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (r *Repo) DeleteUserAndBump(ctx context.Context, userID int64) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		serverIDs, err := listServerIDsByUserExec(ctx, tx, userID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repo) ResetUserTrafficAndBump(ctx context.Context, userID int64) (User, error) {
	var u User
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := getUserExec(ctx, tx, userID)
		if err != nil {
			return err
		}
		now := nowUnix()
		nextReset := existing.NextResetAt
		if nextReset != nil && nextReset.Unix() <= now {
			nextReset = ComputeNextTrafficReset(existing.TrafficResetMode, resetAnchor(existing.StartedAt, existing.CreatedAt), time.Unix(now, 0))
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET u = 0, d = 0, last_reset_at = ?, reset_count = reset_count + 1, next_reset_at = ?, updated_at = ? WHERE id = ?`,
			now, timeArg(nextReset), now, userID); err != nil {
			return mapErr(err)
		}
		if resetBumpsAgents(existing) {
			serverIDs, err := listServerIDsByUserExec(ctx, tx, userID)
			if err != nil {
				return err
			}
			for _, serverID := range serverIDs {
				if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
					return err
				}
			}
		}
		u, err = getUserExec(ctx, tx, userID)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (r *Repo) SetUserNodesAndBump(ctx context.Context, userID int64, nodeIDs []int64) ([]int64, error) {
	unique := dedupeInt64(nodeIDs)
	mutated := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := getUserExec(ctx, tx, userID); err != nil {
			return err
		}
		current, err := queryInt64s(ctx, tx, `SELECT node_id FROM user_nodes WHERE user_id = ?`, userID)
		if err != nil {
			return err
		}
		changed := symmetricDiff(current, unique)
		if len(changed) == 0 {
			// No-op saves (e.g. a companion empty PUT /nodes next to a
			// custom-node save) must not bump the servers of this user's
			// group-inherited grants.
			return nil
		}
		mutated = true
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ?`, userID); err != nil {
			return mapErr(err)
		}
		now := nowUnix()
		for _, nodeID := range unique {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)`, userID, nodeID, now); err != nil {
				return mapErr(err)
			}
		}
		// Only the added/removed nodes' servers need to resync.
		return bumpServersOfNodesExec(ctx, tx, changed)
	})
	if err != nil {
		return nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return unique, nil
}

func (r *Repo) SetNodeUsersAndBump(ctx context.Context, nodeID int64, userIDs []int64) ([]int64, error) {
	unique := dedupeInt64(userIDs)
	mutated := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		serverID, err := nodeServerIDExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM user_nodes WHERE node_id = ?`, nodeID)
		if err != nil {
			return mapErr(err)
		}
		current := []int64{}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return mapErr(err)
			}
			current = append(current, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return mapErr(err)
		}
		rows.Close()

		currentSet := make(map[int64]bool, len(current))
		for _, id := range current {
			currentSet[id] = true
		}
		nextSet := make(map[int64]bool, len(unique))
		for _, id := range unique {
			nextSet[id] = true
		}

		removed := make([]int64, 0)
		for _, id := range current {
			if !nextSet[id] {
				removed = append(removed, id)
			}
		}
		added := make([]int64, 0)
		for _, id := range unique {
			if !currentSet[id] {
				added = append(added, id)
			}
		}
		if len(removed) == 0 && len(added) == 0 {
			return nil
		}
		mutated = true

		if len(removed) > 0 {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM user_nodes WHERE node_id = ? AND user_id IN (`+inPlaceholders(len(removed))+`)`,
				append([]any{nodeID}, int64Args(removed)...)...); err != nil {
				return mapErr(err)
			}
		}
		now := nowUnix()
		for _, id := range added {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)`, id, nodeID, now); err != nil {
				return mapErr(err)
			}
		}
		return bumpRevisionExec(ctx, tx, serverID)
	})
	if err != nil {
		return nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return unique, nil
}

// ErrChainTargetReferenced is returned when deleting a node that routing
// rulesets still reference as a managed exit (or a custom source referenced
// as a custom exit). Callers map it to 409.
var ErrChainTargetReferenced = errors.New("routing exit is still referenced by rulesets")

func (r *Repo) CreateNodeAndBump(ctx context.Context, n NewNode) (int64, error) {
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = insertNodeExec(ctx, tx, n)
		if err != nil {
			return err
		}
		return bumpRevisionExec(ctx, tx, n.ServerID)
	})
	if err != nil {
		return 0, err
	}
	BumpContentEpoch()
	return id, nil
}

// nodeServerIDExec resolves a node's owning server inside a transaction.
func nodeServerIDExec(ctx context.Context, q execer, nodeID int64) (int64, error) {
	var serverID int64
	err := q.QueryRowContext(ctx, `SELECT server_id FROM nodes WHERE id = ?`, nodeID).Scan(&serverID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return serverID, mapErr(err)
}

// bumpServersExec bumps every affected server revision exactly once.
func bumpServersExec(ctx context.Context, q execer, serverIDs ...int64) error {
	for _, serverID := range dedupeInt64(serverIDs) {
		if err := bumpRevisionExec(ctx, q, serverID); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) UpdateNodeAndBump(ctx context.Context, nodeID, serverID int64, address, name, protocol, ipv6Address string, ipv6Enabled bool, port int, settings string, secretEnc []byte, rate float64, tags string, status *string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		current, err := getNodeExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		nextStatus := current.Status
		if status != nil {
			nextStatus = *status
		}
		settings, err = prepareHopRange(ctx, tx, current.ServerID, nodeID, protocol, port, settings, nextStatus)
		if err != nil {
			return err
		}
		// Node spec changes are visible to every enabled ruleset targeting
		// this node as a managed exit (dial address, port, credentials), so
		// those rulesets' bound servers must resync too.
		referencingRulesets, err := queryInt64s(ctx, tx,
			`SELECT DISTINCT e.ruleset_id FROM routing_ruleset_exits e
			 JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
			 WHERE e.node_id = ?`, nodeID)
		if err != nil {
			return err
		}
		affected := []int64{serverID}
		if len(referencingRulesets) > 0 {
			boundServers, err := r.listRuleSetBoundServersExec(ctx, tx, referencingRulesets)
			if err != nil {
				return err
			}
			affected = append(affected, boundServers...)
		}

		if status != nil {
			res, err := tx.ExecContext(ctx,
				`UPDATE nodes SET address = ?, ipv6_enabled = ?, ipv6_address = ?, name = ?, protocol = ?, port = ?, protocol_settings = ?, secret_enc = ?, rate = ?, tags = ?, status = ?, updated_at = ? WHERE id = ?`,
				address, ipv6EnabledInt(ipv6Enabled), ipv6Address, name, protocol, port, settings, secretEnc, rate, tags, *status, nowUnix(), nodeID)
			if err != nil {
				return mapErr(err)
			}
			if rowsAffected(res) == 0 {
				return ErrNotFound
			}
		} else {
			res, err := tx.ExecContext(ctx,
				`UPDATE nodes SET address = ?, ipv6_enabled = ?, ipv6_address = ?, name = ?, protocol = ?, port = ?, protocol_settings = ?, secret_enc = ?, rate = ?, tags = ?, updated_at = ? WHERE id = ?`,
				address, ipv6EnabledInt(ipv6Enabled), ipv6Address, name, protocol, port, settings, secretEnc, rate, tags, nowUnix(), nodeID)
			if err != nil {
				return mapErr(err)
			}
			if rowsAffected(res) == 0 {
				return ErrNotFound
			}
		}
		return bumpServersExec(ctx, tx, affected...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// listRuleSetBoundServersExec returns the servers owning nodes bound to the
// given rulesets (transaction-scoped helper).
func (r *Repo) listRuleSetBoundServersExec(ctx context.Context, q execer, rulesetIDs []int64) ([]int64, error) {
	if len(rulesetIDs) == 0 {
		return nil, nil
	}
	servers := []int64{}
	for _, id := range rulesetIDs {
		rows, err := q.QueryContext(ctx,
			`SELECT DISTINCT n.server_id FROM routing_ruleset_nodes rn JOIN nodes n ON n.id = rn.node_id WHERE rn.ruleset_id = ?`, id)
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			var serverID int64
			if err := rows.Scan(&serverID); err != nil {
				rows.Close()
				return nil, mapErr(err)
			}
			servers = append(servers, serverID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, mapErr(err)
		}
		rows.Close()
	}
	return servers, nil
}

func (r *Repo) DeleteNodeAndBump(ctx context.Context, nodeID, serverID int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Re-check inside the write transaction: a node still referenced as a
		// routing exit must not be deleted (409 semantics); the FK on
		// routing_ruleset_exits would block it anyway.
		var ref int
		err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM routing_ruleset_exits WHERE node_id = ? LIMIT 1`, nodeID).Scan(&ref)
		switch {
		case err == nil:
			return ErrChainTargetReferenced
		case errors.Is(err, sql.ErrNoRows):
		default:
			return mapErr(err)
		}
		affectedUsers, err := queryInt64s(ctx, tx,
			`SELECT DISTINCT user_id FROM online_devices WHERE node_id = ?`, nodeID)
		if err != nil {
			return err
		}
		exitServers, err := queryInt64s(ctx, tx,
			`SELECT DISTINCT x.server_id
			 FROM routing_ruleset_nodes rn
			 JOIN routing_rulesets rs ON rs.id = rn.ruleset_id AND rs.enabled = 1
			 JOIN routing_ruleset_exits e ON e.ruleset_id = rs.id AND e.exit_type = 'managed'
			 JOIN nodes x ON x.id = e.node_id
			 WHERE rn.node_id = ?`, nodeID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, nodeID)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		for _, userID := range affectedUsers {
			if err := refreshOnlineCountExec(ctx, tx, userID); err != nil {
				return err
			}
		}
		bumpIDs := append([]int64{serverID}, exitServers...)
		return bumpServersExec(ctx, tx, bumpIDs...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) UpdateServerAndBump(ctx context.Context, id int64, name, status string, inventory ServerInventory) (Server, error) {
	var s Server
	var expiresAt any
	if inventory.ExpiresAt != nil {
		expiresAt = inventory.ExpiresAt.Unix()
	}
	configChanged := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := getServerExec(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE servers SET name = ?, status = ?, notes = ?, public_visible = ?, offline_notify = ?, ipv6 = ?, traffic_accounting = ?, traffic_reset_day = ?, billing_cycle = ?, ip = ?, region = ?, price_cents = ?, price_currency = ?, traffic_limit_bytes = ?, expires_at = ?, updated_at = ? WHERE id = ?`,
			name, status, inventory.Notes, inventory.PublicVisible, inventory.OfflineNotify, inventory.IPv6, inventory.TrafficAccounting, inventory.TrafficResetDay, inventory.BillingCycle, inventory.IP, inventory.Region, inventory.PriceCents, inventory.PriceCurrency, inventory.TrafficLimitBytes, expiresAt, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		backendChanged := inventory.HopBackend != "" && inventory.HopBackend != existing.HopBackend
		if backendChanged {
			if err := setHopBackend(ctx, tx, id, inventory.HopBackend); err != nil {
				return err
			}
		}
		if existing.Status != status || backendChanged {
			configChanged = true
			if err := bumpRevisionExec(ctx, tx, id); err != nil {
				return err
			}
		}
		if status == ServerStatusDisabled {
			if err := clearServerDevicesExec(ctx, tx, id); err != nil {
				return err
			}
		}
		s, err = getServerExec(ctx, tx, id)
		return err
	})
	if err != nil {
		return Server{}, err
	}
	if configChanged {
		BumpContentEpoch()
	}
	return s, nil
}

func (r *Repo) DeleteServerCascade(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Routing rulesets on other servers may target this server's nodes as
		// managed exits: the FK on routing_ruleset_exits.node_id would block
		// the node cascade. Drop those exit rows (the rules degrade to their
		// next rule / default / direct) and bump the affected rulesets' bound
		// servers so their agents resync. Exclude this server itself so we
		// never try to bump a deleted server.
		exitRows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT rn2.server_id
			 FROM routing_ruleset_exits e
			 JOIN nodes x ON x.id = e.node_id AND x.server_id = ?
			 JOIN routing_ruleset_nodes rn ON rn.ruleset_id = e.ruleset_id
			 JOIN nodes rn2 ON rn2.id = rn.node_id AND rn2.server_id != ?`, id, id)
		if err != nil {
			return mapErr(err)
		}
		referencing := []int64{}
		for exitRows.Next() {
			var serverID int64
			if err := exitRows.Scan(&serverID); err != nil {
				exitRows.Close()
				return mapErr(err)
			}
			referencing = append(referencing, serverID)
		}
		exitRows.Close()
		if err := exitRows.Err(); err != nil {
			return mapErr(err)
		}
		// Exit-target servers of enabled rulesets whose entry nodes lived on
		// this server also need a revision bump to drop stale relay credentials.
		relayTargets, err := queryInt64s(ctx, tx,
			`SELECT DISTINCT x.server_id
			 FROM nodes entry
			 JOIN routing_ruleset_nodes rn ON rn.node_id = entry.id
			 JOIN routing_rulesets rs ON rs.id = rn.ruleset_id AND rs.enabled = 1
			 JOIN routing_ruleset_exits e ON e.ruleset_id = rs.id AND e.exit_type = 'managed'
			 JOIN nodes x ON x.id = e.node_id AND x.server_id != ?
			 WHERE entry.server_id = ?`, id, id)
		if err != nil {
			return err
		}
		referencing = append(referencing, relayTargets...)
		if err := pruneServerExitRefsExec(ctx, tx, id); err != nil {
			return err
		}
		// The machine's WARP tunnel account returns to the pool unbound.
		if _, err := tx.ExecContext(ctx, `UPDATE warp_accounts SET server_id = NULL, updated_at = ? WHERE server_id = ?`, nowUnix(), id); err != nil {
			return mapErr(err)
		}

		deviceRows, err := tx.QueryContext(ctx, `SELECT DISTINCT user_id FROM online_devices WHERE server_id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		affectedUsers := []int64{}
		for deviceRows.Next() {
			var userID int64
			if err := deviceRows.Scan(&userID); err != nil {
				deviceRows.Close()
				return mapErr(err)
			}
			affectedUsers = append(affectedUsers, userID)
		}
		deviceRows.Close()
		if err := deviceRows.Err(); err != nil {
			return mapErr(err)
		}

		if err := setHopBackend(ctx, tx, id, ""); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM servers WHERE id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		for _, userID := range affectedUsers {
			if err := refreshOnlineCountExec(ctx, tx, userID); err != nil {
				return err
			}
		}
		for _, serverID := range dedupeInt64(referencing) {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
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
