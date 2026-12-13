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

func seedChainPair(t *testing.T, r *repo.Repo) (entryServer, exitServer, exit int64) {
	t.Helper()
	entryServer = mustCreateServer(t, r, "entry")
	exitServer = mustCreateServer(t, r, "exit")
	exit = mustCreateNode(t, r, exitServer, "exit", 2001)
	if _, err := r.CreateNode(context.Background(), repo.NewNode{
		ServerID: entryServer, Name: "entry", Protocol: repo.ProtocolShadowsocks, Port: 1001,
		ChainNodeID: &exit,
	}); err != nil {
		t.Fatalf("create entry: %v", err)
	}
	return entryServer, exitServer, exit
}

func TestUpdateNodeAndBumpValidatesChainTargetInTx(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	entryServer, exitServer, exit := seedChainPair(t, r)

	seededEntries, err := r.ListNodesByChainTarget(ctx, exit)
	if err != nil || len(seededEntries) != 1 {
		t.Fatalf("seeded chain entry missing: %+v %v", seededEntries, err)
	}
	seededEntry := seededEntries[0].ID

	if err := r.UpdateNodeAndBump(ctx, exit, exitServer, "exit.example.com", "exit", "shadowsocks", "", false, 2001, "{}", nil, 1, "[]", ptrInt64(exit), nil, "", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("self chain must be rejected in tx, got %v", err)
	}

	// Disabling the exit must invalidate the entry's next chain write.
	if err := r.SetNodeStatus(ctx, exit, repo.NodeStatusDisabled); err != nil {
		t.Fatalf("disable exit: %v", err)
	}
	entry := mustCreateNode(t, r, entryServer, "entry2", 1002)
	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", ptrInt64(exit), nil, "", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("disabled chain target must be rejected in tx, got %v", err)
	}

	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", ptrInt64(99999), nil, "", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("missing chain target must be rejected in tx, got %v", err)
	}

	// Chaining exit→seededEntry closes the loop seededEntry→exit→seededEntry.
	if err := r.UpdateNodeAndBump(ctx, exit, exitServer, "exit.example.com", "exit", "shadowsocks", "", false, 2001, "{}", nil, 1, "[]", ptrInt64(seededEntry), nil, "", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("cycle must be rejected in tx, got %v", err)
	}

	custom := mustCreateCustomNode(t, r, "tx-custom", repo.CustomNodeSourceLinks)
	if err := r.UpdateCustomNode(ctx, custom, repo.UpdateCustomNodeParams{
		Name: "tx-custom", Status: repo.CustomNodeStatusDisabled,
	}); err != nil {
		t.Fatalf("disable custom: %v", err)
	}
	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", nil, ptrInt64(custom), "key", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("disabled custom chain target must be rejected in tx, got %v", err)
	}
	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", nil, ptrInt64(99999), "key", nil, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("missing custom chain target must be rejected in tx, got %v", err)
	}

	// A valid target still passes and the unlink path needs no validation.
	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", nil, nil, "", nil, nil); err != nil {
		t.Fatalf("unlink must not need chain validation: %v", err)
	}
	if err := r.SetNodeStatus(ctx, exit, repo.NodeStatusActive); err != nil {
		t.Fatalf("re-enable exit: %v", err)
	}
	if err := r.UpdateNodeAndBump(ctx, entry, entryServer, "entry.example.com", "entry2", "shadowsocks", "", false, 1002, "{}", nil, 1, "[]", ptrInt64(exit), nil, "", nil, nil); err != nil {
		t.Fatalf("re-enabled target must validate: %v", err)
	}
}

func ptrInt64(v int64) *int64 {
	return &v
}

func TestCreateNodeValidatesChainTargetInTx(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	if _, err := r.CreateNode(ctx, repo.NewNode{ServerID: serverID, Name: "bad", Protocol: repo.ProtocolShadowsocks, Port: 1001, ChainNodeID: ptrInt64(99999)}); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("missing chain target on create must be rejected, got %v", err)
	}
	custom := mustCreateCustomNode(t, r, "create-custom", repo.CustomNodeSourceLinks)
	if err := r.UpdateCustomNode(ctx, custom, repo.UpdateCustomNodeParams{
		Name: "create-custom", Status: repo.CustomNodeStatusDisabled,
	}); err != nil {
		t.Fatalf("disable custom: %v", err)
	}
	if _, err := r.CreateNode(ctx, repo.NewNode{ServerID: serverID, Name: "bad-custom", Protocol: repo.ProtocolShadowsocks, Port: 1002, ChainCustomNodeID: ptrInt64(custom), ChainCustomEntryKey: "key"}); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("disabled custom chain target on create must be rejected, got %v", err)
	}
	if nodes, err := r.ListNodesByServer(ctx, serverID); err != nil || len(nodes) != 0 {
		t.Fatalf("rejected creates must leave no rows, got %+v %v", nodes, err)
	}
}

func TestDeleteNodeAndBumpRejectsReferencedExit(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	_, exitServer, exit := seedChainPair(t, r)

	if err := r.DeleteNodeAndBump(ctx, exit, exitServer); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("referenced exit delete must be rejected in tx, got %v", err)
	}
	if _, err := r.GetNode(ctx, exit); err != nil {
		t.Fatalf("referenced exit must survive, got %v", err)
	}

	// After unlinking the entry the delete succeeds.
	entries, err := r.ListNodesByChainTarget(ctx, exit)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected referencing entries, got %+v %v", entries, err)
	}
	for _, e := range entries {
		if err := r.UpdateNodeAndBump(ctx, e.ID, e.ServerID, e.Address, e.Name, e.Protocol, e.IPv6Address, e.IPv6Enabled, e.Port, e.ProtocolSettings, e.SecretEnc, e.Rate, e.Tags, nil, nil, "", nil, nil); err != nil {
			t.Fatalf("unlink entry %d: %v", e.ID, err)
		}
	}
	if err := r.DeleteNodeAndBump(ctx, exit, exitServer); err != nil {
		t.Fatalf("unreferenced exit delete must succeed: %v", err)
	}
}

func TestDeleteCustomNodeRejectsReferencedSource(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	custom := mustCreateCustomNode(t, r, "referenced", repo.CustomNodeSourceLinks)

	entry, err := r.CreateNode(ctx, repo.NewNode{
		ServerID: serverID, Name: "entry", Protocol: repo.ProtocolShadowsocks, Port: 1001,
		ChainCustomNodeID: ptrInt64(custom), ChainCustomEntryKey: "key",
	})
	if err != nil {
		t.Fatalf("create chained entry: %v", err)
	}

	if err := r.DeleteCustomNode(ctx, custom); !errors.Is(err, repo.ErrChainTargetReferenced) {
		t.Fatalf("referenced custom delete must be rejected in tx, got %v", err)
	}
	if _, err := r.GetCustomNode(ctx, custom); err != nil {
		t.Fatalf("referenced custom node must survive, got %v", err)
	}

	if err := r.DeleteNode(ctx, entry); err != nil {
		t.Fatalf("delete entry: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, custom); err != nil {
		t.Fatalf("unreferenced custom delete must succeed: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, custom); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("double delete must be not found, got %v", err)
	}
}
