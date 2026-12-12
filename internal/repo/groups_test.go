package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func mustCreateGroup(t *testing.T, r *repo.Repo, name string, nodeIDs, customNodeIDs []int64) int64 {
	t.Helper()
	id, err := r.CreateGroup(context.Background(), repo.GroupParams{Name: name, NodeIDs: nodeIDs, CustomNodeIDs: customNodeIDs})
	if err != nil {
		t.Fatalf("create group %s: %v", name, err)
	}
	return id
}

// CountNodesByUser must count effective grants (direct ∪ group), matching the
// other count helpers.
func TestCountNodesByUserIncludesGroupGrants(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "uuid-count")
	serverID := mustCreateServer(t, r, "s1")
	directNode := mustCreateNode(t, r, serverID, "n1", 443)
	groupNode := mustCreateNode(t, r, serverID, "n2", 8443)
	groupID := mustCreateGroup(t, r, "g", []int64{groupNode}, nil)

	count, err := r.CountNodesByUser(ctx, userID)
	if err != nil || count != 0 {
		t.Fatalf("no grants yet: %d %v", count, err)
	}
	if err := r.AuthorizeUserNode(ctx, userID, directNode); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{groupID}); err != nil {
		t.Fatalf("join group: %v", err)
	}
	count, err = r.CountNodesByUser(ctx, userID)
	if err != nil || count != 2 {
		t.Fatalf("effective count must include the group node, got %d %v", count, err)
	}
}

