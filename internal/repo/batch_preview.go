package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
)

type BatchImpact struct {
	Users        []int64         `json:"users"`
	Nodes        []int64         `json:"nodes"`
	Servers      []int64         `json:"servers"`
	Groups       []int64         `json:"groups"`
	Rules        []int64         `json:"rules"`
	Lost         []string        `json:"lost"`
	Skipped      []NodeBatchSkip `json:"skipped"`
	Missing      []int64         `json:"missing"`
	Unchanged    int             `json:"unchanged"`
	Used         int64           `json:"used"`
	Unlimited    int             `json:"unlimited"`
	GroupManaged int             `json:"group_managed"`
}

// Preview uses a rollback-only transaction. Enabling two nodes with conflicting
// ports or managed hop ranges must observe earlier reservations in ID order.
func (r *Repo) BatchPreview(ctx context.Context, nodes bool, ids []int64, action string, group *int64) (BatchImpact, error) {
	var impact BatchImpact
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return impact, err
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(ids)
	if nodes {
		err = impact.previewNodes(ctx, tx, ids, string(raw), action)
	} else {
		err = impact.previewUsers(ctx, tx, ids, string(raw), action, group)
	}
	if err != nil {
		return impact, err
	}
	selected, _ := json.Marshal(impact.Nodes)
	if nodes {
		// Include chained servers whose configs will also reload: entry
		// servers routing through these managed exits, and (on delete) managed
		// exit servers whose relay credentials depend on these entry nodes.
		impact.Servers, err = queryInt64s(ctx, tx, `WITH targets AS (SELECT value FROM json_each(?))
 SELECT server_id FROM nodes WHERE id IN targets
 UNION
 SELECT n.server_id FROM routing_ruleset_exits e
  JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
  JOIN routing_ruleset_nodes rn ON rn.ruleset_id = rs.id
  JOIN nodes n ON n.id = rn.node_id
  WHERE e.exit_type = 'managed' AND e.node_id IN targets
 UNION
 SELECT x.server_id FROM routing_ruleset_nodes rn
  JOIN routing_rulesets rs ON rs.id = rn.ruleset_id AND rs.enabled = 1
  JOIN routing_ruleset_exits e ON e.ruleset_id = rs.id AND e.exit_type = 'managed'
  JOIN nodes x ON x.id = e.node_id
  WHERE ? = 'delete' AND rn.node_id IN targets
 ORDER BY 1`, string(selected), action)
	} else {
		impact.Servers, err = queryInt64s(ctx, tx, `SELECT DISTINCT server_id FROM nodes WHERE id IN (SELECT value FROM json_each(?)) ORDER BY server_id`, string(selected))
	}
	if err != nil {
		return impact, err
	}
	impact.Rules, err = queryInt64s(ctx, tx, `WITH targets AS (SELECT value FROM json_each(?))
 SELECT ruleset_id FROM routing_ruleset_nodes WHERE node_id IN targets
 UNION SELECT ruleset_id FROM routing_ruleset_exits WHERE node_id IN targets`, string(selected))
	return impact, err
}

