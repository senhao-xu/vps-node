package repo_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"vps-node/internal/repo"
)

// Routing rulesets replace the per-node chain columns: one policy binds many
// nodes, exits resolve to managed nodes / custom lines / warp, and position
// order decides which policy wins for multi-bound nodes.

func directExit() string {
	return `{"type":"direct"}`
}

func managedExitJSON(nodeID int64) string {
	buf, _ := json.Marshal(map[string]any{"type": "managed", "node_id": nodeID})
	return string(buf)
}

func warpExitJSON() string {
	return `{"type":"warp"}`
}

func mustCreateRuleSet(t *testing.T, r *repo.Repo, name string, nodeIDs []int64, defaultExit string, rules string) int64 {
	t.Helper()
	id, err := r.CreateRuleSetAndBump(context.Background(), repo.NewRuleSet{
		Name: name, Enabled: true, DefaultExit: defaultExit, Rules: rules, NodeIDs: nodeIDs,
	})
	if err != nil {
		t.Fatalf("create ruleset %s: %v", name, err)
	}
	return id
}

func TestRuleSetCreateBumpsBoundAndExitServers(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")

	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)

	revA0, _ := r.GetServerRevision(ctx, serverA)
	revB0, _ := r.GetServerRevision(ctx, serverB)

	rules := `[{"exit":{"type":"managed","node_id":` + itoa64(exit) + `},"domains_suffix":["openai.com"]}]`
	id := mustCreateRuleSet(t, r, "split", []int64{entry}, managedExitJSON(exit), rules)

	revA1, _ := r.GetServerRevision(ctx, serverA)
	revB1, _ := r.GetServerRevision(ctx, serverB)
	if revA1 == revA0 {
		t.Fatal("creating a bound ruleset must bump the bound node's server")
	}
	if revB1 == revB0 {
		t.Fatal("creating a ruleset with a managed exit must bump the exit node's server (relay users)")
	}

	got, err := r.GetRuleSet(ctx, id)
	if err != nil {
		t.Fatalf("get ruleset: %v", err)
	}
	if got.DefaultExit != managedExitJSON(exit) || got.Rules != rules {
		t.Fatalf("payload must round-trip canonically, got %+v", got)
	}
	if !got.Enabled || got.Position != 0 {
		t.Fatalf("first ruleset must be enabled at position 0, got %+v", got)
	}
	nodeIDs, err := r.ListRuleSetNodeIDs(ctx, id)
	if err != nil || len(nodeIDs) != 1 || nodeIDs[0] != entry {
		t.Fatalf("bindings must round-trip: %v %v", nodeIDs, err)
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	digits := ""
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}

func TestRuleSetCycleValidation(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "s1")

	a := mustCreateNode(t, r, server, "a", 1001)
	b := mustCreateNode(t, r, server, "b", 1002)

	// RA: a → b (default exit managed b)
	ra := mustCreateRuleSet(t, r, "ra", []int64{a}, managedExitJSON(b), `[]`)

	// RB binding b → a closes the loop A→B→A.
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: "rb", Enabled: true, DefaultExit: managedExitJSON(a), Rules: `[]`, NodeIDs: []int64{b},
	}); !errors.Is(err, repo.ErrChainCycle) {
		t.Fatalf("two-ruleset cycle must be rejected, got %v", err)
	}

	// RB binding b → b (its own bound node) is a self loop.
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: "rb-self", Enabled: true, DefaultExit: managedExitJSON(b), Rules: `[]`, NodeIDs: []int64{b},
	}); !errors.Is(err, repo.ErrChainCycle) {
		t.Fatalf("self-referential exit must be rejected, got %v", err)
	}

	// Rule-level exits participate too.
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name:        "rb-rule",
		Enabled:     true,
		DefaultExit: directExit(),
		Rules:       `[{"exit":{"type":"managed","node_id":` + itoa64(a) + `},"rule_sets":["cn"]}]`,
		NodeIDs:     []int64{b},
	}); !errors.Is(err, repo.ErrChainCycle) {
		t.Fatalf("rule-level cycle must be rejected, got %v", err)
	}

	// A disabled ruleset does not participate: disabling RA makes b → a legal.
	if err := r.UpdateRuleSetAndBump(ctx, ra, repo.NewRuleSet{
		Name: "ra", Enabled: false, DefaultExit: managedExitJSON(b), Rules: `[]`, NodeIDs: []int64{a},
	}); err != nil {
		t.Fatalf("disable ra: %v", err)
	}
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: "rb", Enabled: true, DefaultExit: managedExitJSON(a), Rules: `[]`, NodeIDs: []int64{b},
	}); err != nil {
		t.Fatalf("cycle through a disabled ruleset must be allowed: %v", err)
	}

	// Updating RB to re-open the loop (re-enable RA) must fail on update.
	if err := r.UpdateRuleSetAndBump(ctx, ra, repo.NewRuleSet{
		Name: "ra", Enabled: true, DefaultExit: managedExitJSON(b), Rules: `[]`, NodeIDs: []int64{a},
	}); !errors.Is(err, repo.ErrChainCycle) {
		t.Fatalf("update re-opening a cycle must be rejected, got %v", err)
	}
}

