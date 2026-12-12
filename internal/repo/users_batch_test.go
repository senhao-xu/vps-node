package repo_test

import (
	"context"
	"testing"

	"vps-node/internal/repo"
)

func mustCreateUserWithNodes(t *testing.T, r *repo.Repo, uuid string, nodeIDs []int64) int64 {
	t.Helper()
	id, err := r.CreateUserWithNodes(context.Background(), repo.NewUser{
		UUID: uuid, Username: "user-" + uuid, TokenHash: "hash-" + uuid, Status: repo.UserStatusActive,
	}, nodeIDs)
	if err != nil {
		t.Fatalf("create user %s: %v", uuid, err)
	}
	return id
}

func mustSetUserGroups(t *testing.T, r *repo.Repo, userID int64, groupIDs []int64) {
	t.Helper()
	if _, err := r.SetUserGroupsAndBump(context.Background(), userID, groupIDs); err != nil {
		t.Fatalf("set user groups: %v", err)
	}
}

func userRowCount(t *testing.T, r *repo.Repo, table, column string, userID int64) int64 {
	t.Helper()
	var n int64
	if err := r.DB.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE `+column+` = ?`, userID).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func revisionOf(t *testing.T, r *repo.Repo, serverID int64) int64 {
	t.Helper()
	rev, err := r.GetServerRevision(context.Background(), serverID)
	if err != nil {
		t.Fatalf("revision of server %d: %v", serverID, err)
	}
	return rev
}

func TestBatchSetUserStatusAndBumpOncePerServer(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	n1 := mustCreateNode(t, r, s1, "n1", 443)
	n3 := mustCreateNode(t, r, s1, "n3", 8443)
	n2 := mustCreateNode(t, r, s2, "n2", 443)
	groupID := mustCreateGroup(t, r, "g", []int64{n2}, nil)

	uDirect := mustCreateUserWithNodes(t, r, "batch-a", []int64{n1})
	uGroup := mustCreateUserWithNodes(t, r, "batch-b", []int64{n3})
	mustSetUserGroups(t, r, uGroup, []int64{groupID})
	uSolo := mustCreateUserWithNodes(t, r, "batch-c", []int64{n1})

	rev1Before := revisionOf(t, r, s1)
	rev2Before := revisionOf(t, r, s2)

	updated, missing, err := r.BatchSetUserStatusAndBump(ctx, []int64{uDirect, uGroup, uSolo, 424242, uDirect}, repo.UserStatusDisabled)
	if err != nil {
		t.Fatalf("batch status: %v", err)
	}
	if updated != 3 {
		t.Fatalf("updated = %d, want 3 (duplicate id must not double count)", updated)
	}
	if len(missing) != 1 || missing[0] != 424242 {
		t.Fatalf("missing ids = %v, want [424242]", missing)
	}

	if rev := revisionOf(t, r, s1); rev != rev1Before+1 {
		t.Fatalf("s1 revision must bump exactly once despite two affected users, got %d -> %d", rev1Before, rev)
	}
	if rev := revisionOf(t, r, s2); rev != rev2Before+1 {
		t.Fatalf("s2 revision (group-inherited grant) must bump exactly once, got %d -> %d", rev2Before, rev)
	}

	for _, id := range []int64{uDirect, uGroup, uSolo} {
		u, err := r.GetUser(ctx, id)
		if err != nil {
			t.Fatalf("get user %d: %v", id, err)
		}
		if u.Status != repo.UserStatusDisabled {
			t.Fatalf("user %d status = %q, want disabled", id, u.Status)
		}
	}

	rev1Before = revisionOf(t, r, s1)
	updated, missing, err = r.BatchSetUserStatusAndBump(ctx, []int64{uDirect}, repo.UserStatusActive)
	if err != nil {
		t.Fatalf("batch re-enable: %v", err)
	}
	if updated != 1 || len(missing) != 0 {
		t.Fatalf("re-enable updated = %d missing = %v, want 1 / []", updated, missing)
	}
	if rev := revisionOf(t, r, s1); rev != rev1Before+1 {
		t.Fatalf("s1 revision must bump on re-enable, got %d -> %d", rev1Before, rev)
	}
}

func TestBatchSetUserStatusRollsBackOnFailure(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	s1 := mustCreateServer(t, r, "s1")
	n1 := mustCreateNode(t, r, s1, "n1", 443)
	u1 := mustCreateUserWithNodes(t, r, "rollback-a", []int64{n1})
	u2 := mustCreateUserWithNodes(t, r, "rollback-b", []int64{n1})

	revBefore := revisionOf(t, r, s1)

	// "bogus" violates the users.status CHECK constraint mid-transaction,
	// after which neither the status writes nor the revision bumps may survive.
	if _, _, err := r.BatchSetUserStatusAndBump(ctx, []int64{u1, u2}, "bogus"); err == nil {
		t.Fatal("invalid status must fail the transaction")
	}

	if rev := revisionOf(t, r, s1); rev != revBefore {
		t.Fatalf("failed batch must not bump revisions, got %d -> %d", revBefore, rev)
	}
	for _, id := range []int64{u1, u2} {
		u, err := r.GetUser(ctx, id)
		if err != nil {
			t.Fatalf("get user %d: %v", id, err)
		}
		if u.Status != repo.UserStatusActive {
			t.Fatalf("user %d must keep its status after rollback, got %q", id, u.Status)
		}
	}
}

func TestBatchDeleteMirrorsSingleDelete(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	n1 := mustCreateNode(t, r, s1, "n1", 443)
	n2 := mustCreateNode(t, r, s2, "n2", 443)
	groupID := mustCreateGroup(t, r, "g", []int64{n2}, nil)

	seed := func(uuid string, groupGrants bool) int64 {
		id := mustCreateUserWithNodes(t, r, uuid, []int64{n1})
		if groupGrants {
			mustSetUserGroups(t, r, id, []int64{groupID})
		}
		if err := r.CreateUserSubscription(ctx, id, "subhash-"+uuid, []byte("enc")); err != nil {
			t.Fatalf("seed subscription: %v", err)
		}
		_, err := r.DB.ExecContext(ctx,
			`INSERT INTO online_devices (user_id, node_id, server_id, ip, online, last_seen_at, created_at)
			 VALUES (?, ?, ?, '10.0.0.1', 1, 1, 1)`, id, n1, s1)
		if err != nil {
			t.Fatalf("seed device: %v", err)
		}
		return id
	}

	single := seed("single-del", false)
	batched := seed("batch-del", true)

	rev1Before := revisionOf(t, r, s1)
	rev2Before := revisionOf(t, r, s2)

	if err := r.DeleteUserAndBump(ctx, single); err != nil {
		t.Fatalf("single delete: %v", err)
	}
	deleted, missing, err := r.BatchDeleteUsersAndBump(ctx, []int64{batched, 424242})
	if err != nil {
		t.Fatalf("batch delete: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if len(missing) != 1 || missing[0] != 424242 {
		t.Fatalf("missing ids = %v, want [424242]", missing)
	}

	for _, id := range []int64{single, batched} {
		if _, err := r.GetUser(ctx, id); err == nil {
			t.Fatalf("user %d must be gone", id)
		}
		for _, check := range []struct{ table, column string }{
			{"user_nodes", "user_id"},
			{"user_groups", "user_id"},
			{"user_subscriptions", "user_id"},
			{"online_devices", "user_id"},
			{"user_custom_nodes", "user_id"},
		} {
			if n := userRowCount(t, r, check.table, check.column, id); n != 0 {
				t.Fatalf("user %d must have no %s rows after delete, got %d", id, check.table, n)
			}
		}
	}

	if rev := revisionOf(t, r, s1); rev != rev1Before+2 {
		t.Fatalf("s1 revision must bump once per deleted user (single + batch), got %d -> %d", rev1Before, rev)
	}
	if rev := revisionOf(t, r, s2); rev != rev2Before+1 {
		t.Fatalf("s2 revision must bump once for the group-inherited batch delete, got %d -> %d", rev2Before, rev)
	}
}

func TestBatchDeleteAllMissingIsNoOp(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	s1 := mustCreateServer(t, r, "s1")
	n1 := mustCreateNode(t, r, s1, "n1", 443)
	keeper := mustCreateUserWithNodes(t, r, "keeper", []int64{n1})

	revBefore := revisionOf(t, r, s1)
	deleted, missing, err := r.BatchDeleteUsersAndBump(ctx, []int64{keeper + 100, keeper + 101})
	if err != nil {
		t.Fatalf("all-missing delete: %v", err)
	}
	if deleted != 0 || len(missing) != 2 {
		t.Fatalf("deleted = %d missing = %v, want 0 / both ids", deleted, missing)
	}
	if rev := revisionOf(t, r, s1); rev != revBefore {
		t.Fatalf("no-op delete must not bump revisions, got %d -> %d", revBefore, rev)
	}
	if _, err := r.GetUser(ctx, keeper); err != nil {
		t.Fatalf("keeper must survive: %v", err)
	}
}
