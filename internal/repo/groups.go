package repo

import (
	"context"
	"database/sql"
	"time"
)

// Effective authorization = direct per-user grants UNION permission-group
// grants. These subqueries are the single source of truth for every runtime
// read path (agent config, eligibility, subscriptions, telemetry, counts).
// Admin edit endpoints keep reading the direct tables (user_nodes,
// user_custom_nodes) because they edit the direct layer only.
//
// They are Go constants rather than SQL VIEWs so future table-rebuild
// migrations (create-copy-drop-rename) never trip over dependent views.
const effectiveUserNodesSQL = `(SELECT user_id, node_id FROM user_nodes
	UNION SELECT ug.user_id, gn.node_id FROM user_groups ug JOIN group_nodes gn ON gn.group_id = ug.group_id)`

const effectiveUserCustomNodesSQL = `(SELECT user_id, custom_node_id FROM user_custom_nodes
	UNION SELECT ug.user_id, gc.custom_node_id FROM user_groups ug JOIN group_custom_nodes gc ON gc.group_id = ug.group_id)`

// effectiveUserNodesByServerSQL is effectiveUserNodesSQL filtered to a single
// server (two `?` placeholders for server_id) inside BOTH UNION branches.
// Joining the unfiltered UNION makes SQLite materialize every grant in the
// system — under the global write lock or on every telemetry report — before
// applying `n.server_id = ?`; per-branch filters keep the scan bounded.
func effectiveUserNodesByServerSQL() string {
	return `(SELECT un.user_id, un.node_id FROM user_nodes un JOIN nodes n ON n.id = un.node_id WHERE n.server_id = ?
	UNION SELECT ug.user_id, gn.node_id FROM user_groups ug JOIN group_nodes gn ON gn.group_id = ug.group_id
		JOIN nodes n ON n.id = gn.node_id WHERE n.server_id = ?)`
}