func TestRuleSetUpdateAndDeleteBump(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)

	id := mustCreateRuleSet(t, r, "rs", []int64{entry}, managedExitJSON(exit), `[]`)
	revA1, _ := r.GetServerRevision(ctx, serverA)
	revB1, _ := r.GetServerRevision(ctx, serverB)

	// Unbinding (empty node list) bumps the old bound server; the exit target
	// stays so its server does not move.
	if err := r.UpdateRuleSetAndBump(ctx, id, repo.NewRuleSet{
		Name: "rs", Enabled: true, DefaultExit: managedExitJSON(exit), Rules: `[]`, NodeIDs: []int64{},
	}); err != nil {
		t.Fatalf("update ruleset: %v", err)
	}
	revA2, _ := r.GetServerRevision(ctx, serverA)
	revB2, _ := r.GetServerRevision(ctx, serverB)
	if revA2 == revA1 {
		t.Fatal("unbinding must bump the old bound server")
	}
	if revB2 == revB1 {
		t.Fatal("unbinding the last bound node removes the relay injection, so the exit server must bump too")
	}

	// Deleting the (now unbound) ruleset bumps its exit target server.
	revB3, _ := r.GetServerRevision(ctx, serverB)
	if err := r.DeleteRuleSetAndBump(ctx, id); err != nil {
		t.Fatalf("delete ruleset: %v", err)
	}
	revB4, _ := r.GetServerRevision(ctx, serverB)
	if revB4 == revB3 {
		t.Fatal("deleting a ruleset must bump the exit target server (relay removed)")
	}
	if _, err := r.GetRuleSet(ctx, id); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("deleted ruleset must be gone, got %v", err)
	}
	if _, err := r.ListRuleSetNodeIDs(ctx, id); err != nil {
		t.Fatalf("bindings must cascade: %v", err)
	}
}

func TestReorderRuleSetsAndBump(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "s1")
	n1 := mustCreateNode(t, r, server, "n1", 1001)
	n2 := mustCreateNode(t, r, server, "n2", 1002)

	rs1 := mustCreateRuleSet(t, r, "first", []int64{n1}, directExit(), `[]`)
	rs2 := mustCreateRuleSet(t, r, "second", []int64{n2}, directExit(), `[]`)

	rev0, _ := r.GetServerRevision(ctx, server)
	if err := r.ReorderRuleSetsAndBump(ctx, []int64{rs2, rs1}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	rev1, _ := r.GetServerRevision(ctx, server)
	if rev1 == rev0 {
		t.Fatal("reorder must bump bound node servers")
	}
	ruleSets, err := r.ListRuleSets(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(ruleSets) != 2 || ruleSets[0].ID != rs2 || ruleSets[1].ID != rs1 {
		t.Fatalf("order must follow the submitted ids, got %+v", ruleSets)
	}
}

func TestDeleteNodeBlockedWhileReferencedAsExit(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)
	mustCreateRuleSet(t, r, "rs", []int64{entry}, managedExitJSON(exit), `[]`)

	if err := r.DeleteNodeAndBump(ctx, exit, serverB); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("referenced exit must be delete-protected, got %v", err)
	}
	// The entry node itself (bound only) deletes fine; bindings cascade.
	if err := r.DeleteNodeAndBump(ctx, entry, serverA); err != nil {
		t.Fatalf("bound node must delete, bindings cascade: %v", err)
	}
	if _, err := r.GetRuleSet(ctx, mustGetOnlyRuleSet(t, r)); err != nil {
		t.Fatalf("ruleset must survive binding cascade: %v", err)
	}
}