func (b *BatchImpact) previewNodes(ctx context.Context, tx *sql.Tx, ids []int64, raw, action string) error {
	rows, err := tx.QueryContext(ctx, nodeSelect+` WHERE id IN (SELECT value FROM json_each(?)) ORDER BY id`, raw)
	if err != nil {
		return err
	}
	nodes, err := collectNodes(rows)
	if err != nil {
		return err
	}
	var found []int64
	for _, n := range nodes {
		found = append(found, n.ID)
		if action == n.Status {
			b.Unchanged++
			continue
		}
		var reason string
		switch action {
		case NodeStatusActive:
			reason, err = applyBatchNodeStatus(ctx, tx, n, action, nowUnix())
		case "delete":
			var used bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM routing_ruleset_exits WHERE node_id=?)`, n.ID).Scan(&used)
			if used {
				reason = "节点正被分流规则引用为落地出口"
			}
		}
		if err != nil {
			return err
		}
		if reason != "" {
			b.Skipped = append(b.Skipped, NodeBatchSkip{ID: n.ID, Name: n.Name, Reason: reason})
			continue
		}
		b.Nodes = append(b.Nodes, n.ID)
	}
	b.Missing = missingInt64s(ids, found)
	selected, _ := json.Marshal(b.Nodes)
	b.Users, err = queryInt64s(ctx, tx, `SELECT DISTINCT user_id FROM `+effectiveUserNodesSQL+` WHERE node_id IN (SELECT value FROM json_each(?)) ORDER BY user_id`, string(selected))
	if err != nil {
		return err
	}
	b.Groups, err = queryInt64s(ctx, tx, `SELECT DISTINCT group_id FROM group_nodes WHERE node_id IN (SELECT value FROM json_each(?)) ORDER BY group_id`, string(selected))
	if err != nil || action != "delete" && action != NodeStatusDisabled {
		return err
	}
	return b.findLost(ctx, tx, func() error {
		_, err := tx.ExecContext(ctx, `UPDATE nodes SET status='disabled' WHERE id IN (SELECT value FROM json_each(?))`, string(selected))
		return err
	})
}

func (b *BatchImpact) previewUsers(ctx context.Context, tx *sql.Tx, ids []int64, raw, action string, group *int64) error {
	found, err := existingUserIDsExec(ctx, tx, ids)
	if err != nil {
		return err
	}
	b.Missing = missingInt64s(ids, found)
	b.Users, err = queryInt64s(ctx, tx, `SELECT id FROM users u LEFT JOIN user_groups g ON g.user_id=u.id
 WHERE u.id IN (SELECT value FROM json_each(?)) AND u.status<>?
 AND (?<>'group' OR g.group_id IS NOT ?) ORDER BY u.id`, raw, action, action, group)
	if err != nil {
		return err
	}
	b.Unchanged = len(found) - len(b.Users)
	selected, _ := json.Marshal(b.Users)
	raw = string(selected)
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(u+d),0),count(*) FILTER(WHERE expires_at IS NULL),
 count(*) FILTER(WHERE traffic_source='group') FROM users WHERE id IN (SELECT value FROM json_each(?))`, raw).Scan(&b.Used, &b.Unlimited, &b.GroupManaged)
	if err != nil {
		return err
	}
	b.Groups, err = queryInt64s(ctx, tx, `SELECT DISTINCT group_id FROM user_groups WHERE user_id IN (SELECT value FROM json_each(?)) ORDER BY group_id`, raw)
	if err != nil {
		return err
	}
	if action == "group" && group != nil && len(b.Users) > 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM permission_groups WHERE id=?)`, *group).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if !slices.Contains(b.Groups, *group) {
			b.Groups = append(b.Groups, *group)
		}
	}
	b.Nodes, err = queryInt64s(ctx, tx, `SELECT node_id FROM `+effectiveUserNodesSQL+` WHERE user_id IN (SELECT value FROM json_each(?))
 UNION SELECT node_id FROM group_nodes WHERE group_id=? AND ? > 0`, raw, group, len(b.Users))
	if err != nil || action != "group" {
		return err
	}
	return b.findLost(ctx, tx, func() error {
		_, err := tx.ExecContext(ctx, `DELETE FROM user_groups WHERE user_id IN (SELECT value FROM json_each(?))`, raw)
		if err != nil || group == nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO user_groups(user_id,group_id,created_at) SELECT value,?,unixepoch() FROM json_each(?)`, group, raw)
		return err
	})
}

// Compare effective grants, including active custom sources. This is a grant
// check, independent of the format or contents of an upstream subscription.
func (b *BatchImpact) findLost(ctx context.Context, tx *sql.Tx, simulate func() error) error {
	if len(b.Users) == 0 {
		return nil
	}
	users, _ := json.Marshal(b.Users)
	const available = `SELECT u.user_id FROM ` + effectiveUserNodesSQL + ` u
 JOIN nodes n ON n.id=u.node_id JOIN servers s ON s.id=n.server_id
 WHERE n.status='active' AND s.status='active'
 AND NOT EXISTS(SELECT 1 FROM node_health h WHERE h.node_id=n.id AND h.auto_hide=1 AND h.down=1)
 UNION SELECT u.user_id FROM ` + effectiveUserCustomNodesSQL + ` u JOIN custom_nodes c ON c.id=u.custom_node_id WHERE c.status='active'`
	before, err := queryInt64s(ctx, tx, `SELECT value FROM json_each(?) WHERE value IN (`+available+`)`, string(users))
	if err != nil || len(before) == 0 {
		return err
	}
	if err := simulate(); err != nil {
		return err
	}
	previous, _ := json.Marshal(before)
	rows, err := tx.QueryContext(ctx, `SELECT username FROM users WHERE id IN (SELECT value FROM json_each(?)) AND id NOT IN (`+available+`) ORDER BY id`, string(previous))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		b.Lost = append(b.Lost, name)
	}
	return rows.Err()
}