type Group struct {
	ID                int64
	Name              string
	Description       string
	NodeIDs           []int64
	CustomNodeIDs     []int64
	CustomNodeEntries map[int64][]string
	TransferEnable    int64
	TrafficResetMode  string
	SpeedLimit        int64
	DeviceLimit       int64
	UserCount         int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type GroupParams struct {
	Name              string
	Description       string
	NodeIDs           []int64
	CustomNodeIDs     []int64
	CustomNodeEntries map[int64][]string
	TransferEnable    int64
	TrafficResetMode  string
	SpeedLimit        int64
	DeviceLimit       int64
}

func queryInt64s(ctx context.Context, q execer, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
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

func queryInt64Pairs(ctx context.Context, q execer, query string, args ...any) (map[int64][]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var k, v int64
		if err := rows.Scan(&k, &v); err != nil {
			return nil, mapErr(err)
		}
		out[k] = append(out[k], v)
	}
	return out, rows.Err()
}

// queryGroupEntrySelections scans (group_id, custom_node_id, entry_key) rows
// into group → source → keys, preserving the query's ORDER BY.
func queryGroupEntrySelections(ctx context.Context, q execer, query string, args ...any) (map[int64]map[int64][]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[int64]map[int64][]string{}
	for rows.Next() {
		var groupID, customNodeID int64
		var key string
		if err := rows.Scan(&groupID, &customNodeID, &key); err != nil {
			return nil, mapErr(err)
		}
		if out[groupID] == nil {
			out[groupID] = map[int64][]string{}
		}
		out[groupID][customNodeID] = append(out[groupID][customNodeID], key)
	}
	return out, rows.Err()
}

// --- groups CRUD ---

func (r *Repo) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT g.id, g.name, g.description, g.transfer_enable, g.traffic_reset_mode, g.speed_limit, g.device_limit, g.created_at, g.updated_at,
		        (SELECT COUNT(*) FROM user_groups ug WHERE ug.group_id = g.id)
		 FROM permission_groups g ORDER BY g.id`)
	if err != nil {
		return nil, mapErr(err)
	}
	groups := []Group{}
	for rows.Next() {
		g, err := scanGroup(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, mapErr(err)
	}
	rows.Close()

	nodes, err := queryInt64Pairs(ctx, r.DB, `SELECT group_id, node_id FROM group_nodes ORDER BY group_id, node_id`)
	if err != nil {
		return nil, err
	}
	customs, err := queryInt64Pairs(ctx, r.DB, `SELECT group_id, custom_node_id FROM group_custom_nodes ORDER BY group_id, custom_node_id`)
	if err != nil {
		return nil, err
	}
	entries, err := queryGroupEntrySelections(ctx, r.DB,
		`SELECT group_id, custom_node_id, entry_key FROM group_custom_node_entries ORDER BY group_id, custom_node_id, entry_key`)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		groups[i].NodeIDs = nonNil(nodes[groups[i].ID])
		groups[i].CustomNodeIDs = nonNil(customs[groups[i].ID])
		groups[i].CustomNodeEntries = entries[groups[i].ID]
	}
	return groups, nil
}

func (r *Repo) GetGroup(ctx context.Context, id int64) (Group, error) {
	return getGroupExec(ctx, r.DB, id)
}

func getGroupExec(ctx context.Context, q execer, id int64) (Group, error) {
	row := q.QueryRowContext(ctx,
		`SELECT g.id, g.name, g.description, g.transfer_enable, g.traffic_reset_mode, g.speed_limit, g.device_limit, g.created_at, g.updated_at,
		        (SELECT COUNT(*) FROM user_groups ug WHERE ug.group_id = g.id)
		 FROM permission_groups g WHERE g.id = ?`, id)
	g, err := scanGroup(row.Scan)
	if err != nil {
		return Group{}, err
	}
	if g.NodeIDs, err = queryInt64s(ctx, q, `SELECT node_id FROM group_nodes WHERE group_id = ? ORDER BY node_id`, id); err != nil {
		return Group{}, err
	}
	if g.CustomNodeIDs, err = queryInt64s(ctx, q, `SELECT custom_node_id FROM group_custom_nodes WHERE group_id = ? ORDER BY custom_node_id`, id); err != nil {
		return Group{}, err
	}
	entries, err := queryGroupEntrySelections(ctx, q,
		`SELECT group_id, custom_node_id, entry_key FROM group_custom_node_entries WHERE group_id = ? ORDER BY custom_node_id, entry_key`, id)
	if err != nil {
		return Group{}, err
	}
	g.CustomNodeEntries = entries[id]
	return g, nil
}

func scanGroup(scan func(...any) error) (Group, error) {
	var g Group
	var created, updated int64
	if err := scan(&g.ID, &g.Name, &g.Description, &g.TransferEnable, &g.TrafficResetMode, &g.SpeedLimit, &g.DeviceLimit, &created, &updated, &g.UserCount); err != nil {
		return Group{}, mapErr(err)
	}
	g.CreatedAt, g.UpdatedAt = toTime(created), toTime(updated)
	return g, nil
}

// CreateGroup inserts a group with its node / custom-node grants. A new group
// has no members, so no server revision changes.
func (r *Repo) CreateGroup(ctx context.Context, p GroupParams) (int64, error) {
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		now := nowUnix()
		mode := p.TrafficResetMode
		if mode == "" {
			mode = TrafficResetNone
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO permission_groups (name, description, transfer_enable, traffic_reset_mode, speed_limit, device_limit, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			p.Name, p.Description, p.TransferEnable, mode, p.SpeedLimit, p.DeviceLimit, now, now)
		if err != nil {
			return mapErr(err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := insertGroupGrantsExec(ctx, tx, id, dedupeInt64(p.NodeIDs), dedupeInt64(p.CustomNodeIDs), p.CustomNodeEntries, now); err != nil {
			return err
		}
		return nil
	})
	return id, err
}

func insertGroupGrantsExec(ctx context.Context, q execer, groupID int64, nodeIDs, customNodeIDs []int64, entries map[int64][]string, now int64) error {
	for _, nodeID := range nodeIDs {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO group_nodes (group_id, node_id, created_at) VALUES (?, ?, ?)`, groupID, nodeID, now); err != nil {
			return mapErr(err)
		}
	}
	for _, customNodeID := range customNodeIDs {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO group_custom_nodes (group_id, custom_node_id, created_at) VALUES (?, ?, ?)`, groupID, customNodeID, now); err != nil {
			return mapErr(err)
		}
	}
	// Entry whitelists only make sense for a granted source; an entry for an
	// ungranted id is ignored rather than written as an orphan.
	for _, customNodeID := range customNodeIDs {
		for _, entryKey := range dedupeStrings(entries[customNodeID]) {
			if entryKey == "" {
				continue
			}
			if _, err := q.ExecContext(ctx,
				`INSERT INTO group_custom_node_entries (group_id, custom_node_id, entry_key, created_at) VALUES (?, ?, ?, ?)`,
				groupID, customNodeID, entryKey, now); err != nil {
				return mapErr(err)
			}
		}
	}
	return nil
}

// UpdateGroupAndBump replaces a group's name/description, traffic template
// and full grant sets. When the group has members, every server owning an
// added or removed node gets its revision bumped in the same tx (revocation
// must be atomic) and the subscription content epoch is bumped (grant,
// whitelist and template changes are subscription-visible even when no
// managed node is involved). Template-following members re-materialize the
// template in the same tx.
func (r *Repo) UpdateGroupAndBump(ctx context.Context, id int64, p GroupParams) error {
	nodeIDs := dedupeInt64(p.NodeIDs)
	customNodeIDs := dedupeInt64(p.CustomNodeIDs)
	hasMembers := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		current, err := getGroupExec(ctx, tx, id)
		if err != nil {
			return err
		}
		hasMembers = current.UserCount > 0
		now := nowUnix()
		mode := p.TrafficResetMode
		if mode == "" {
			mode = TrafficResetNone
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE permission_groups SET name = ?, description = ?, transfer_enable = ?, traffic_reset_mode = ?, speed_limit = ?, device_limit = ?, updated_at = ? WHERE id = ?`,
			p.Name, p.Description, p.TransferEnable, mode, p.SpeedLimit, p.DeviceLimit, now, id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_nodes WHERE group_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_custom_nodes WHERE group_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_custom_node_entries WHERE group_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if err := insertGroupGrantsExec(ctx, tx, id, nodeIDs, customNodeIDs, p.CustomNodeEntries, now); err != nil {
			return err
		}
		if current.UserCount == 0 {
			return nil
		}
		if current.TransferEnable != p.TransferEnable || current.TrafficResetMode != mode ||
			current.SpeedLimit != p.SpeedLimit || current.DeviceLimit != p.DeviceLimit {
			if err := syncGroupTemplateToMembersExec(ctx, tx, id, time.Unix(now, 0)); err != nil {
				return err
			}
		}
		changed := symmetricDiff(current.NodeIDs, nodeIDs)
		if len(changed) > 0 {
			// A node dropped from the group leaves members' devices on it
			// without a grant; free those device slots in the same transaction.
			members, err := queryInt64s(ctx, tx, `SELECT user_id FROM user_groups WHERE group_id = ?`, id)
			if err != nil {
				return err
			}
			if err := pruneUnauthorizedDevicesExec(ctx, tx, members); err != nil {
				return err
			}
		}
		return bumpServersOfNodesExec(ctx, tx, changed)
	})
	if err != nil {
		return err
	}
	if hasMembers {
		BumpContentEpoch()
	}
	return nil
}