func mustGetOnlyRuleSet(t *testing.T, r *repo.Repo) int64 {
	t.Helper()
	ruleSets, err := r.ListRuleSets(context.Background())
	if err != nil || len(ruleSets) != 1 {
		t.Fatalf("expected exactly one ruleset, got %v %v", ruleSets, err)
	}
	return ruleSets[0].ID
}

func TestRuleSetRelayPairs(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry-srv")
	serverB := mustCreateServer(t, r, "exit-srv")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)
	mustCreateRuleSet(t, r, "rs", []int64{entry}, managedExitJSON(exit), `[]`)

	pairs, err := r.ListRuleSetRelayPairsForServer(ctx, serverB)
	if err != nil {
		t.Fatalf("relay pairs: %v", err)
	}
	if len(pairs) != 1 || pairs[0].ExitNodeID != exit || pairs[0].EntryServerID != serverA {
		t.Fatalf("unexpected relay pairs: %+v", pairs)
	}
	pairs, err = r.ListRuleSetRelayPairsForServer(ctx, serverA)
	if err != nil || len(pairs) != 0 {
		t.Fatalf("entry server has no exit nodes, got %+v err=%v", pairs, err)
	}

	// Disabling the ruleset removes the relay requirement.
	if err := r.UpdateRuleSetAndBump(ctx, mustGetOnlyRuleSet(t, r), repo.NewRuleSet{
		Name: "rs", Enabled: false, DefaultExit: managedExitJSON(exit), Rules: `[]`, NodeIDs: []int64{entry},
	}); err != nil {
		t.Fatalf("disable ruleset: %v", err)
	}
	pairs, _ = r.ListRuleSetRelayPairsForServer(ctx, serverB)
	if len(pairs) != 0 {
		t.Fatalf("disabled rulesets must not inject relays, got %+v", pairs)
	}
}

