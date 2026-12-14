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

// Deleting a bound account cascades: the row goes away and the machine it was
// bound to is bumped, so the agent drops the tunnel from the rendered config.
func TestWarpAccountDeleteCascadesBoundServer(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	server := mustCreateServer(t, r, "cascade-srv")

	rev0, err := r.GetServerRevision(ctx, server)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}

	fixture := warpAccountFixture("acc-cascade")
	fixture.ServerID = &server
	id, err := r.CreateWarpAccount(ctx, fixture)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	rev1, _ := r.GetServerRevision(ctx, server)
	if rev1 == rev0 {
		t.Fatal("binding an account must bump its server")
	}

	if err := r.DeleteWarpAccount(ctx, id); err != nil {
		t.Fatalf("deleting a bound account must cascade, got %v", err)
	}
	if _, err := r.GetWarpAccount(ctx, id); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("deleted account must be gone, got %v", err)
	}
	if _, err := r.GetWarpAccountByServer(ctx, server); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("server must have no account after a cascade delete, got %v", err)
	}
	rev2, _ := r.GetServerRevision(ctx, server)
	if rev2 == rev1 {
		t.Fatal("cascade delete must bump the previously bound server")
	}
}