// DeleteGroupAndBump removes a group; members lose its grants, so servers of
// its nodes are bumped and the subscription content epoch advances when it
// had members. Template-following members are rolled back to the system
// defaults before the delete (their user_groups rows are still needed to
// find them; CASCADE removes the membership afterwards).
func (r *Repo) DeleteGroupAndBump(ctx context.Context, id int64) error {
	hasMembers := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		current, err := getGroupExec(ctx, tx, id)
		if err != nil {
			return err
		}
		hasMembers = current.UserCount > 0
		// Read the members before the delete cascades user_groups away.
		members, err := queryInt64s(ctx, tx, `SELECT user_id FROM user_groups WHERE group_id = ?`, id)
		if err != nil {
			return err
		}
		if err := rollbackGroupMembersExec(ctx, tx, id, time.Now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM permission_groups WHERE id = ?`, id); err != nil {
			return mapErr(err)
		}
		if current.UserCount == 0 {
			return nil
		}
		if err := pruneUnauthorizedDevicesExec(ctx, tx, members); err != nil {
			return err
		}
		return bumpServersOfNodesExec(ctx, tx, current.NodeIDs)
	})
	if err != nil {
		return err
	}
	if hasMembers {
		BumpContentEpoch()
	}
	return nil
}

func bumpServersOfNodesExec(ctx context.Context, q execer, nodeIDs []int64) error {
	serverIDs, err := listServerIDsByNodesExec(ctx, q, nodeIDs)
	if err != nil {
		return err
	}
	for _, serverID := range serverIDs {
		if err := bumpRevisionExec(ctx, q, serverID); err != nil {
			return err
		}
	}
	return nil
}

func symmetricDiff(a, b []int64) []int64 {
	inA := make(map[int64]bool, len(a))
	for _, v := range a {
		inA[v] = true
	}
	inB := make(map[int64]bool, len(b))
	for _, v := range b {
		inB[v] = true
	}
	out := []int64{}
	for _, v := range a {
		if !inB[v] {
			out = append(out, v)
		}
	}
	for _, v := range b {
		if !inA[v] {
			out = append(out, v)
		}
	}
	return out
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// --- membership ---

func (r *Repo) ListUserIDsByGroup(ctx context.Context, groupID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB, `SELECT user_id FROM user_groups WHERE group_id = ? ORDER BY user_id`, groupID)
}

func (r *Repo) ListGroupIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB, `SELECT group_id FROM user_groups WHERE user_id = ? ORDER BY group_id`, userID)
}

func (r *Repo) ListGroupIDsByUserIDs(ctx context.Context, userIDs []int64) (map[int64][]int64, error) {
	if len(userIDs) == 0 {
		return map[int64][]int64{}, nil
	}
	return queryInt64Pairs(ctx, r.DB,
		`SELECT user_id, group_id FROM user_groups WHERE user_id IN (`+inPlaceholders(len(userIDs))+`) ORDER BY user_id, group_id`,
		int64Args(userIDs)...)
}

func (r *Repo) ListGroupsByIDs(ctx context.Context, ids []int64) ([]Group, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return []Group{}, nil
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT g.id, g.name, g.description, g.transfer_enable, g.traffic_reset_mode, g.speed_limit, g.device_limit, g.created_at, g.updated_at,
		        (SELECT COUNT(*) FROM user_groups ug WHERE ug.group_id = g.id)
		 FROM permission_groups g WHERE g.id IN (`+inPlaceholders(len(unique))+`) ORDER BY g.id`,
		int64Args(unique)...)
	if err != nil {
		return nil, mapErr(err)
	}
	groups := []Group{}
	for rows.Next() {
		g, err := scanGroup(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, mapErr(err)
	}
	rows.Close()

	nodes, err := queryInt64Pairs(ctx, r.DB,
		`SELECT group_id, node_id FROM group_nodes WHERE group_id IN (`+inPlaceholders(len(unique))+`) ORDER BY group_id, node_id`,
		int64Args(unique)...)
	if err != nil {
		return nil, err
	}
	customs, err := queryInt64Pairs(ctx, r.DB,
		`SELECT group_id, custom_node_id FROM group_custom_nodes WHERE group_id IN (`+inPlaceholders(len(unique))+`) ORDER BY group_id, custom_node_id`,
		int64Args(unique)...)
	if err != nil {
		return nil, err
	}
	entries, err := queryGroupEntrySelections(ctx, r.DB,
		`SELECT group_id, custom_node_id, entry_key FROM group_custom_node_entries WHERE group_id IN (`+inPlaceholders(len(unique))+`) ORDER BY group_id, custom_node_id, entry_key`,
		int64Args(unique)...)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		groups[i].NodeIDs = nonNil(nodes[groups[i].ID])
		groups[i].CustomNodeIDs = nonNil(customs[groups[i].ID])
		groups[i].CustomNodeEntries = entries[groups[i].ID]
	}
	return groups, nil
}