// SetUserGroupsAndBump writes only the membership diff: unchanged members
// keep their created_at, no-op saves never bump, and only the changed groups'
// managed nodes bump their servers (custom-node-only groups never do). A user
// belongs to at most one group.
func TestSetUserGroupsAndBumpDiffAndTargetedBumps(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "uuid-ug")
	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	nodeS1 := mustCreateNode(t, r, s1, "n1", 443)
	nodeS2 := mustCreateNode(t, r, s2, "n2", 443)
	customID := mustCreateCustomNode(t, r, "c1", repo.CustomNodeSourceLinks)
	gNodeS1 := mustCreateGroup(t, r, "g-node-s1", []int64{nodeS1}, nil)
	gCustom := mustCreateGroup(t, r, "g-custom", nil, []int64{customID})
	gNodeS2 := mustCreateGroup(t, r, "g-node-s2", []int64{nodeS2}, nil)

	// Joining the custom-only group bumps nothing anywhere.
	rev1, rev2 := revisionOrZero(t, r, s1), revisionOrZero(t, r, s2)
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{gCustom}); err != nil {
		t.Fatalf("join custom group: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1 {
		t.Fatalf("custom-node-only group must not bump any server: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2 {
		t.Fatalf("custom-node-only group must not bump any server: %d -> %d", rev2, got)
	}

	// Switching to the s1 node group bumps only s1.
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{gNodeS1}); err != nil {
		t.Fatalf("join node group: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1+1 {
		t.Fatalf("joining a node group must bump its server once: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2 {
		t.Fatalf("switching groups must not touch unrelated servers: %d -> %d", rev2, got)
	}

	// Preserve created_at of the unchanged member across a later no-op write.
	if _, err := r.DB.ExecContext(ctx,
		`UPDATE user_groups SET created_at = 12345 WHERE user_id = ? AND group_id = ?`, userID, gNodeS1); err != nil {
		t.Fatalf("backdate membership: %v", err)
	}
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{gNodeS1}); err != nil {
		t.Fatalf("no-op save: %v", err)
	}
	var createdAt int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT created_at FROM user_groups WHERE user_id = ? AND group_id = ?`, userID, gNodeS1).Scan(&createdAt); err != nil {
		t.Fatalf("read membership: %v", err)
	}
	if createdAt != 12345 {
		t.Fatalf("unchanged member must keep created_at, got %d", createdAt)
	}

	// No-op save must not write or bump.
	rev1, rev2 = revisionOrZero(t, r, s1), revisionOrZero(t, r, s2)
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{gNodeS1}); err != nil {
		t.Fatalf("no-op save: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1 {
		t.Fatalf("no-op save must not bump s1: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2 {
		t.Fatalf("no-op save must not bump s2: %d -> %d", rev2, got)
	}

	// Switching to the s2 node group bumps both the abandoned and the new
	// group's servers.
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{gNodeS2}); err != nil {
		t.Fatalf("switch group: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1+1 {
		t.Fatalf("leaving a node group must bump its server: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2+1 {
		t.Fatalf("joining a node group must bump its server: %d -> %d", rev2, got)
	}

	// Leaving every group bumps the abandoned group's servers.
	if _, err := r.SetUserGroupsAndBump(ctx, userID, nil); err != nil {
		t.Fatalf("leave groups: %v", err)
	}
	if got := revisionOrZero(t, r, s2); got != rev2+2 {
		t.Fatalf("leaving a node group must bump its server: %d -> %d", rev2+1, got)
	}
	ids, err := r.ListGroupIDsByUser(ctx, userID)
	if err != nil || len(ids) != 0 {
		t.Fatalf("memberships must be gone: %v %v", ids, err)
	}
}

// SetUserNodesAndBump is a full overwrite of the direct layer, but only the
// added/removed nodes' servers may bump — an unchanged save must never bump
// the servers of the user's group-inherited grants.
func TestSetUserNodesAndBumpNoopAndTargetedBumps(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "uuid-un")
	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	nodeS1 := mustCreateNode(t, r, s1, "n1", 443)
	nodeS2 := mustCreateNode(t, r, s2, "n2", 443)
	groupID := mustCreateGroup(t, r, "g", []int64{nodeS1}, nil)
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{groupID}); err != nil {
		t.Fatalf("join group: %v", err)
	}
	if err := r.AuthorizeUserNode(ctx, userID, nodeS2); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	// Same set again: no bump anywhere, even though the user reaches s1 via
	// the group.
	rev1, rev2 := revisionOrZero(t, r, s1), revisionOrZero(t, r, s2)
	if _, err := r.SetUserNodesAndBump(ctx, userID, []int64{nodeS2}); err != nil {
		t.Fatalf("no-op save: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1 {
		t.Fatalf("no-op save must not bump group server: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2 {
		t.Fatalf("no-op save must not bump direct server: %d -> %d", rev2, got)
	}

	// Adding a node bumps only the added node's server.
	if _, err := r.SetUserNodesAndBump(ctx, userID, []int64{nodeS2, nodeS1}); err != nil {
		t.Fatalf("add node: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1+1 {
		t.Fatalf("added node must bump its server: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2 {
		t.Fatalf("kept node must not bump its server: %d -> %d", rev2, got)
	}

	// Clearing bumps both previously granted servers.
	rev1, rev2 = revisionOrZero(t, r, s1), revisionOrZero(t, r, s2)
	if _, err := r.SetUserNodesAndBump(ctx, userID, nil); err != nil {
		t.Fatalf("clear nodes: %v", err)
	}
	if got := revisionOrZero(t, r, s1); got != rev1+1 {
		t.Fatalf("removed node must bump its server: %d -> %d", rev1, got)
	}
	if got := revisionOrZero(t, r, s2); got != rev2+1 {
		t.Fatalf("removed node must bump its server: %d -> %d", rev2, got)
	}
}

// The server-scoped read paths must resolve group grants of the requested
// server without mixing in other servers' grants.
func TestServerScopedReadsResolveGroupGrants(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "uuid-scope")
	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	nodeS1 := mustCreateNode(t, r, s1, "n1", 443)
	nodeS2 := mustCreateNode(t, r, s2, "n2", 443)
	groupID := mustCreateGroup(t, r, "g", []int64{nodeS1}, nil)
	if _, err := r.SetUserGroupsAndBump(ctx, userID, []int64{groupID}); err != nil {
		t.Fatalf("join group: %v", err)
	}
	if err := r.AuthorizeUserNode(ctx, userID, nodeS2); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	nodeIDs, err := r.ListNodeIDsByServerWithUsers(ctx, s1)
	if err != nil || len(nodeIDs) != 1 || nodeIDs[0] != nodeS1 {
		t.Fatalf("s1 nodes with users = %v %v", nodeIDs, err)
	}
	nodeIDs, err = r.ListNodeIDsByServerWithUsers(ctx, s2)
	if err != nil || len(nodeIDs) != 1 || nodeIDs[0] != nodeS2 {
		t.Fatalf("s2 nodes with users = %v %v", nodeIDs, err)
	}

	pairs, err := r.ListUserNodePairsByServer(ctx, s1)
	if err != nil || len(pairs) != 1 || pairs[0].UserID != userID || pairs[0].NodeID != nodeS1 {
		t.Fatalf("s1 pairs = %v %v", pairs, err)
	}
	pairs, err = r.ListUserNodePairsByServer(ctx, s2)
	if err != nil || len(pairs) != 1 || pairs[0].UserID != userID || pairs[0].NodeID != nodeS2 {
		t.Fatalf("s2 pairs = %v %v", pairs, err)
	}

	now := time.Now()
	eligible, err := r.ListEligibleUsersByServer(ctx, s1, now)
	if err != nil || len(eligible) != 1 || eligible[0].ID != userID {
		t.Fatalf("s1 eligible = %v %v", eligible, err)
	}
	eligible, err = r.ListEligibleUsersByServer(ctx, s2, now)
	if err != nil || len(eligible) != 1 || eligible[0].ID != userID {
		t.Fatalf("s2 eligible = %v %v", eligible, err)
	}

	// Expiry reconciliation must notice a group-granted user too.
	futureStart := now.Add(2 * time.Minute)
	if err := r.SetUserExpiry(ctx, userID, &futureStart, nil); err != nil {
		t.Fatalf("set started_at: %v", err)
	}
	revBefore := revisionOrZero(t, r, s1)
	revAfter, err := r.ReconcileServerExpiry(ctx, s1, futureStart.Add(time.Second))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if revAfter <= revBefore {
		t.Fatalf("group-granted user start must bump s1, before=%d after=%d", revBefore, revAfter)
	}
}

// ListEffectiveNodeIDsByUsers must resolve exactly the same per-user grant
// sets as the single-user ListEffectiveNodeIDsByUser (direct ∪ group, ordered
// by node id), including empty slices for users without any grant.
func TestListEffectiveNodeIDsByUsersMatchesPerUser(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	directUser := mustCreateUser(t, r, "uuid-batch-direct")
	mixedUser := mustCreateUser(t, r, "uuid-batch-mixed")
	emptyUser := mustCreateUser(t, r, "uuid-batch-empty")
	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	n1 := mustCreateNode(t, r, s1, "n1", 443)
	n2 := mustCreateNode(t, r, s1, "n2", 8443)
	n3 := mustCreateNode(t, r, s2, "n3", 8444)
	groupID := mustCreateGroup(t, r, "g", []int64{n2, n3}, nil)

	if err := r.AuthorizeUserNode(ctx, directUser, n1); err != nil {
		t.Fatalf("authorize direct: %v", err)
	}
	if err := r.AuthorizeUserNode(ctx, mixedUser, n1); err != nil {
		t.Fatalf("authorize mixed: %v", err)
	}
	if _, err := r.SetUserGroupsAndBump(ctx, mixedUser, []int64{groupID}); err != nil {
		t.Fatalf("join group: %v", err)
	}

	userIDs := []int64{directUser, mixedUser, emptyUser, mixedUser}
	batch, err := r.ListEffectiveNodeIDsByUsers(ctx, userIDs)
	if err != nil {
		t.Fatalf("batch query: %v", err)
	}
	for _, id := range userIDs {
		perUser, err := r.ListEffectiveNodeIDsByUser(ctx, id)
		if err != nil {
			t.Fatalf("per-user query %d: %v", id, err)
		}
		got := batch[id]
		if got == nil {
			got = []int64{}
		}
		if len(got) != len(perUser) {
			t.Fatalf("user %d batch %v != per-user %v", id, got, perUser)
		}
		for i := range perUser {
			if got[i] != perUser[i] {
				t.Fatalf("user %d batch %v != per-user %v", id, got, perUser)
			}
		}
	}

	if got := batch[emptyUser]; got == nil || len(got) != 0 {
		t.Fatalf("user without grants must map to an empty slice, got %v", got)
	}
	if len(batch[mixedUser]) != 3 || batch[mixedUser][0] != n1 || batch[mixedUser][1] != n2 || batch[mixedUser][2] != n3 {
		t.Fatalf("mixed user must merge direct and group grants in order, got %v", batch[mixedUser])
	}

	empty, err := r.ListEffectiveNodeIDsByUsers(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty input: %v %v", empty, err)
	}
	if _, ok := empty[directUser]; ok {
		t.Fatal("empty input must not carry stale entries")
	}
}

func TestListGroupsByIDs(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	nodeID := mustCreateNode(t, r, mustCreateServer(t, r, "s1"), "n1", 443)
	customID := mustCreateCustomNode(t, r, "c1", repo.CustomNodeSourceLinks)
	g1 := mustCreateGroup(t, r, "g1", []int64{nodeID}, nil)
	g2 := mustCreateGroup(t, r, "g2", nil, []int64{customID})
	g3 := mustCreateGroup(t, r, "g3", nil, nil)

	groups, err := r.ListGroupsByIDs(ctx, nil)
	if err != nil || len(groups) != 0 {
		t.Fatalf("empty ids: %v %v", groups, err)
	}
	groups, err = r.ListGroupsByIDs(ctx, []int64{g3, g1})
	if err != nil {
		t.Fatalf("list by ids: %v", err)
	}
	if len(groups) != 2 || groups[0].ID != g1 || groups[1].ID != g3 {
		t.Fatalf("expected [g1 g3], got %+v", groups)
	}
	if len(groups[0].NodeIDs) != 1 || groups[0].NodeIDs[0] != nodeID {
		t.Fatalf("g1 node grants lost: %+v", groups[0])
	}
	if len(groups[1].NodeIDs) != 0 || len(groups[1].CustomNodeIDs) != 0 {
		t.Fatalf("g3 must have no grants: %+v", groups[1])
	}

	// Duplicated input still yields one row per group, with grants hydrated.
	groups, err = r.ListGroupsByIDs(ctx, []int64{g2, g2})
	if err != nil || len(groups) != 1 || groups[0].ID != g2 || len(groups[0].CustomNodeIDs) != 1 {
		t.Fatalf("duplicate ids must dedupe with grants: %+v %v", groups, err)
	}

	// Unknown ids are simply absent.
	groups, err = r.ListGroupsByIDs(ctx, []int64{g2, 424242})
	if err != nil || len(groups) != 1 || groups[0].ID != g2 {
		t.Fatalf("unknown id must be skipped: %+v %v", groups, err)
	}
}

func revisionOrZero(t *testing.T, r *repo.Repo, serverID int64) int64 {
	t.Helper()
	rev, err := r.GetServerRevision(context.Background(), serverID)
	if err != nil {
		t.Fatalf("get revision: %v", err)
	}
	return rev
}
