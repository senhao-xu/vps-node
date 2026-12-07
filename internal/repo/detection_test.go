package repo_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestCreateDetectionRunBumpsEpoch(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	if epoch, err := r.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 0 {
		t.Fatalf("initial epoch = %d %v, want 0", epoch, err)
	}

	now := time.Unix(1800000000, 0)
	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, `{"source":"ip.net.coffee"}`, now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if run.ID == 0 || run.ServerID != serverID || run.Type != repo.DetectionTypeIP {
		t.Fatalf("unexpected run: %+v", run)
	}
	if run.State != repo.DetectionStatePending || run.Error != "" || run.ParamsJSON != `{"source":"ip.net.coffee"}` {
		t.Fatalf("unexpected run state/params: %+v", run)
	}
	if !run.RequestedAt.Equal(now) {
		t.Fatalf("requested_at = %v, want %v", run.RequestedAt, now)
	}

	epoch, err := r.GetDetectionEpoch(ctx, serverID)
	if err != nil || epoch != 1 {
		t.Fatalf("epoch after create = %d %v, want 1", epoch, err)
	}

	if err := r.CompleteDetectionRun(ctx, run.ID, "", now); err != nil {
		t.Fatalf("complete run: %v", err)
	}
	run2, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Second))
	if err != nil {
		t.Fatalf("create run after terminal: %v", err)
	}
	epoch, _ = r.GetDetectionEpoch(ctx, serverID)
	if epoch != 2 {
		t.Fatalf("epoch = %d, want 2", epoch)
	}

	if got, err := r.GetDetectionRun(ctx, run2.ID); err != nil || got.ID != run2.ID {
		t.Fatalf("get run: %+v %v", got, err)
	}
	if _, err := r.GetDetectionRun(ctx, 99999); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	if epoch, err := r.GetDetectionEpoch(ctx, mustCreateServer(t, r, "s2")); err != nil || epoch != 0 {
		t.Fatalf("epoch must be per-server, got %d %v", epoch, err)
	}
}

func TestCreateDetectionRunConflictsOnActiveRun(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)

	if _, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("expected conflict on active run, got %v", err)
	}
	if _, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeUnlock, "", now); err != nil {
		t.Fatalf("other types are independent: %v", err)
	}

	if err := r.CompleteDetectionRun(ctx, 1, "", now.Add(time.Minute)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if _, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Minute)); err != nil {
		t.Fatalf("create must succeed once the previous run is terminal: %v", err)
	}
}

func TestDetectionRunStateTransitionsAreIdempotent(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)

	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	if err := r.ClaimDetectionRun(ctx, run.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	claimed, _ := r.GetDetectionRun(ctx, run.ID)
	if claimed.State != repo.DetectionStateRunning || !claimed.StartedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("unexpected claimed run: %+v", claimed)
	}

	if err := r.ClaimDetectionRun(ctx, run.ID, now.Add(2*time.Second)); err != nil {
		t.Fatalf("second claim must be a no-op: %v", err)
	}
	again, _ := r.GetDetectionRun(ctx, run.ID)
	if !again.StartedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("started_at must not move on re-claim: %+v", again)
	}

	if err := r.CompleteDetectionRun(ctx, run.ID, "", now.Add(3*time.Second)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	done, _ := r.GetDetectionRun(ctx, run.ID)
	if done.State != repo.DetectionStateCompleted || done.Error != "" || !done.FinishedAt.Equal(now.Add(3*time.Second)) {
		t.Fatalf("unexpected completed run: %+v", done)
	}

	if err := r.CompleteDetectionRun(ctx, run.ID, "late error", now.Add(4*time.Second)); err != nil {
		t.Fatalf("re-complete must be a no-op: %v", err)
	}
	final, _ := r.GetDetectionRun(ctx, run.ID)
	if final.State != repo.DetectionStateCompleted || final.Error != "" || !final.FinishedAt.Equal(now.Add(3*time.Second)) {
		t.Fatalf("terminal run must not change: %+v", final)
	}

	fail, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, fail.ID, "source down", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("complete failed run: %v", err)
	}
	failed, _ := r.GetDetectionRun(ctx, fail.ID)
	if failed.State != repo.DetectionStateFailed || failed.Error != "source down" {
		t.Fatalf("unexpected failed run: %+v", failed)
	}
}

