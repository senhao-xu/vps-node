package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func mustCreateTemplateGroup(t *testing.T, r *repo.Repo, name string, nodeIDs []int64, p repo.GroupParams) int64 {
	t.Helper()
	p.Name = name
	p.NodeIDs = nodeIDs
	id, err := r.CreateGroup(context.Background(), p)
	if err != nil {
		t.Fatalf("create group %s: %v", name, err)
	}
	return id
}

func mustCreateUserWithSubscription(t *testing.T, r *repo.Repo, uuid string, groupIDs []int64, source string) int64 {
	t.Helper()
	id, err := r.CreateUserWithGrantsAndSubscription(context.Background(), repo.NewUser{
		UUID:          uuid,
		Username:      uuid,
		TokenHash:     "hash-" + uuid,
		Status:        repo.UserStatusActive,
		TrafficSource: source,
	}, nil, groupIDs, "subhash-"+uuid, []byte("subenc"))
	if err != nil {
		t.Fatalf("create user %s: %v", uuid, err)
	}
	return id
}

func templateParams(quota int64, mode string, speed, device int64) repo.GroupParams {
	return repo.GroupParams{
		TransferEnable:   quota,
		TrafficResetMode: mode,
		SpeedLimit:       speed,
		DeviceLimit:      device,
	}
}

// A group-source user created into a group materializes the template, and a
// template change re-materializes every group-source member (custom members
// stay untouched).
func TestGroupTemplateMaterialization(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	g1 := mustCreateTemplateGroup(t, r, "tpl", nil, templateParams(100*1024*1024*1024, repo.TrafficResetMonthlyCalendar, 50, 3))
	gID := mustCreateTemplateGroup(t, r, "plain", nil, repo.GroupParams{})

	follower := mustCreateUserWithSubscription(t, r, "uuid-tpl-follower", []int64{g1}, repo.TrafficSourceGroup)
	custom := mustCreateUserWithSubscription(t, r, "uuid-tpl-custom", []int64{gID}, repo.TrafficSourceCustom)

	u, err := r.GetUser(ctx, follower)
	if err != nil {
		t.Fatal(err)
	}
	if u.TransferEnable != 100*1024*1024*1024 || u.TrafficResetMode != repo.TrafficResetMonthlyCalendar ||
		u.SpeedLimit != 50 || u.DeviceLimit != 3 || u.TrafficSource != repo.TrafficSourceGroup {
		t.Fatalf("template must materialize on create: %+v", u)
	}
	if u.NextResetAt == nil {
		t.Fatal("materialized monthly reset must schedule next_reset_at")
	}

	if err := r.UpdateGroupAndBump(ctx, g1, templateParams(200*1024*1024*1024, repo.TrafficResetYearly, 20, 5)); err != nil {
		t.Fatalf("update template: %v", err)
	}
	u, _ = r.GetUser(ctx, follower)
	if u.TransferEnable != 200*1024*1024*1024 || u.TrafficResetMode != repo.TrafficResetYearly ||
		u.SpeedLimit != 20 || u.DeviceLimit != 5 {
		t.Fatalf("template change must re-materialize followers: %+v", u)
	}
	customU, _ := r.GetUser(ctx, custom)
	if customU.TransferEnable != 0 || customU.TrafficResetMode != repo.TrafficResetNone {
		t.Fatalf("custom member must stay untouched: %+v", customU)
	}
}

// Editing a template-covered field detaches the user; later template changes
// no longer apply. Switching back re-materializes.
func TestGroupTemplateCustomOverride(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	g1 := mustCreateTemplateGroup(t, r, "tpl", nil, templateParams(100, repo.TrafficResetNone, 0, 0))
	userID := mustCreateUserWithSubscription(t, r, "uuid-override", []int64{g1}, repo.TrafficSourceGroup)

	if _, err := r.UpdateUserAndBump(ctx, userID, repo.UserPatch{SetTransferEnable: true, TransferEnable: 500}); err != nil {
		t.Fatalf("edit quota: %v", err)
	}
	u, _ := r.GetUser(ctx, userID)
	if u.TrafficSource != repo.TrafficSourceCustom || u.TransferEnable != 500 {
		t.Fatalf("explicit edit must detach: %+v", u)
	}
	if err := r.UpdateGroupAndBump(ctx, g1, templateParams(999, repo.TrafficResetNone, 0, 0)); err != nil {
		t.Fatal(err)
	}
	u, _ = r.GetUser(ctx, userID)
	if u.TransferEnable != 500 {
		t.Fatalf("detached user must ignore template changes: %+v", u)
	}

	if _, err := r.UpdateUserAndBump(ctx, userID, repo.UserPatch{SetTrafficSource: true, TrafficSource: repo.TrafficSourceGroup}); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	u, _ = r.GetUser(ctx, userID)
	if u.TrafficSource != repo.TrafficSourceGroup || u.TransferEnable != 999 {
		t.Fatalf("reattach must materialize: %+v", u)
	}
}

