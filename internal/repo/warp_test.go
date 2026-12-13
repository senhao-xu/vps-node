package repo_test

import (
	"context"
	"errors"
	"testing"

	"vps-node/internal/repo"
)

func warpAccountFixture(name string) repo.NewWarpAccount {
	return repo.NewWarpAccount{
		Name:          name,
		DeviceID:      "device-" + name,
		Reserved:      "1,2,3",
		AddressV4:     "172.16.0.2/32",
		AddressV6:     "2606:4700:110:8b36::1/128",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
		Endpoint:      "engage.cloudflareclient.com",
		EndpointPort:  2408,
		SecretEnc:     []byte{1, 2, 3},
	}
}

func TestWarpAccountCRUD(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	id, err := r.CreateWarpAccount(ctx, warpAccountFixture("acc-1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	acc, err := r.GetWarpAccount(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Name != "acc-1" || acc.Status != repo.WarpAccountStatusActive || acc.EndpointPort != 2408 || acc.Reserved != "1,2,3" {
		t.Fatalf("unexpected account: %+v", acc)
	}
	if string(acc.SecretEnc) != string([]byte{1, 2, 3}) {
		t.Fatalf("secret must round-trip verbatim: %+v", acc.SecretEnc)
	}

	patch := warpAccountFixture("acc-1-renamed")
	patch.EndpointPort = 2409
	patch.Status = ""
	if err := r.UpdateWarpAccountAndBump(ctx, id, patch, &[]string{repo.WarpAccountStatusPaused}[0], []byte{9}); err != nil {
		t.Fatalf("update: %v", err)
	}
	acc, _ = r.GetWarpAccount(ctx, id)
	if acc.Name != "acc-1-renamed" || acc.Status != repo.WarpAccountStatusPaused || acc.EndpointPort != 2409 || acc.SecretEnc[0] != 9 {
		t.Fatalf("patch must apply: %+v", acc)
	}

	// Omitting both acc.SecretEnc and secretEnc must preserve the stored secret.
	patchNoSecret := warpAccountFixture("acc-1-keep-secret")
	patchNoSecret.SecretEnc = nil
	if err := r.UpdateWarpAccountAndBump(ctx, id, patchNoSecret, nil, nil); err != nil {
		t.Fatalf("update without secret: %v", err)
	}
	acc, _ = r.GetWarpAccount(ctx, id)
	if acc.Name != "acc-1-keep-secret" || len(acc.SecretEnc) != 1 || acc.SecretEnc[0] != 9 {
		t.Fatalf("nil secret must preserve existing secret_enc: %+v", acc)
	}

	if err := r.SetWarpAccountStatus(ctx, id, repo.WarpAccountStatusActive); err != nil {
		t.Fatalf("status: %v", err)
	}
	acc, _ = r.GetWarpAccount(ctx, id)
	if acc.Status != repo.WarpAccountStatusActive {
		t.Fatalf("status flip must apply: %+v", acc)
	}

	if err := r.DeleteWarpAccount(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := r.GetWarpAccount(ctx, id); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("deleted account must be gone, got %v", err)
	}
}

// TestWarpAccountBinding enforces the 1:1 node binding: the partial unique
// index rejects a second concurrent binding, unbinding frees the account, and
// deleting a bound account is refused.
func TestWarpAccountBinding(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	accountID, err := r.CreateWarpAccount(ctx, warpAccountFixture("bound"))
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	nodeA := mustCreateNode(t, r, serverID, "warp-a", 10001)
	nodeB := mustCreateNode(t, r, serverID, "warp-b", 10002)

	rev0, _ := r.GetServerRevision(ctx, serverID)
	warpID := accountID
	if err := r.UpdateNodeAndBump(ctx, nodeA, serverID, "a.example.com", "warp-a", "shadowsocks", "", false, 10001, `{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil, nil, "", &warpID, nil); err != nil {
		t.Fatalf("bind node A: %v", err)
	}
	if rev, _ := r.GetServerRevision(ctx, serverID); rev <= rev0 {
		t.Fatal("binding a warp account must bump the server revision")
	}

	bindings, err := r.ListWarpAccountBindings(ctx)
	if err != nil || bindings[accountID] != nodeA {
		t.Fatalf("binding map must reflect node A: %v %v", bindings, err)
	}
	acc, err := r.GetWarpAccountByNode(ctx, nodeA)
	if err != nil || acc.ID != accountID {
		t.Fatalf("node lookup must find the account: %v %v", acc, err)
	}
	if _, err := r.GetWarpAccountByNode(ctx, nodeB); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("unbound node must have no account, got %v", err)
	}

	// A second binding to the same account violates the partial unique index.
	if err := r.UpdateNodeAndBump(ctx, nodeB, serverID, "b.example.com", "warp-b", "shadowsocks", "", false, 10002, `{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil, nil, "", &warpID, nil); err == nil {
		t.Fatal("binding a second node to one account must be rejected")
	}

	if err := r.DeleteWarpAccount(ctx, accountID); !errors.Is(err, repo.ErrWarpAccountBound) {
		t.Fatalf("deleting a bound account must be refused, got %v", err)
	}

	// Deleting the bound node frees the account (FK ON DELETE removes the column value).
	if err := r.DeleteNode(ctx, nodeA); err != nil {
		t.Fatalf("delete node: %v", err)
	}
	if err := r.DeleteWarpAccount(ctx, accountID); err != nil {
		t.Fatalf("delete freed account: %v", err)
	}
}

// TestWarpChainTargetValidation covers the create/update path rejection of a
// missing account reference.
func TestWarpChainTargetValidation(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	missing := int64(99999)
	_, err := r.CreateNodeAndBump(ctx, repo.NewNode{
		ServerID: serverID, Address: "w.example.com", Name: "warp-missing", Protocol: repo.ProtocolShadowsocks, Port: 10003,
		ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`, ChainWarpAccountID: &missing,
	})
	if !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("missing warp account must be rejected, got %v", err)
	}

	node := mustCreateNode(t, r, serverID, "plain", 10004)
	warpID, err := r.CreateWarpAccount(ctx, warpAccountFixture("ok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateNodeAndBump(ctx, node, serverID, "p.example.com", "plain", "shadowsocks", "", false, 10004, `{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil, nil, "", &warpID, nil); err != nil {
		t.Fatalf("bind existing account: %v", err)
	}
	if err := r.UpdateNodeAndBump(ctx, node, serverID, "p.example.com", "plain", "shadowsocks", "", false, 10004, `{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil, nil, "", &missing, nil); !errors.Is(err, repo.ErrInvalidChainTarget) {
		t.Fatalf("retarget to a missing account must be rejected, got %v", err)
	}
}