// SetGroupUsersAndBump is the group-dimension diff update of user_groups.
// Servers of the group's nodes are bumped only when membership changed.
// Removed members that followed the group template are rolled back to the
// system defaults in the same tx (added members keep their own params; the
// template follows the user's traffic_source, not the membership).
func (r *Repo) SetGroupUsersAndBump(ctx context.Context, groupID int64, userIDs []int64) ([]int64, error) {
	unique := dedupeInt64(userIDs)
	mutated := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		group, err := getGroupExec(ctx, tx, groupID)
		if err != nil {
			return err
		}
		current, err := queryInt64s(ctx, tx, `SELECT user_id FROM user_groups WHERE group_id = ?`, groupID)
		if err != nil {
			return err
		}
		changed := symmetricDiff(current, unique)
		if len(changed) == 0 {
			return nil
		}
		mutated = true
		next := make(map[int64]bool, len(unique))
		for _, id := range unique {
			next[id] = true
		}
		now := nowUnix()
		removed := []int64{}
		for _, id := range changed {
			if next[id] {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (?, ?, ?)`, id, groupID, now); err != nil {
					return mapErr(err)
				}
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM user_groups WHERE user_id = ? AND group_id = ?`, id, groupID); err != nil {
				return mapErr(err)
			}
			removed = append(removed, id)
		}
		if len(removed) > 0 {
			if err := applyTemplateToUsersExec(ctx, tx, removed, groupTemplate{}, time.Unix(now, 0), true); err != nil {
				return err
			}
			// Removed members lose the group's nodes: drop their devices on it.
			if err := pruneUnauthorizedDevicesExec(ctx, tx, removed); err != nil {
				return err
			}
		}
		return bumpServersOfNodesExec(ctx, tx, group.NodeIDs)
	})
	if err != nil {
		return nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return unique, nil
}