// A group-source member whose depletion state flips when the template grows
// gets its server revisions bumped so agents see the revived user.
func TestGroupTemplateFlipBumpsRevision(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s-flip")
	nodeID := mustCreateNode(t, r, serverID, "n-flip", 443)
	g1 := mustCreateTemplateGroup(t, r, "small", []int64{nodeID}, templateParams(100, repo.TrafficResetNone, 0, 0))
	userID := mustCreateUserWithSubscription(t, r, "uuid-flip", []int64{g1}, repo.TrafficSourceGroup)

	if err := r.AddUserUsedBytes(ctx, userID, 100, 0); err != nil {
		t.Fatal(err)
	}
	before := revisionOrZero(t, r, serverID)
	if err := r.UpdateGroupAndBump(ctx, g1, templateParams(10000, repo.TrafficResetNone, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := revisionOrZero(t, r, serverID); got != before+1 {
		t.Fatalf("depletion flip must bump the server revision: %d -> %d", before, got)
	}
}

// Leaving the group or deleting it rolls group-source members back to the
// defaults; custom members keep their params.
func TestGroupTemplateRollback(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	g1 := mustCreateTemplateGroup(t, r, "gone", nil, templateParams(300, repo.TrafficResetMonthlyAnniversary, 10, 2))
	follower := mustCreateUserWithSubscription(t, r, "uuid-rollback", []int64{g1}, repo.TrafficSourceGroup)

	if _, err := r.SetUserGroupsAndBump(ctx, follower, nil); err != nil {
		t.Fatalf("leave group: %v", err)
	}
	u, _ := r.GetUser(ctx, follower)
	if u.TransferEnable != 0 || u.TrafficResetMode != repo.TrafficResetNone || u.SpeedLimit != 0 ||
		u.DeviceLimit != 0 || u.NextResetAt != nil || u.TrafficSource != repo.TrafficSourceCustom {
		t.Fatalf("leaving must roll back to defaults: %+v", u)
	}

	// Deleting the group rolls back its remaining followers.
	g2 := mustCreateTemplateGroup(t, r, "deleted", nil, templateParams(400, repo.TrafficResetYearly, 0, 0))
	follower2 := mustCreateUserWithSubscription(t, r, "uuid-delete-rollback", []int64{g2}, repo.TrafficSourceGroup)
	if err := r.DeleteGroupAndBump(ctx, g2); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	u2, _ := r.GetUser(ctx, follower2)
	if u2.TransferEnable != 0 || u2.TrafficSource != repo.TrafficSourceCustom || u2.NextResetAt != nil {
		t.Fatalf("delete must roll back followers: %+v", u2)
	}
}

// A materialized monthly reset is picked up by the scheduled sweep exactly
// like a hand-set reset.
func TestGroupTemplateResetSweep(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	g1 := mustCreateTemplateGroup(t, r, "sweep", nil, templateParams(1000, repo.TrafficResetMonthlyCalendar, 0, 0))
	userID := mustCreateUserWithSubscription(t, r, "uuid-sweep", []int64{g1}, repo.TrafficSourceGroup)
	if err := r.AddUserUsedBytes(ctx, userID, 500, 500); err != nil {
		t.Fatal(err)
	}

	u, _ := r.GetUser(ctx, userID)
	if u.NextResetAt == nil {
		t.Fatal("template must schedule the reset")
	}
	reset, err := r.ResetDueUsers(ctx, u.NextResetAt.UTC().Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if reset != 1 {
		t.Fatalf("due template follower must be reset, got %d", reset)
	}
	u, _ = r.GetUser(ctx, userID)
	if u.UsedBytes() != 0 || u.ResetCount != 1 || u.LastResetAt == nil {
		t.Fatalf("sweep must clear usage: %+v", u)
	}
	if u.TrafficSource != repo.TrafficSourceGroup {
		t.Fatalf("sweep must keep the source: %+v", u)
	}
}
