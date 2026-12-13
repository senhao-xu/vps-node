package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func expiredUser(t *testing.T, r *repo.Repo, uuid string) int64 {
	t.Helper()
	id, err := r.CreateUser(context.Background(), repo.NewUser{
		UUID: uuid, Username: "user-" + uuid, TokenHash: "hash-" + uuid,
		Status: repo.UserStatusExpired,
	})
	if err != nil {
		t.Fatalf("create expired user: %v", err)
	}
	return id
}

func TestUpdateUserAndBumpRestoresExpiredOnRenewal(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	now := time.Now()

	userID := expiredUser(t, r, "renew-future")
	u, err := r.UpdateUserAndBump(ctx, userID, repo.UserPatch{
		SetExpiresAt: true,
		ExpiresAt:    timePtr(now.Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("renew with future expiry: %v", err)
	}
	if u.Status != repo.UserStatusActive {
		t.Fatalf("expired user renewed with a future expiry must restore active, got %q", u.Status)
	}

	userID = expiredUser(t, r, "renew-nil")
	u, err = r.UpdateUserAndBump(ctx, userID, repo.UserPatch{SetExpiresAt: true})
	if err != nil {
		t.Fatalf("renew with cleared expiry: %v", err)
	}
	if u.Status != repo.UserStatusActive {
		t.Fatalf("expired user renewed with nil expiry must restore active, got %q", u.Status)
	}

	userID = expiredUser(t, r, "renew-past")
	u, err = r.UpdateUserAndBump(ctx, userID, repo.UserPatch{
		SetExpiresAt: true,
		ExpiresAt:    timePtr(now.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatalf("renew with past expiry: %v", err)
	}
	if u.Status != repo.UserStatusExpired {
		t.Fatalf("renewal with a past expiry must keep expired, got %q", u.Status)
	}
}

func TestUpdateUserAndBumpExplicitStatusWins(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	now := time.Now()

	// Explicit disabled must survive a past expires_at in the same patch.
	active := mustCreateUser(t, r, "explicit-disabled")
	u, err := r.UpdateUserAndBump(ctx, active, repo.UserPatch{
		SetStatus:    true,
		Status:       repo.UserStatusDisabled,
		SetExpiresAt: true,
		ExpiresAt:    timePtr(now.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatalf("explicit disabled update: %v", err)
	}
	if u.Status != repo.UserStatusDisabled {
		t.Fatalf("explicit status must win over past expires_at, got %q", u.Status)
	}

	// No SetStatus and no SetExpiresAt leaves the stored status untouched.
	disabled, err := r.CreateUser(ctx, repo.NewUser{
		UUID: "keep-status", Username: "user-keep-status", TokenHash: "hash-keep-status",
		Status: repo.UserStatusDisabled, ExpiresAt: timePtr(now.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatalf("create disabled user: %v", err)
	}
	u, err = r.UpdateUserAndBump(ctx, disabled, repo.UserPatch{SetUsername: true, Username: "renamed"})
	if err != nil {
		t.Fatalf("rename-only update: %v", err)
	}
	if u.Status != repo.UserStatusDisabled {
		t.Fatalf("patch without status/expiry must keep the stored status, got %q", u.Status)
	}
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func TestUpdateServerAndBumpOnlyStatusChangesBump(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	revision := func() int64 {
		t.Helper()
		rev, err := r.GetServerRevision(ctx, serverID)
		if err != nil {
			t.Fatalf("get revision: %v", err)
		}
		return rev
	}

	s, err := r.UpdateServerAndBump(ctx, serverID, "s1", repo.ServerStatusActive, repo.ServerInventory{
		Notes:  "inventory edit",
		Region: "eu-central",
	})
	if err != nil {
		t.Fatalf("inventory-only update: %v", err)
	}
	if s.Notes != "inventory edit" || s.Region != "eu-central" {
		t.Fatalf("inventory fields must persist: %+v", s)
	}
	if rev := revision(); rev != 0 {
		t.Fatalf("inventory-only update must not bump the revision, got %d", rev)
	}

	if _, err := r.UpdateServerAndBump(ctx, serverID, "s1", repo.ServerStatusDisabled, repo.ServerInventory{}); err != nil {
		t.Fatalf("status update: %v", err)
	}
	if rev := revision(); rev != 1 {
		t.Fatalf("status change must bump the revision once, got %d", rev)
	}

	if _, err := r.UpdateServerAndBump(ctx, serverID, "s1", repo.ServerStatusDisabled, repo.ServerInventory{PriceCents: 900}); err != nil {
		t.Fatalf("same-status update: %v", err)
	}
	if rev := revision(); rev != 1 {
		t.Fatalf("update without a status change must not bump again, got %d", rev)
	}

	if _, err := r.UpdateServerAndBump(ctx, serverID, "s1", repo.ServerStatusActive, repo.ServerInventory{}); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if rev := revision(); rev != 2 {
		t.Fatalf("re-enable must bump the revision again, got %d", rev)
	}
}

func TestCreateNodeDoesNotBumpRevision(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	id, err := r.CreateNode(ctx, repo.NewNode{ServerID: serverID, Name: "n1", Protocol: repo.ProtocolVLESS, Port: 443})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	if id == 0 {
		t.Fatal("expected a node id")
	}
	rev, err := r.GetServerRevision(ctx, serverID)
	if err != nil || rev != 0 {
		t.Fatalf("CreateNode must not bump the revision, got %d %v", rev, err)
	}

	if _, err := r.CreateNodeAndBump(ctx, repo.NewNode{ServerID: serverID, Name: "n2", Protocol: repo.ProtocolVLESS, Port: 8443}); err != nil {
		t.Fatalf("create node and bump: %v", err)
	}
	rev, _ = r.GetServerRevision(ctx, serverID)
	if rev != 1 {
		t.Fatalf("CreateNodeAndBump must bump the revision once, got %d", rev)
	}
}

func ptrInt64(v int64) *int64 {
	return &v
}

func TestDeleteCustomNodeRejectsReferencedSource(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	custom := mustCreateCustomNode(t, r, "referenced", repo.CustomNodeSourceLinks)

	node := mustCreateNode(t, r, serverID, "entry", 1001)
	key := "a"
	for i := 0; i < 63; i++ {
		key += "a"
	}
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: "rs", Enabled: true, DefaultExit: `{"type":"direct"}`,
		Rules:   `[{"exit":{"type":"custom","custom_node_id":` + itoa64(custom) + `,"entry_key":"` + key + `"},"rule_sets":["cn"]}]`,
		NodeIDs: []int64{node},
	}); err != nil {
		t.Fatalf("create referencing ruleset: %v", err)
	}

	if err := r.DeleteCustomNode(ctx, custom); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("referenced custom delete must be rejected in tx, got %v", err)
	}
	if _, err := r.GetCustomNode(ctx, custom); err != nil {
		t.Fatalf("referenced custom node must survive, got %v", err)
	}

	ruleSets, err := r.ListRuleSets(ctx)
	if err != nil || len(ruleSets) != 1 {
		t.Fatalf("list rulesets: %v %v", ruleSets, err)
	}
	if err := r.DeleteRuleSetAndBump(ctx, ruleSets[0].ID); err != nil {
		t.Fatalf("delete ruleset: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, custom); err != nil {
		t.Fatalf("unreferenced custom delete must succeed: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, custom); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("double delete must be not found, got %v", err)
	}
}
