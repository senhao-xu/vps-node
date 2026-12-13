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
				nextReset = ComputeNextTrafficReset(resetMode, resetAnchor(startedAt, existing.CreatedAt), now)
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

// ErrInvalidChainTarget is returned when a chain exit reference is missing,
// disabled, self-referential, or would close a cycle. Callers map it to 422.
var ErrInvalidChainTarget = errors.New("invalid chain target")

// ErrChainTargetReferenced is returned when deleting a chain exit that entry
// nodes still reference. Callers map it to 409.
var ErrChainTargetReferenced = errors.New("chain target is still referenced by entry nodes")

func (r *Repo) CreateNodeAndBump(ctx context.Context, n NewNode) (int64, error) {
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = createNodeExec(ctx, tx, n)
		if err != nil {
			return err
		}
		serverIDs := []int64{n.ServerID}
		if n.ChainNodeID != nil {
			exitServerID, err := nodeServerIDExec(ctx, tx, *n.ChainNodeID)
			if err != nil {
				return err
			}
			serverIDs = append(serverIDs, exitServerID)
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return 0, err
	}
	BumpContentEpoch()
	return id, nil
}

// createNodeExec validates chain exit references and inserts the node inside
// the caller's transaction, without touching server revisions.
func createNodeExec(ctx context.Context, q execer, n NewNode) (int64, error) {
	if n.ChainNodeID != nil {
		if err := validateChainTargetExec(ctx, q, 0, *n.ChainNodeID); err != nil {
			return 0, err
		}
	}
	if n.ChainCustomNodeID != nil {
		if err := validateCustomChainTargetExec(ctx, q, *n.ChainCustomNodeID); err != nil {
			return 0, err
		}
	}
	if n.ChainWarpAccountID != nil {
		if err := validateWarpChainTargetExec(ctx, q, 0, *n.ChainWarpAccountID); err != nil {
			return 0, err
		}
	}
	return insertNodeExec(ctx, q, n)
}

// validateChainTargetExec verifies a managed chain exit inside the caller's
// transaction: the target must exist, be active, and not close a chain loop.
// Every rejection surfaces as ErrInvalidChainTarget.
func validateChainTargetExec(ctx context.Context, q execer, nodeID, chainNodeID int64) error {
	target, err := validateNodeChainExec(ctx, q, nodeID, chainNodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrChainCycle) {
			return ErrInvalidChainTarget
		}
		return err
	}
	if target.Status != NodeStatusActive {
		return ErrInvalidChainTarget
	}
	return nil
}

// validateCustomChainTargetExec verifies an external chain exit inside the
// caller's transaction: the source must exist and be active.
func validateCustomChainTargetExec(ctx context.Context, q execer, customNodeID int64) error {
	var status string
	err := q.QueryRowContext(ctx, `SELECT status FROM custom_nodes WHERE id = ?`, customNodeID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidChainTarget
	}
	if err != nil {
		return mapErr(err)
	}
	if status != CustomNodeStatusActive {
		return ErrInvalidChainTarget
	}
	return nil
}

