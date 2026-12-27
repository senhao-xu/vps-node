package repo

import (
	"context"
	"database/sql"
	"errors"
)

type NodeBatchSkip struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func (r *Repo) BatchSetNodeStatusAndBump(ctx context.Context, ids []int64, status string) (int64, []NodeBatchSkip, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []NodeBatchSkip{}, []int64{}, nil
	}
	var updated int64
	skipped := []NodeBatchSkip{}
	var missing []int64
	mutated := false

	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		foundIDs := make([]int64, 0, len(unique))
		nodes := make([]Node, 0, len(unique))
		rows, err := tx.QueryContext(ctx,
			nodeSelect+` WHERE id IN (`+inPlaceholders(len(unique))+`) ORDER BY id`,
			int64Args(unique)...)
		if err != nil {
			return mapErr(err)
		}
		nodes, err = collectNodes(rows)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			foundIDs = append(foundIDs, n.ID)
		}
		missing = missingInt64s(unique, foundIDs)
		if len(nodes) == 0 {
			return nil
		}

		now := nowUnix()
		bumpServers := map[int64]bool{}
		for _, n := range nodes {
			if n.Status == status {
				updated++
				continue
			}
			reason, err := applyBatchNodeStatus(ctx, tx, n, status, now)
			if err != nil {
				return err
			}
			if reason != "" {
				skipped = append(skipped, NodeBatchSkip{ID: n.ID, Name: n.Name, Reason: reason})
				continue
			}
			updated++
			mutated = true
			bumpServers[n.ServerID] = true
			if status == NodeStatusDisabled {
				affectedUsers, err := queryInt64s(ctx, tx, `SELECT DISTINCT user_id FROM online_devices WHERE node_id = ?`, n.ID)
				if err != nil {
					return err
				}
				if len(affectedUsers) > 0 {
					if _, err := tx.ExecContext(ctx, `DELETE FROM online_devices WHERE node_id = ?`, n.ID); err != nil {
						return mapErr(err)
					}
					for _, uid := range affectedUsers {
						if err := refreshOnlineCountExec(ctx, tx, uid); err != nil {
							return err
						}
					}
				}
			}
			entries, err := entryServersForExitExec(ctx, tx, n.ID)
			if err != nil {
				return err
			}
			for _, sid := range entries {
				bumpServers[sid] = true
			}
		}
		if len(bumpServers) > 0 {
			serverIDs := make([]int64, 0, len(bumpServers))
			for sid := range bumpServers {
				serverIDs = append(serverIDs, sid)
			}
			return bumpServersExec(ctx, tx, serverIDs...)
		}
		return nil
	})
	if err != nil {
		return 0, nil, nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return updated, skipped, missing, nil
}

func (r *Repo) BatchSetNodeRateAndBump(ctx context.Context, ids []int64, rate float64) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var updated int64
	var missing []int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := queryInt64s(ctx, tx,
			`SELECT id FROM nodes WHERE id IN (`+inPlaceholders(len(unique))+`) ORDER BY id`,
			int64Args(unique)...)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE nodes SET rate = ?, updated_at = ? WHERE id IN (`+inPlaceholders(len(existing))+`)`,
			append([]any{rate, nowUnix()}, int64Args(existing)...)...)
		if err != nil {
			return mapErr(err)
		}
		updated = rowsAffected(res)
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return updated, missing, nil
}

func (r *Repo) BatchDeleteNodesAndBump(ctx context.Context, ids []int64) (int64, []NodeBatchSkip, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []NodeBatchSkip{}, []int64{}, nil
	}
	var deleted int64
	skipped := []NodeBatchSkip{}
	var missing []int64
	mutated := false

	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			nodeSelect+` WHERE id IN (`+inPlaceholders(len(unique))+`) ORDER BY id`,
			int64Args(unique)...)
		if err != nil {
			return mapErr(err)
		}
		nodes, err := collectNodes(rows)
		if err != nil {
			return err
		}
		foundIDs := make([]int64, 0, len(nodes))
		for _, n := range nodes {
			foundIDs = append(foundIDs, n.ID)
		}
		missing = missingInt64s(unique, foundIDs)
		if len(nodes) == 0 {
			return nil
		}

		bumpServers := map[int64]bool{}
		affectedUsersSet := map[int64]bool{}
		for _, n := range nodes {
			var ref int
			err := tx.QueryRowContext(ctx,
				`SELECT 1 FROM routing_ruleset_exits WHERE node_id = ? LIMIT 1`, n.ID).Scan(&ref)
			if err == nil {
				skipped = append(skipped, NodeBatchSkip{ID: n.ID, Name: n.Name, Reason: "节点正被分流规则引用为落地出口"})
				continue
			} else if !errors.Is(err, sql.ErrNoRows) {
				return mapErr(err)
			}
			users, err := queryInt64s(ctx, tx, `SELECT DISTINCT user_id FROM online_devices WHERE node_id = ?`, n.ID)
			if err != nil {
				return err
			}
			for _, uid := range users {
				affectedUsersSet[uid] = true
			}
			exitServers, err := queryInt64s(ctx, tx,
				`SELECT DISTINCT x.server_id
				 FROM routing_ruleset_nodes rn
				 JOIN routing_rulesets rs ON rs.id = rn.ruleset_id AND rs.enabled = 1
				 JOIN routing_ruleset_exits e ON e.ruleset_id = rs.id AND e.exit_type = 'managed'
				 JOIN nodes x ON x.id = e.node_id
				 WHERE rn.node_id = ?`, n.ID)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, n.ID); err != nil {
				return mapErr(err)
			}
			deleted++
			mutated = true
			bumpServers[n.ServerID] = true
			for _, sid := range exitServers {
				bumpServers[sid] = true
			}
		}
		for uid := range affectedUsersSet {
			if err := refreshOnlineCountExec(ctx, tx, uid); err != nil {
				return err
			}
		}
		if len(bumpServers) > 0 {
			serverIDs := make([]int64, 0, len(bumpServers))
			for sid := range bumpServers {
				serverIDs = append(serverIDs, sid)
			}
			return bumpServersExec(ctx, tx, serverIDs...)
		}
		return nil
	})
	if err != nil {
		return 0, nil, nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return deleted, skipped, missing, nil
}

func applyBatchNodeStatus(ctx context.Context, tx *sql.Tx, n Node, status string, now int64) (string, error) {
	if status == NodeStatusActive {
		// Guard active-port collision per server before updating.
		var conflictID int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM nodes WHERE server_id = ? AND port = ? AND status = 'active' AND id != ? LIMIT 1`,
			n.ServerID, n.Port, n.ID).Scan(&conflictID)
		if err == nil {
			return "该服务器端口已被其他启用节点占用", nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", mapErr(err)
		}
		settings, err := prepareHopRange(ctx, tx, n.ServerID, n.ID, n.Protocol, n.Port, n.ProtocolSettings, status)
		if errors.Is(err, ErrHopConflict) {
			return err.Error(), nil
		}
		if err != nil {
			return "", err
		}
		n.ProtocolSettings = settings
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE nodes SET status = ?, protocol_settings = ?, updated_at = ? WHERE id = ?`,
		status, n.ProtocolSettings, now, n.ID); err != nil {
		if errors.Is(mapErr(err), ErrConflict) {
			return "端口冲突", nil
		}
		return "", mapErr(err)
	}

	return "", nil
}
