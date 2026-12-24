package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// RuleSet is one standalone traffic-split policy bound to inbound nodes. The
// exit payloads are the canonical JSON forms of singbox.ExitTarget and
// []singbox.RuleSetRule; the web layer validates them strictly before save.
type RuleSet struct {
	ID          int64
	Name        string
	Enabled     bool
	Position    int64
	DefaultExit string
	Rules       string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// NewRuleSet is the write payload; NodeIDs is the full binding set.
type NewRuleSet struct {
	Name        string
	Enabled     bool
	DefaultExit string
	Rules       string
	NodeIDs     []int64
}

// ruleSetExitRow mirrors one routing_ruleset_exits row; it decodes the exit
// JSON payloads for the relational projection.
type ruleSetExitRow struct {
	Type         string `json:"type"`
	NodeID       int64  `json:"node_id"`
	CustomNodeID int64  `json:"custom_node_id"`
	EntryKey     string `json:"entry_key"`
}

const ruleSetSelect = `SELECT id, name, enabled, position, default_exit, rules, created_at, updated_at FROM routing_rulesets`

func scanRuleSet(scan func(dest ...any) error) (RuleSet, error) {
	var (
		rs        RuleSet
		enabled   int
		createdAt int64
		updatedAt int64
	)
	if err := scan(&rs.ID, &rs.Name, &enabled, &rs.Position, &rs.DefaultExit, &rs.Rules, &createdAt, &updatedAt); err != nil {
		return RuleSet{}, mapErr(err)
	}
	rs.Enabled = enabled != 0
	rs.CreatedAt = toTime(createdAt)
	rs.UpdatedAt = toTime(updatedAt)
	return rs, nil
}

func (r *Repo) ListRuleSets(ctx context.Context) ([]RuleSet, error) {
	rows, err := r.DB.QueryContext(ctx, ruleSetSelect+` ORDER BY position, id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	ruleSets := []RuleSet{}
	for rows.Next() {
		rs, err := scanRuleSet(rows.Scan)
		if err != nil {
			return nil, err
		}
		ruleSets = append(ruleSets, rs)
	}
	return ruleSets, rows.Err()
}

func (r *Repo) GetRuleSet(ctx context.Context, id int64) (RuleSet, error) {
	row := r.DB.QueryRowContext(ctx, ruleSetSelect+` WHERE id = ?`, id)
	return scanRuleSet(row.Scan)
}

// ListRuleSetNodeIDs returns the bound node ids of one ruleset.
func (r *Repo) ListRuleSetNodeIDs(ctx context.Context, rulesetID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT node_id FROM routing_ruleset_nodes WHERE ruleset_id = ? ORDER BY node_id`, rulesetID)
}

// RuleSetWithNodes is a ruleset plus its bound node ids (list/detail views and
// the config build).
type RuleSetWithNodes struct {
	RuleSet
	NodeIDs []int64
}

// ListRuleSetsWithNodes returns every ruleset with bindings, position order
// first. The config build walks this list to resolve each node's effective
// policy (first enabled ruleset containing it).
func (r *Repo) ListRuleSetsWithNodes(ctx context.Context) ([]RuleSetWithNodes, error) {
	ruleSets, err := r.ListRuleSets(ctx)
	if err != nil {
		return nil, err
	}
	type binding struct {
		rulesetID int64
		nodeID    int64
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT ruleset_id, node_id FROM routing_ruleset_nodes ORDER BY ruleset_id, node_id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	byRuleset := map[int64][]int64{}
	for rows.Next() {
		var b binding
		if err := rows.Scan(&b.rulesetID, &b.nodeID); err != nil {
			return nil, mapErr(err)
		}
		byRuleset[b.rulesetID] = append(byRuleset[b.rulesetID], b.nodeID)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	out := make([]RuleSetWithNodes, 0, len(ruleSets))
	for _, rs := range ruleSets {
		out = append(out, RuleSetWithNodes{RuleSet: rs, NodeIDs: byRuleset[rs.ID]})
	}
	return out, nil
}

// CreateRuleSetAndBump inserts the ruleset with bindings and exit projection,
// rejects cycles, and bumps the affected servers.
func (r *Repo) CreateRuleSetAndBump(ctx context.Context, n NewRuleSet) (int64, error) {
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = insertRuleSetExec(ctx, tx, n)
		if err != nil {
			return err
		}
		if err := writeRuleSetChildrenExec(ctx, tx, id, n); err != nil {
			return err
		}
		if err := validateRuleSetCycleExec(ctx, tx, id); err != nil {
			return err
		}
		return bumpRuleSetServersExec(ctx, tx, id, nil, nil)
	})
	if err != nil {
		return 0, err
	}
	BumpContentEpoch()
	return id, nil
}

// UpdateRuleSetAndBump replaces name/enabled/position-independent fields,
// bindings and exits, re-validates cycles, and bumps the union of the old and
// new affected servers.
func (r *Repo) UpdateRuleSetAndBump(ctx context.Context, id int64, n NewRuleSet) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := getRuleSetExec(ctx, tx, id); err != nil {
			return err
		}
		oldBound, err := queryInt64s(ctx, tx, `SELECT node_id FROM routing_ruleset_nodes WHERE ruleset_id = ?`, id)
		if err != nil {
			return err
		}
		oldExitNodes, err := ruleSetExitNodeIDsExec(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE routing_rulesets SET name = ?, enabled = ?, default_exit = ?, rules = ?, updated_at = ? WHERE id = ?`,
			n.Name, boolInt(n.Enabled), n.DefaultExit, n.Rules, nowUnix(), id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM routing_ruleset_nodes WHERE ruleset_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM routing_ruleset_exits WHERE ruleset_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if err := writeRuleSetChildrenExec(ctx, tx, id, n); err != nil {
			return err
		}
		if err := validateRuleSetCycleExec(ctx, tx, id); err != nil {
			return err
		}
		return bumpRuleSetServersExec(ctx, tx, id, oldBound, oldExitNodes)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// DeleteRuleSetAndBump removes the ruleset (bindings and exit projection
// cascade) and bumps its bound and exit-target servers: those nodes fall back
// to direct.
func (r *Repo) DeleteRuleSetAndBump(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		bound, err := queryInt64s(ctx, tx, `SELECT node_id FROM routing_ruleset_nodes WHERE ruleset_id = ?`, id)
		if err != nil {
			return err
		}
		exitNodes, err := ruleSetExitNodeIDsExec(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM routing_rulesets WHERE id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return bumpRuleSetServersExec(ctx, tx, id, bound, exitNodes)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// ReorderRuleSetsAndBump assigns positions by list order. Ordering decides
// which ruleset wins for multi-bound nodes, so every bound node's server
// must resync.
func (r *Repo) ReorderRuleSetsAndBump(ctx context.Context, orderedIDs []int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		for i, id := range orderedIDs {
			res, err := tx.ExecContext(ctx,
				`UPDATE routing_rulesets SET position = ?, updated_at = ? WHERE id = ?`, i, nowUnix(), id)
			if err != nil {
				return mapErr(err)
			}
			if rowsAffected(res) == 0 {
				return ErrNotFound
			}
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT n.server_id FROM routing_ruleset_nodes rn JOIN nodes n ON n.id = rn.node_id`)
		if err != nil {
			return mapErr(err)
		}
		servers := []int64{}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return mapErr(err)
			}
			servers = append(servers, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return mapErr(err)
		}
		return bumpServersExec(ctx, tx, servers...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func getRuleSetExec(ctx context.Context, q execer, id int64) (RuleSet, error) {
	row := q.QueryRowContext(ctx, ruleSetSelect+` WHERE id = ?`, id)
	return scanRuleSet(row.Scan)
}

func insertRuleSetExec(ctx context.Context, q execer, n NewRuleSet) (int64, error) {
	now := nowUnix()
	res, err := q.ExecContext(ctx,
		`INSERT INTO routing_rulesets (name, enabled, position, default_exit, rules, created_at, updated_at)
		 VALUES (?, ?, (SELECT COALESCE(MAX(position), -1) + 1 FROM routing_rulesets), ?, ?, ?, ?)`,
		n.Name, boolInt(n.Enabled), n.DefaultExit, n.Rules, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

// writeRuleSetChildrenExec writes the bindings and the exit projection rows
// from the same canonical payloads the JSON columns store, so the two never
// disagree.
func writeRuleSetChildrenExec(ctx context.Context, q execer, rulesetID int64, n NewRuleSet) error {
	now := nowUnix()
	for _, nodeID := range dedupeInt64(n.NodeIDs) {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO routing_ruleset_nodes (ruleset_id, node_id, created_at) VALUES (?, ?, ?)`,
			rulesetID, nodeID, now); err != nil {
			return mapErr(err)
		}
	}
	var defaultExit ruleSetExitRow
	if err := json.Unmarshal([]byte(n.DefaultExit), &defaultExit); err != nil {
		return ErrInvalidRuleSetPayload
	}
	if err := insertRuleSetExitExec(ctx, q, rulesetID, -1, defaultExit); err != nil {
		return err
	}
	var rules []struct {
		Exit ruleSetExitRow `json:"exit"`
	}
	if n.Rules != "" {
		if err := json.Unmarshal([]byte(n.Rules), &rules); err != nil {
			return ErrInvalidRuleSetPayload
		}
	}
	for i, rule := range rules {
		if err := insertRuleSetExitExec(ctx, q, rulesetID, int64(i), rule.Exit); err != nil {
			return err
		}
	}
	return nil
}

func insertRuleSetExitExec(ctx context.Context, q execer, rulesetID, ruleIndex int64, exit ruleSetExitRow) error {
	var nodeID, customNodeID any
	switch exit.Type {
	case "managed":
		nodeID = exit.NodeID
	case "custom":
		customNodeID = exit.CustomNodeID
	case "direct", "warp":
	case "reject":
		// Reject references no node and no custom source, so it needs no
		// projection row: every reader of this table filters by node_id /
		// custom_node_id. rule_index therefore has gaps for reject slots; the
		// update path rewrites the whole ruleset's rows, so nothing dangles.
		return nil
	default:
		return ErrInvalidRuleSetPayload
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO routing_ruleset_exits (ruleset_id, rule_index, exit_type, node_id, custom_node_id, entry_key)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		rulesetID, ruleIndex, exit.Type, nodeID, customNodeID, exit.EntryKey)
	return mapErr(err)
}

// pruneServerExitRefsExec rewrites every ruleset referencing any node on
// serverID as a managed exit so both the JSON columns and routing_ruleset_exits
// stay in sync when serverID is cascade-deleted (preserving backup validation).
func pruneServerExitRefsExec(ctx context.Context, q execer, serverID int64) error {
	nodeIDs, err := queryInt64s(ctx, q, `SELECT id FROM nodes WHERE server_id = ?`, serverID)
	if err != nil {
		return err
	}
	if len(nodeIDs) == 0 {
		return nil
	}
	deletedNodes := make(map[int64]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		deletedNodes[id] = true
	}
	rulesetIDs, err := queryInt64s(ctx, q,
		`SELECT DISTINCT ruleset_id FROM routing_ruleset_exits WHERE node_id IN (SELECT id FROM nodes WHERE server_id = ?)`,
		serverID)
	if err != nil {
		return err
	}
	now := nowUnix()
	for _, rsID := range rulesetIDs {
		rs, err := getRuleSetExec(ctx, q, rsID)
		if err != nil {
			return err
		}
		var defaultExit ruleSetExitRow
		if err := json.Unmarshal([]byte(rs.DefaultExit), &defaultExit); err != nil {
			return ErrInvalidRuleSetPayload
		}
		newDefaultJSON := rs.DefaultExit
		if defaultExit.Type == "managed" && deletedNodes[defaultExit.NodeID] {
			defaultExit = ruleSetExitRow{Type: "direct"}
			newDefaultJSON = `{"type":"direct"}`
		}
		var rawRules []json.RawMessage
		if rs.Rules != "" {
			if err := json.Unmarshal([]byte(rs.Rules), &rawRules); err != nil {
				return ErrInvalidRuleSetPayload
			}
		}
		keptRaw := make([]json.RawMessage, 0, len(rawRules))
		keptExits := make([]ruleSetExitRow, 0, len(rawRules))
		for _, raw := range rawRules {
			var wrapper struct {
				Exit ruleSetExitRow `json:"exit"`
			}
			if err := json.Unmarshal(raw, &wrapper); err != nil {
				return ErrInvalidRuleSetPayload
			}
			if wrapper.Exit.Type == "managed" && deletedNodes[wrapper.Exit.NodeID] {
				continue
			}
			keptRaw = append(keptRaw, raw)
			keptExits = append(keptExits, wrapper.Exit)
		}
		newRulesBytes, err := json.Marshal(keptRaw)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`UPDATE routing_rulesets SET default_exit = ?, rules = ?, updated_at = ? WHERE id = ?`,
			newDefaultJSON, string(newRulesBytes), now, rsID); err != nil {
			return mapErr(err)
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM routing_ruleset_exits WHERE ruleset_id = ?`, rsID); err != nil {
			return mapErr(err)
		}
		if err := insertRuleSetExitExec(ctx, q, rsID, -1, defaultExit); err != nil {
			return err
		}
		for i, exit := range keptExits {
			if err := insertRuleSetExitExec(ctx, q, rsID, int64(i), exit); err != nil {
				return err
			}
		}
	}
	return nil
}

// ruleSetExitNodeIDsExec lists the managed exit target node ids of a ruleset
// (rules + default).
func ruleSetExitNodeIDsExec(ctx context.Context, q execer, rulesetID int64) ([]int64, error) {
	return queryInt64s(ctx, q,
		`SELECT node_id FROM routing_ruleset_exits WHERE ruleset_id = ? AND node_id IS NOT NULL`, rulesetID)
}

// bumpRuleSetServersExec bumps the servers whose rendered configs change when
// the ruleset changes: bound nodes' servers (route rules) and managed exit
// targets' servers (relay pseudo users). oldBound/oldExitNodes cover removals.
func bumpRuleSetServersExec(ctx context.Context, q execer, rulesetID int64, oldBound, oldExitNodes []int64) error {
	bound, err := queryInt64s(ctx, q, `SELECT node_id FROM routing_ruleset_nodes WHERE ruleset_id = ?`, rulesetID)
	if err != nil {
		return err
	}
	exitNodes, err := ruleSetExitNodeIDsExec(ctx, q, rulesetID)
	if err != nil {
		return err
	}
	nodeIDs := append(append([]int64{}, bound...), oldBound...)
	nodeIDs = append(nodeIDs, exitNodes...)
	nodeIDs = append(nodeIDs, oldExitNodes...)
	if len(nodeIDs) == 0 {
		return nil
	}
	servers, err := listServerIDsByNodesExec(ctx, q, nodeIDs)
	if err != nil {
		return err
	}
	return bumpServersExec(ctx, q, servers...)
}

// ListRuleSetRelayPairsForServer returns (exit node on this server, entry
// server) pairs that need relay pseudo users injected into the exit inbound:
// enabled rulesets targeting this server's nodes as managed exits.
func (r *Repo) ListRuleSetRelayPairsForServer(ctx context.Context, serverID int64) ([]RelayPair, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT e.node_id, bnode.server_id
		 FROM routing_ruleset_exits e
		 JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
		 JOIN routing_ruleset_nodes rn ON rn.ruleset_id = e.ruleset_id
		 JOIN nodes bnode ON bnode.id = rn.node_id
		 JOIN nodes x ON x.id = e.node_id
		 WHERE e.exit_type = 'managed' AND x.server_id = ?
		 ORDER BY e.node_id, bnode.server_id`, serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	pairs := []RelayPair{}
	for rows.Next() {
		var p RelayPair
		if err := rows.Scan(&p.ExitNodeID, &p.EntryServerID); err != nil {
			return nil, mapErr(err)
		}
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}

// RelayPair is one (exit node, entry server) relay credential pair.
type RelayPair struct {
	ExitNodeID    int64
	EntryServerID int64
}

// ListRuleSetIDsTargetingNode lists enabled rulesets that reference the node
// as a managed exit; their bound nodes' servers must resync when the node
// changes.
func (r *Repo) ListRuleSetIDsTargetingNode(ctx context.Context, nodeID int64) ([]int64, error) {
	return queryInt64s(ctx, r.DB,
		`SELECT DISTINCT e.ruleset_id FROM routing_ruleset_exits e
		 JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
		 WHERE e.node_id = ?`, nodeID)
}

// ListRuleSetBoundServersForIDs returns the servers of the nodes bound to the
// given rulesets.
func (r *Repo) ListRuleSetBoundServersForIDs(ctx context.Context, rulesetIDs []int64) ([]int64, error) {
	if len(rulesetIDs) == 0 {
		return nil, nil
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT n.server_id FROM routing_ruleset_nodes rn JOIN nodes n ON n.id = rn.node_id
		 WHERE rn.ruleset_id IN (`+inPlaceholders(len(rulesetIDs))+`)`,
		int64Args(rulesetIDs)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	servers := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		servers = append(servers, id)
	}
	return servers, rows.Err()
}

// ListRuleSetBoundServersTargetingCustom returns the servers of nodes bound to
// enabled rulesets referencing the custom source as an exit; their configs
// embed the resolved line and must refresh on source changes.
func (r *Repo) ListRuleSetBoundServersTargetingCustom(ctx context.Context, customNodeID int64) ([]int64, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT DISTINCT n.server_id
		 FROM routing_ruleset_exits e
		 JOIN routing_rulesets rs ON rs.id = e.ruleset_id AND rs.enabled = 1
		 JOIN routing_ruleset_nodes rn ON rn.ruleset_id = e.ruleset_id
		 JOIN nodes n ON n.id = rn.node_id
		 WHERE e.custom_node_id = ?`, customNodeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	servers := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		servers = append(servers, id)
	}
	return servers, rows.Err()
}

// ErrInvalidRuleSetPayload surfaces when the stored exit JSON cannot be
// projected (web validation should have caught it).
var ErrInvalidRuleSetPayload = errors.New("invalid ruleset exit payload")

// validateRuleSetCycleExec walks the routing graph from the ruleset's managed
// exit targets and rejects any path that returns to one of its bound nodes
// (A routes to B while B routes back to A, any depth, enabled rulesets only —
// disabled ones never render).
func validateRuleSetCycleExec(ctx context.Context, q execer, rulesetID int64) error {
	bound, err := queryInt64s(ctx, q, `SELECT node_id FROM routing_ruleset_nodes WHERE ruleset_id = ?`, rulesetID)
	if err != nil {
		return err
	}
	if len(bound) == 0 {
		return nil
	}
	boundSet := make(map[int64]bool, len(bound))
	for _, id := range bound {
		boundSet[id] = true
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&total); err != nil {
		return mapErr(err)
	}
	// adjacency: ruleset -> managed targets, node -> containing enabled rulesets
	targetsByRuleset := map[int64][]int64{}
	rows, err := q.QueryContext(ctx,
		`SELECT rs.id, e.node_id FROM routing_rulesets rs
		 JOIN routing_ruleset_exits e ON e.ruleset_id = rs.id
		 WHERE rs.enabled = 1 AND e.node_id IS NOT NULL`)
	if err != nil {
		return mapErr(err)
	}
	for rows.Next() {
		var rsID, nodeID int64
		if err := rows.Scan(&rsID, &nodeID); err != nil {
			rows.Close()
			return mapErr(err)
		}
		targetsByRuleset[rsID] = append(targetsByRuleset[rsID], nodeID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	rulesetsByNode := map[int64][]int64{}
	rows, err = q.QueryContext(ctx,
		`SELECT rn.node_id, rn.ruleset_id FROM routing_ruleset_nodes rn
		 JOIN routing_rulesets rs ON rs.id = rn.ruleset_id AND rs.enabled = 1`)
	if err != nil {
		return mapErr(err)
	}
	for rows.Next() {
		var nodeID, rsID int64
		if err := rows.Scan(&nodeID, &rsID); err != nil {
			rows.Close()
			return mapErr(err)
		}
		rulesetsByNode[nodeID] = append(rulesetsByNode[nodeID], rsID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}

	visited := map[int64]bool{}
	var walk func(nodeID int64, depth int) error
	walk = func(nodeID int64, depth int) error {
		if depth > int(total)+1 {
			return ErrChainCycle
		}
		if boundSet[nodeID] {
			return ErrChainCycle
		}
		if visited[nodeID] {
			return nil
		}
		visited[nodeID] = true
		for _, rsID := range rulesetsByNode[nodeID] {
			for _, target := range targetsByRuleset[rsID] {
				if err := walk(target, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, target := range targetsByRuleset[rulesetID] {
		if err := walk(target, 0); err != nil {
			return err
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