// validateWarpChainTargetExec verifies a WARP chain exit inside the caller's
// transaction: the account must exist and not be bound to another node. A
// paused account binds fine and fail-closes at runtime by design (D6).
func validateWarpChainTargetExec(ctx context.Context, q execer, nodeID, accountID int64) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM warp_accounts WHERE id = ?`, accountID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidChainTarget
	}
	if err != nil {
		return mapErr(err)
	}
	var existingNodeID int64
	err = q.QueryRowContext(ctx, `SELECT id FROM nodes WHERE chain_warp_account_id = ? LIMIT 1`, accountID).Scan(&existingNodeID)
	if err == nil && existingNodeID != nodeID {
		return ErrWarpAccountBound
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return mapErr(err)
	}
	return nil
}

// validateNodeChainExec is the transaction-capable walk behind ValidateNodeChain.
func validateNodeChainExec(ctx context.Context, q execer, nodeID, chainNodeID int64) (Node, error) {
	target, err := getNodeExec(ctx, q, chainNodeID)
	if err != nil {
		return Node{}, err
	}
	if nodeID != 0 && chainNodeID == nodeID {
		return target, ErrChainCycle
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&total); err != nil {
		return target, mapErr(err)
	}
	current := target
	for step := int64(0); step <= total; step++ {
		if current.ChainNodeID == nil {
			return target, nil
		}
		next, err := getNodeExec(ctx, q, *current.ChainNodeID)
		if err != nil {
			// A dangling reference cannot close a loop on nodeID.
			return target, nil
		}
		if nodeID != 0 && next.ID == nodeID {
			return target, ErrChainCycle
		}
		current = next
	}
	// Walked further than the number of nodes: a pre-existing loop.
	return target, ErrChainCycle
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

// chainTargetServerIDExec resolves the server owning the node's current chain
// exit (nil when the node is unlinked).
func chainTargetServerIDExec(ctx context.Context, q execer, nodeID int64) (*int64, error) {
	var serverID sql.NullInt64
	err := q.QueryRowContext(ctx,
		`SELECT x.server_id FROM nodes n JOIN nodes x ON x.id = n.chain_node_id WHERE n.id = ?`, nodeID).Scan(&serverID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if !serverID.Valid {
		return nil, nil
	}
	return &serverID.Int64, nil
}

// chainReferencingServerIDsExec lists the servers owning nodes that chain to
// nodeID; their configs embed nodeID as an exit and must refresh whenever the
// exit node changes.
func chainReferencingServerIDsExec(ctx context.Context, q execer, nodeID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT server_id FROM nodes WHERE chain_node_id = ?`, nodeID)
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