func TestNodeUpdateBumpsReferencingRulesetServers(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)
	mustCreateRuleSet(t, r, "rs", []int64{entry}, managedExitJSON(exit), `[]`)

	revA, _ := r.GetServerRevision(ctx, serverA)
	revB, _ := r.GetServerRevision(ctx, serverB)
	if err := r.UpdateNodeAndBump(ctx, exit, serverB, "exit.example.com", "exit", "shadowsocks", "", false, 2001,
		`{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil); err != nil {
		t.Fatalf("update exit node: %v", err)
	}
	revA2, _ := r.GetServerRevision(ctx, serverA)
	revB2, _ := r.GetServerRevision(ctx, serverB)
	if revB2 == revB {
		t.Fatal("node update must bump its own server")
	}
	if revA2 == revA {
		t.Fatal("node update must bump servers of rulesets targeting it (outbound changes)")
	}
}

func TestDeleteServerCascadeReleasesWarpAndExitRefs(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)
	rsID := mustCreateRuleSet(t, r, "rs", []int64{entry}, managedExitJSON(exit), `[]`)

	// A warp account bound to the exit server.
	serverID := serverB
	if _, err := r.CreateWarpAccount(ctx, repo.NewWarpAccount{
		Name: "warp-b", PeerPublicKey: "pub", AddressV4: "172.16.0.2/32",
		EndpointPort: 2408, ServerID: &serverID,
	}); err != nil {
		t.Fatalf("create warp account: %v", err)
	}

	revA0, _ := r.GetServerRevision(ctx, serverA)
	if err := r.DeleteServerCascade(ctx, serverB); err != nil {
		t.Fatalf("server delete must clear routing exit references: %v", err)
	}
	revA1, _ := r.GetServerRevision(ctx, serverA)
	if revA1 == revA0 {
		t.Fatal("deleting the exit server must bump the referencing ruleset's bound server")
	}

	// The warp account returns to the pool unbound.
	accounts, err := r.ListWarpAccounts(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("warp account must survive server deletion: %v %v", accounts, err)
	}
	if accounts[0].ServerID != nil {
		t.Fatalf("warp account must be released, got server %v", *accounts[0].ServerID)
	}

	// The exit projection rows referencing the deleted server's nodes are
	// cleared (JSON keeps the dead reference; render skips unresolvable
	// targets), so nothing references the deleted node anymore.
	targeting, err := r.ListRuleSetIDsTargetingNode(ctx, exit)
	if err != nil || len(targeting) != 0 {
		t.Fatalf("exit projection rows must be cleared on server deletion: %v %v", targeting, err)
	}
	if _, err := r.GetRuleSet(ctx, rsID); err != nil {
		t.Fatalf("the referencing ruleset must survive: %v", err)
	}
}

func TestWarpAccountServerBinding(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "a")
	serverB := mustCreateServer(t, r, "b")

	revA0, _ := r.GetServerRevision(ctx, serverA)
	sa := serverA
	accA, err := r.CreateWarpAccount(ctx, repo.NewWarpAccount{
		Name: "acc-a", PeerPublicKey: "pub", AddressV4: "172.16.0.2/32",
		EndpointPort: 2408, ServerID: &sa,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	revA1, _ := r.GetServerRevision(ctx, serverA)
	if revA1 == revA0 {
		t.Fatal("binding an account must bump its server")
	}

	// One account per server.
	accB := sa
	if _, err := r.CreateWarpAccount(ctx, repo.NewWarpAccount{
		Name: "acc-dup", PeerPublicKey: "pub", AddressV4: "172.16.0.2/32",
		EndpointPort: 2408, ServerID: &accB,
	}); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("second account on one server must conflict, got %v", err)
	}

	got, err := r.GetWarpAccountByServer(ctx, serverA)
	if err != nil || got.ID != accA {
		t.Fatalf("GetWarpAccountByServer mismatch: %v %v", got, err)
	}
	if _, err := r.GetWarpAccountByServer(ctx, serverB); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("unbound server must be ErrNotFound, got %v", err)
	}

	// Rebinding bumps both servers.
	revA2, _ := r.GetServerRevision(ctx, serverA)
	revB0, _ := r.GetServerRevision(ctx, serverB)
	sb := serverB
	if err := r.UpdateWarpAccountAndBump(ctx, accA, repo.NewWarpAccount{
		Name: "acc-a", PeerPublicKey: "pub", AddressV4: "172.16.0.2/32",
		EndpointPort: 2408, ServerID: &sb,
	}, nil, nil); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	revA3, _ := r.GetServerRevision(ctx, serverA)
	revB1, _ := r.GetServerRevision(ctx, serverB)
	if revA3 == revA2 || revB1 == revB0 {
		t.Fatal("rebinding must bump the old and the new server")
	}

	// Unbinding (null) releases and bumps.
	revB2, _ := r.GetServerRevision(ctx, serverB)
	if err := r.UpdateWarpAccountAndBump(ctx, accA, repo.NewWarpAccount{
		Name: "acc-a", PeerPublicKey: "pub", AddressV4: "172.16.0.2/32",
		EndpointPort: 2408, ServerID: nil,
	}, nil, nil); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	revB3, _ := r.GetServerRevision(ctx, serverB)
	if revB3 == revB2 {
		t.Fatal("unbinding must bump the previously bound server")
	}
	if _, err := r.GetWarpAccountByServer(ctx, serverB); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("released server must have no account, got %v", err)
	}

	// Now the account deletes freely.
	if err := r.DeleteWarpAccount(ctx, accA); err != nil {
		t.Fatalf("unbound account must delete: %v", err)
	}
}

func TestCustomExitDeleteProtectionAndBump(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "s1")
	node := mustCreateNode(t, r, server, "n", 1001)
	source := mustCreateCustomNode(t, r, "ext", repo.CustomNodeSourceLinks)

	key := ""
	for i := 0; i < 64; i++ {
		key += "a"
	}
	rules := `[{"exit":{"type":"custom","custom_node_id":` + itoa64(source) + `,"entry_key":"` + key + `"},"rule_sets":["cn"]}]`
	mustCreateRuleSet(t, r, "rs", []int64{node}, directExit(), rules)

	// Deleting the referenced source is repo-level blocked (FK).
	if err := r.DeleteCustomNode(ctx, source); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("referenced custom source must be delete-protected, got %v", err)
	}
	// Refresh bump surface: bound servers of rulesets targeting the source.
	servers, err := r.ListRuleSetBoundServersTargetingCustom(ctx, source)
	if err != nil || len(servers) != 1 || servers[0] != server {
		t.Fatalf("unexpected bump surface: %v %v", servers, err)
	}
}

func rejectRuleJSON() string {
	return `[{"exit":{"type":"reject"},"domains_suffix":["ads.example.com"]}]`
}

// ruleSetExitProjection reads the routing_ruleset_exits rows of one ruleset as
// rule_index -> exit_type.
func ruleSetExitProjection(t *testing.T, r *repo.Repo, rulesetID int64) map[int64]string {
	t.Helper()
	rows, err := r.DB.QueryContext(context.Background(),
		`SELECT rule_index, exit_type FROM routing_ruleset_exits WHERE ruleset_id = ? ORDER BY rule_index`, rulesetID)
	if err != nil {
		t.Fatalf("read exit projection: %v", err)
	}
	defer rows.Close()
	projection := map[int64]string{}
	for rows.Next() {
		var index int64
		var exitType string
		if err := rows.Scan(&index, &exitType); err != nil {
			t.Fatalf("scan exit projection: %v", err)
		}
		if exitType == "reject" {
			t.Fatalf("reject must never write a projection row (rule_index %d)", index)
		}
		projection[index] = exitType
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read exit projection: %v", err)
	}
	return projection
}

func TestRuleSetRejectExitWritesNoProjectionRow(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverA := mustCreateServer(t, r, "entry")
	serverB := mustCreateServer(t, r, "exit")
	exit := mustCreateNode(t, r, serverB, "exit", 2001)
	entry := mustCreateNode(t, r, serverA, "entry", 1001)

	revA0, _ := r.GetServerRevision(ctx, serverA)
	revB0, _ := r.GetServerRevision(ctx, serverB)

	// Reject-only ruleset: no projection row for the rule slot, and only the
	// bound server bumps (reject contributes no exit node).
	id := mustCreateRuleSet(t, r, "reject-only", []int64{entry}, directExit(), rejectRuleJSON())
	projection := ruleSetExitProjection(t, r, id)
	if len(projection) != 1 || projection[-1] != "direct" {
		t.Fatalf("reject rule slot must write no row, got %+v", projection)
	}
	revA1, _ := r.GetServerRevision(ctx, serverA)
	revB1, _ := r.GetServerRevision(ctx, serverB)
	if revA1 == revA0 {
		t.Fatal("creating a bound ruleset must bump the bound node's server")
	}
	if revB1 != revB0 {
		t.Fatal("a reject rule must not bump an exit target server")
	}

	// A reject slot leaves a hole; the managed slot keeps its own index.
	rules := `[{"exit":{"type":"reject"},"domains_suffix":["ads.example.com"]},` +
		`{"exit":{"type":"managed","node_id":` + itoa64(exit) + `},"rule_sets":["cn"]}]`
	if err := r.UpdateRuleSetAndBump(ctx, id, repo.NewRuleSet{
		Name: "reject-only", Enabled: true, DefaultExit: directExit(), Rules: rules, NodeIDs: []int64{entry},
	}); err != nil {
		t.Fatalf("update ruleset with reject rule: %v", err)
	}
	projection = ruleSetExitProjection(t, r, id)
	if len(projection) != 2 || projection[-1] != "direct" || projection[1] != "managed" {
		t.Fatalf("expected default + managed rows only, got %+v", projection)
	}
	if _, has := projection[0]; has {
		t.Fatalf("the reject slot must stay empty, got %+v", projection)
	}
	targets, err := r.ListRuleSetIDsTargetingNode(ctx, exit)
	if err != nil || len(targets) != 1 || targets[0] != id {
		t.Fatalf("managed exit must stay projected: %v %v", targets, err)
	}

	// Rewriting drops the stale rows: no dangling projection for the removed
	// managed slot.
	if err := r.UpdateRuleSetAndBump(ctx, id, repo.NewRuleSet{
		Name: "reject-only", Enabled: true, DefaultExit: directExit(), Rules: rejectRuleJSON(), NodeIDs: []int64{entry},
	}); err != nil {
		t.Fatalf("rewrite ruleset: %v", err)
	}
	projection = ruleSetExitProjection(t, r, id)
	if len(projection) != 1 || projection[-1] != "direct" {
		t.Fatalf("update must leave no dangling projection rows, got %+v", projection)
	}
	if targets, err := r.ListRuleSetIDsTargetingNode(ctx, exit); err != nil || len(targets) != 0 {
		t.Fatalf("removed managed exit must free the node reference: %v %v", targets, err)
	}
}

func TestRuleSetRejectExitIsNotAGraphEdge(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "s1")
	a := mustCreateNode(t, r, server, "a", 1001)
	b := mustCreateNode(t, r, server, "b", 1002)

	// RA binds a and rejects; RB binds b and routes into a.
	ra := mustCreateRuleSet(t, r, "ra", []int64{a}, directExit(), rejectRuleJSON())
	mustCreateRuleSet(t, r, "rb", []int64{b}, managedExitJSON(a), `[]`)

	// Reject carries no managed edge, so RA must not close the loop back to a.
	if err := r.UpdateRuleSetAndBump(ctx, ra, repo.NewRuleSet{
		Name: "ra", Enabled: true, DefaultExit: directExit(),
		Rules: `[{"exit":{"type":"reject"},"domains_suffix":["ads.example.com"]},` +
			`{"exit":{"type":"direct"},"rule_sets":["cn"]}]`,
		NodeIDs: []int64{a},
	}); err != nil {
		t.Fatalf("reject rules must not participate in cycle detection: %v", err)
	}
	// The same ruleset with a managed edge a → b is still a cycle.
	if err := r.UpdateRuleSetAndBump(ctx, ra, repo.NewRuleSet{
		Name: "ra", Enabled: true, DefaultExit: managedExitJSON(b),
		Rules:   `[{"exit":{"type":"reject"},"domains_suffix":["ads.example.com"]}]`,
		NodeIDs: []int64{a},
	}); !errors.Is(err, repo.ErrChainCycle) {
		t.Fatalf("managed exit must still be cycle-checked, got %v", err)
	}

	// A reject rule never protects a node from deletion (it references none):
	// the bound-only node deletes, the managed exit target stays protected.
	if err := r.DeleteNodeAndBump(ctx, b, server); err != nil {
		t.Fatalf("a bound node must delete, bindings cascade: %v", err)
	}
	if err := r.DeleteNodeAndBump(ctx, a, server); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("managed exit protection must stay intact, got %v", err)
	}
}