func TestListDetectionRunsOrdering(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)

	first, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, first.ID, "", now); err != nil {
		t.Fatalf("complete: %v", err)
	}
	second, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Second))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := r.ClaimDetectionRun(ctx, second.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("claim: %v", err)
	}

	active, err := r.ListActiveDetectionRuns(ctx, serverID, repo.DetectionTypeIP)
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	if len(active) != 1 || active[0].ID != second.ID || active[0].State != repo.DetectionStateRunning {
		t.Fatalf("active runs must exclude terminal states, got %+v", active)
	}

	if err := r.CompleteDetectionRun(ctx, second.ID, "", now.Add(time.Minute)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if active, err := r.ListActiveDetectionRuns(ctx, serverID, repo.DetectionTypeIP); err != nil || len(active) != 0 {
		t.Fatalf("completed run must leave the active set: %d %v", len(active), err)
	}

	for i := 0; i < 12; i++ {
		run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Duration(i+2)*time.Second))
		if err != nil {
			t.Fatalf("create run %d: %v", i, err)
		}
		if err := r.CompleteDetectionRun(ctx, run.ID, "", run.RequestedAt); err != nil {
			t.Fatalf("complete: %v", err)
		}
	}

	recent, err := r.ListRecentDetectionRuns(ctx, serverID, 10)
	if err != nil {
		t.Fatalf("list recent: %v", err)
	}
	if len(recent) != 10 {
		t.Fatalf("expected 10 recent runs, got %d", len(recent))
	}
	for i := 1; i < len(recent); i++ {
		if recent[i-1].RequestedAt.Before(recent[i].RequestedAt) {
			t.Fatalf("recent runs must be newest first: %+v", recent)
		}
	}
}

func TestUpsertIPDetectionResults(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	detected := time.Unix(1800000000, 0)

	if err := r.UpsertIPDetectionResults(ctx, serverID, []repo.IPDetectionResult{
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "203.0.113.7", ASN: "AS4837", ASOrg: "CHINA UNICOM", Country: "CN", City: "Shanghai", IPType: "isp", Native: "native", Latitude: 31.22, Longitude: 121.45},
		{Source: "ip-api.com", IP: "203.0.113.7", Country: "cn", IPType: "hosting"},
	}, detected); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	results, err := r.ListIPDetectionResults(ctx, serverID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 snapshots, got %d", len(results))
	}
	if results[0].Source != "ip-api.com" || results[1].Source != "ip.net.coffee" {
		t.Fatalf("snapshots must be ordered by source: %+v", results)
	}
	coffee := results[1]
	if coffee.IPVersion != "v4" || coffee.ASN != "AS4837" || coffee.Native != "native" || coffee.Latitude != 31.22 {
		t.Fatalf("unexpected snapshot: %+v", coffee)
	}
	if !coffee.DetectedAt.Equal(detected) {
		t.Fatalf("detected_at = %v, want %v", coffee.DetectedAt, detected)
	}
	if results[0].IPVersion != "v4" || results[0].Country != "cn" {
		t.Fatalf("empty ip_version must default to v4; repo must store values as given (the detector uppercases), got %+v", results[0])
	}

	updated := detected.Add(time.Minute)
	if err := r.UpsertIPDetectionResults(ctx, serverID, []repo.IPDetectionResult{
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "198.51.100.9", ASN: "AS4134", ASOrg: "CHINANET", Country: "CN", City: "Beijing", IPType: "proxy", Native: "broadcast", Latitude: 39.9, Longitude: 116.4},
	}, updated); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	results, _ = r.ListIPDetectionResults(ctx, serverID)
	if len(results) != 2 {
		t.Fatalf("upsert must keep one row per source, got %d", len(results))
	}
	if results[1].IP != "198.51.100.9" || results[1].IPType != "proxy" || !results[1].DetectedAt.Equal(updated) {
		t.Fatalf("snapshot must be replaced on re-detect: %+v", results[1])
	}

	if results, err := r.ListIPDetectionResults(ctx, mustCreateServer(t, r, "s2")); err != nil || len(results) != 0 {
		t.Fatalf("snapshots must be scoped per server: %d %v", len(results), err)
	}
}

func TestDetectionCascadeDelete(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)

	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, run.ID, "", now); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := r.UpsertIPDetectionResults(ctx, serverID, []repo.IPDetectionResult{
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "203.0.113.7"},
	}, now); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if epoch, err := r.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 1 {
		t.Fatalf("epoch = %d %v, want 1", epoch, err)
	}

	if err := r.DeleteServer(ctx, serverID); err != nil {
		t.Fatalf("delete server: %v", err)
	}
	if _, err := r.GetDetectionRun(ctx, run.ID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("runs must cascade delete, got %v", err)
	}
	if results, err := r.ListIPDetectionResults(ctx, serverID); err != nil || len(results) != 0 {
		t.Fatalf("snapshots must cascade delete, got %d %v", len(results), err)
	}
	if epoch, err := r.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 0 {
		t.Fatalf("epoch must cascade delete, got %d %v", epoch, err)
	}
}

func TestDetectionRunRejectsUnknownType(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")

	if _, err := r.CreateDetectionRun(ctx, serverID, "mystery", "", time.Unix(1800000000, 0)); err == nil {
		t.Fatal("expected CHECK constraint failure for unknown type")
	} else if errors.Is(err, repo.ErrConflict) {
		t.Fatalf("unknown type must not surface as conflict: %v", err)
	} else if got := fmt.Sprintf("%T", err); got == "*repo.Repo" {
		t.Fatalf("unexpected error type %s", got)
	}
}