// bumpServersExec bumps every affected server revision exactly once.
func bumpServersExec(ctx context.Context, q execer, serverIDs ...int64) error {
	for _, serverID := range dedupeInt64(serverIDs) {
		if err := bumpRevisionExec(ctx, q, serverID); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) UpdateNodeAndBump(ctx context.Context, nodeID, serverID int64, address, name, protocol, ipv6Address string, ipv6Enabled bool, port int, settings string, secretEnc []byte, rate float64, tags string, chainNodeID *int64, chainCustomNodeID *int64, chainCustomEntryKey string, chainWarpAccountID *int64, status *string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Chain exit references are re-validated inside the write transaction
		// so a concurrent disable/delete of the target cannot slip past the
		// handler's pre-check. Unlinking (nil) needs no validation, and an
		// unchanged target is skipped too: validation only guards newly added
		// or rewired references, so admins can still edit or disable an entry
		// node after its exit was deactivated.
		current, err := getNodeExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		chainChanged := chainNodeID != nil && (current.ChainNodeID == nil || *current.ChainNodeID != *chainNodeID)
		if chainChanged {
			if err := validateChainTargetExec(ctx, tx, nodeID, *chainNodeID); err != nil {
				return err
			}
		}
		customChanged := chainCustomNodeID != nil && (current.ChainCustomNodeID == nil || *current.ChainCustomNodeID != *chainCustomNodeID)
		if customChanged {
			if err := validateCustomChainTargetExec(ctx, tx, *chainCustomNodeID); err != nil {
				return err
			}
		}
		warpChanged := chainWarpAccountID != nil && (current.ChainWarpAccountID == nil || *current.ChainWarpAccountID != *chainWarpAccountID)
		if warpChanged {
			if err := validateWarpChainTargetExec(ctx, tx, nodeID, *chainWarpAccountID); err != nil {
				return err
			}
		}
		// Chain writes/rewires and exit-node changes affect both ends: bump
		// the owning server, both chain-target servers, and every server
		// whose nodes chain through this node. An external custom exit has no
		// owning server, so only the entry node's own server is affected —
		// same for a WARP exit (the account has no owning server).
		affected := []int64{serverID}
		oldExitServer, err := chainTargetServerIDExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		if oldExitServer != nil {
			affected = append(affected, *oldExitServer)
		}
		if chainNodeID != nil {
			newExitServer, err := nodeServerIDExec(ctx, tx, *chainNodeID)
			if err != nil {
				return err
			}
			affected = append(affected, newExitServer)
		}
		referencing, err := chainReferencingServerIDsExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		affected = append(affected, referencing...)

		if status != nil {
			res, err := tx.ExecContext(ctx,
				`UPDATE nodes SET address = ?, ipv6_enabled = ?, ipv6_address = ?, name = ?, protocol = ?, port = ?, protocol_settings = ?, secret_enc = ?, rate = ?, tags = ?, chain_node_id = ?, chain_custom_node_id = ?, chain_custom_entry_key = ?, chain_warp_account_id = ?, status = ?, updated_at = ? WHERE id = ?`,
				address, ipv6EnabledInt(ipv6Enabled), ipv6Address, name, protocol, port, settings, secretEnc, rate, tags, chainNodeID, chainCustomNodeID, chainCustomEntryKey, chainWarpAccountID, *status, nowUnix(), nodeID)
			if err != nil {
				return mapErr(err)
			}
			if rowsAffected(res) == 0 {
				return ErrNotFound
			}
		} else {
			res, err := tx.ExecContext(ctx,
				`UPDATE nodes SET address = ?, ipv6_enabled = ?, ipv6_address = ?, name = ?, protocol = ?, port = ?, protocol_settings = ?, secret_enc = ?, rate = ?, tags = ?, chain_node_id = ?, chain_custom_node_id = ?, chain_custom_entry_key = ?, chain_warp_account_id = ?, updated_at = ? WHERE id = ?`,
				address, ipv6EnabledInt(ipv6Enabled), ipv6Address, name, protocol, port, settings, secretEnc, rate, tags, chainNodeID, chainCustomNodeID, chainCustomEntryKey, chainWarpAccountID, nowUnix(), nodeID)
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

func (r *Repo) DeleteNodeAndBump(ctx context.Context, nodeID, serverID int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Re-check inside the write transaction: a node that is still the
		// chain exit of an entry node must not be deleted (409 semantics).
		var ref int
		err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM nodes WHERE chain_node_id = ? LIMIT 1`, nodeID).Scan(&ref)
		switch {
		case err == nil:
			return ErrChainTargetReferenced
		case errors.Is(err, sql.ErrNoRows):
		default:
			return mapErr(err)
		}
		// Removing a chained entry node drops the relay pseudo user from its
		// exit server's inbounds, so the exit server must resync too.
		affected := []int64{serverID}
		exitServer, err := chainTargetServerIDExec(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		if exitServer != nil {
			affected = append(affected, *exitServer)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, nodeID)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return bumpServersExec(ctx, tx, affected...)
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
	statusChanged := false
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
		// Status is the only server field the agent config payload reads
		// (disabled → 403 on config pull), and the only one the subscription
		// render reads too (a disabled server's nodes leave every sub), so
		// only a status change forces a resync or a content-epoch bump.
		if existing.Status != status {
			statusChanged = true
			if err := bumpRevisionExec(ctx, tx, id); err != nil {
				return err
			}
		}
		s, err = getServerExec(ctx, tx, id)
		return err
	})
	if err != nil {
		return Server{}, err
	}
	if statusChanged {
		BumpContentEpoch()
	}
	return s, nil
}

func (r *Repo) DeleteServerCascade(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		// Nodes on other servers may chain into this server's nodes; the
		// chain_node_id FK (NO ACTION) would otherwise block the cascade.
		// Unlink them and bump their servers so the entry agents resync.
		// Exclude this server itself so we never try to bump a deleted server.
		rows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT n.server_id FROM nodes n JOIN nodes x ON x.id = n.chain_node_id WHERE x.server_id = ? AND n.server_id != ?`, id, id)
		if err != nil {
			return mapErr(err)
		}
		referencing := []int64{}
		for rows.Next() {
			var serverID int64
			if err := rows.Scan(&serverID); err != nil {
				rows.Close()
				return mapErr(err)
			}
			referencing = append(referencing, serverID)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return mapErr(err)
		}
		// Remote exit servers chained from this server's nodes must also be
		// bumped so their agents drop stale relay pseudo-users.
		exitRows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT x.server_id FROM nodes n JOIN nodes x ON x.id = n.chain_node_id WHERE n.server_id = ? AND x.server_id != ?`, id, id)
		if err != nil {
			return mapErr(err)
		}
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
		if _, err := tx.ExecContext(ctx,
			`UPDATE nodes SET chain_node_id = NULL, updated_at = ? WHERE chain_node_id IN (SELECT id FROM nodes WHERE server_id = ?)`,
			nowUnix(), id); err != nil {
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