// SetUserGroupsAndBump is the user-dimension full overwrite of user_groups.
// It writes only the added/removed membership rows (unchanged members keep
// their created_at) and bumps only the servers owning nodes of groups whose
// membership actually changed — a group carrying only custom-node grants
// never touches an agent, but any membership change refreshes subscriptions.
// A template-following user re-materializes the new group's template on
// switch, or rolls back to the defaults when it leaves without a replacement.
func (r *Repo) SetUserGroupsAndBump(ctx context.Context, userID int64, groupIDs []int64) ([]int64, error) {
	unique := dedupeInt64(groupIDs)
	mutated := false
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		user, err := getUserExec(ctx, tx, userID)
		if err != nil {
			return err
		}
		current, err := queryInt64s(ctx, tx, `SELECT group_id FROM user_groups WHERE user_id = ?`, userID)
		if err != nil {
			return err
		}
		changed := symmetricDiff(current, unique)
		if len(changed) == 0 {
			return nil
		}
		mutated = true
		next := make(map[int64]bool, len(unique))
		for _, id := range unique {
			next[id] = true
		}
		now := nowUnix()
		for _, groupID := range changed {
			if next[groupID] {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (?, ?, ?)`, userID, groupID, now); err != nil {
					return mapErr(err)
				}
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM user_groups WHERE user_id = ? AND group_id = ?`, userID, groupID); err != nil {
				return mapErr(err)
			}
		}
		var bumpServerIDs []int64
		// Leaving a group (or switching to one without the node) can strand the
		// user's devices on a node no other grant covers.
		if err := pruneUnauthorizedDevicesExec(ctx, tx, []int64{userID}); err != nil {
			return err
		}
		if user.TrafficSource == TrafficSourceGroup {
			nowTime := time.Unix(now, 0)
			var templateChanged bool
			if len(unique) == 1 {
				t, err := groupTemplateExec(ctx, tx, unique[0])
				if err != nil {
					return err
				}
				templateChanged, err = applyGroupTemplateToUserExec(ctx, tx, userID, t, user, nowTime)
				if err != nil {
					return err
				}
			} else {
				templateChanged, err = rollbackUserTemplateExec(ctx, tx, userID, user, nowTime)
				if err != nil {
					return err
				}
			}
			if templateChanged {
				userServers, err := listServerIDsByUserExec(ctx, tx, userID)
				if err != nil {
					return err
				}
				bumpServerIDs = append(bumpServerIDs, userServers...)
			}
		}
		groupServers, err := listServerIDsByGroupsExec(ctx, tx, changed)
		if err != nil {
			return err
		}
		bumpServerIDs = append(bumpServerIDs, groupServers...)
		return bumpServersExec(ctx, tx, bumpServerIDs...)
	})
	if err != nil {
		return nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return unique, nil
}

// listServerIDsByGroupsExec returns the server IDs owning the managed nodes of
// the given groups. Group custom-node grants never require a revision bump.
func listServerIDsByGroupsExec(ctx context.Context, q execer, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	nodeIDs, err := queryInt64s(ctx, q,
		`SELECT DISTINCT node_id FROM group_nodes WHERE group_id IN (`+inPlaceholders(len(groupIDs))+`)`,
		int64Args(groupIDs)...)
	if err != nil {
		return nil, err
	}
	return listServerIDsByNodesExec(ctx, q, nodeIDs)
}

func insertUserGroupsExec(ctx context.Context, q execer, userID int64, groupIDs []int64, now int64) error {
	for _, groupID := range groupIDs {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (?, ?, ?)`, userID, groupID, now); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// --- effective / inherited reads ---

// ListEffectiveNodeIDsByUser returns direct ∪ group node ids for a user.
func (r *Repo) ListEffectiveNodeIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT node_id FROM `+effectiveUserNodesSQL+` WHERE user_id = ? ORDER BY node_id`, userID)
}

// ListEffectiveNodeIDsByUsers is the batch form of
// ListEffectiveNodeIDsByUser: one query over the same direct ∪ group
// subquery, with node ids per user ordered ascending. Users without any
// grant map to an empty slice, matching the per-user query.
func (r *Repo) ListEffectiveNodeIDsByUsers(ctx context.Context, userIDs []int64) (map[int64][]int64, error) {
	unique := dedupeInt64(userIDs)
	out := make(map[int64][]int64, len(unique))
	for _, id := range unique {
		out[id] = []int64{}
	}
	if len(unique) == 0 {
		return out, nil
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT user_id, node_id FROM `+effectiveUserNodesSQL+` WHERE user_id IN (`+inPlaceholders(len(unique))+`) ORDER BY user_id, node_id`,
		int64Args(unique)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var userID, nodeID int64
		if err := rows.Scan(&userID, &nodeID); err != nil {
			return nil, mapErr(err)
		}
		out[userID] = append(out[userID], nodeID)
	}
	return out, rows.Err()
}

// ListGroupNodeIDsByUser returns node ids the user inherits from groups only.
func (r *Repo) ListGroupNodeIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT DISTINCT gn.node_id FROM user_groups ug JOIN group_nodes gn ON gn.group_id = ug.group_id
		 WHERE ug.user_id = ? ORDER BY gn.node_id`, userID)
}

// ListGroupCustomNodeIDsByUser returns custom-node ids the user inherits from groups.
func (r *Repo) ListGroupCustomNodeIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT DISTINCT gc.custom_node_id FROM user_groups ug JOIN group_custom_nodes gc ON gc.group_id = ug.group_id
		 WHERE ug.user_id = ? ORDER BY gc.custom_node_id`, userID)
}

// ListGroupUnrestrictedCustomNodeIDsByUser returns the group-granted custom-node
// ids where at least one granting group carries no entry whitelist for the
// source — those sources are fully allowed for the user.
func (r *Repo) ListGroupUnrestrictedCustomNodeIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT DISTINCT gc.custom_node_id FROM user_groups ug
		 JOIN group_custom_nodes gc ON gc.group_id = ug.group_id
		 LEFT JOIN group_custom_node_entries gce
		   ON gce.group_id = gc.group_id AND gce.custom_node_id = gc.custom_node_id
		 WHERE ug.user_id = ? AND gce.custom_node_id IS NULL
		 ORDER BY gc.custom_node_id`, userID)
}

// ListGroupCustomNodeEntryKeysByUser returns the union of the entry whitelists
// of the user's groups that restrict a source (per-source, DISTINCT across
// groups). The join through group_custom_nodes keeps entries from leaking for
// sources the user's groups do not grant. Sources without a whitelist are
// omitted — missing key means "all entries".
func (r *Repo) ListGroupCustomNodeEntryKeysByUser(ctx context.Context, userID int64) (map[int64]map[string]struct{}, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT gce.custom_node_id, gce.entry_key FROM user_groups ug
		 JOIN group_custom_nodes gc ON gc.group_id = ug.group_id
		 JOIN group_custom_node_entries gce
		   ON gce.group_id = gc.group_id AND gce.custom_node_id = gc.custom_node_id
		 WHERE ug.user_id = ?
		 ORDER BY gce.custom_node_id, gce.entry_key`, userID)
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

// ListGroupCustomNodeEntryScopeByUser returns the per-source entry scope the
// user's groups impose: the union of restricting whitelists minus the sources
// some granting group leaves unrestricted. A missing key means "all entries".
func (r *Repo) ListGroupCustomNodeEntryScopeByUser(ctx context.Context, userID int64) (map[int64]map[string]struct{}, error) {
	scope, err := r.ListGroupCustomNodeEntryKeysByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(scope) == 0 {
		return scope, nil
	}
	unrestricted, err := r.ListGroupUnrestrictedCustomNodeIDsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, id := range unrestricted {
		delete(scope, id)
	}
	return scope, nil
}

// ListGroupUserIDsByNode returns user ids that reach a node through a group.
func (r *Repo) ListGroupUserIDsByNode(ctx context.Context, nodeID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT DISTINCT ug.user_id FROM group_nodes gn JOIN user_groups ug ON ug.group_id = gn.group_id
		 WHERE gn.node_id = ? ORDER BY ug.user_id`, nodeID)
}

// ListEffectiveCustomNodeEntryKeysByUser returns the entry whitelists that
// actually apply at render time. A source granted by any group follows the
// group scope: restricting groups union their whitelists (that union wins over
// the direct whitelist of the same source), and any granting group without
// whitelist rows makes the source fully allowed — the unrestricted grant wins
// over restricting ones. Direct-only sources keep their direct whitelist.
func (r *Repo) ListEffectiveCustomNodeEntryKeysByUser(ctx context.Context, userID int64) (map[int64]map[string]struct{}, error) {
	entries, err := r.ListCustomNodeEntryKeysByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	groupGranted, err := r.ListGroupCustomNodeIDsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(groupGranted) == 0 {
		return entries, nil
	}
	groupKeys, err := r.ListGroupCustomNodeEntryKeysByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for id, keys := range groupKeys {
		entries[id] = keys
	}
	unrestricted, err := r.ListGroupUnrestrictedCustomNodeIDsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, id := range unrestricted {
		delete(entries, id)
	}
	return entries, nil
}
