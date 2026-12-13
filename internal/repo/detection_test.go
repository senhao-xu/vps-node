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

func TestUpsertUnlockDetectionResults(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	detected := time.Unix(1800000000, 0)

	if err := r.UpsertUnlockDetectionResults(ctx, serverID, []repo.UnlockResult{
		{Platform: "netflix", Status: "true", Region: "US"},
		{Platform: "disney", Status: "false", Region: "CN"},
		{Platform: "chatgpt", Status: "reject"},
		{Platform: "claude", Status: "unknown"},
	}, detected); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	results, err := r.ListUnlockDetectionResults(ctx, serverID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 snapshots, got %d", len(results))
	}
	for i, want := range []string{"chatgpt", "claude", "disney", "netflix"} {
		if results[i].Platform != want {
			t.Fatalf("snapshots must be ordered by platform: %+v", results)
		}
	}
	netflix := results[3]
	if netflix.Status != "true" || netflix.Region != "US" || !netflix.DetectedAt.Equal(detected) {
		t.Fatalf("unexpected snapshot: %+v", netflix)
	}
	if results[2].Region != "CN" {
		t.Fatalf("region must persist verbatim: %+v", results[2])
	}

	updated := detected.Add(time.Minute)
	if err := r.UpsertUnlockDetectionResults(ctx, serverID, []repo.UnlockResult{
		{Platform: "netflix", Status: "reject", Region: ""},
	}, updated); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	results, _ = r.ListUnlockDetectionResults(ctx, serverID)
	if len(results) != 4 {
		t.Fatalf("upsert must keep one row per platform, got %d", len(results))
	}
	if results[3].Status != "reject" || results[3].Region != "" || !results[3].DetectedAt.Equal(updated) {
		t.Fatalf("snapshot must be replaced on re-detect: %+v", results[3])
	}

	if results, err := r.ListUnlockDetectionResults(ctx, mustCreateServer(t, r, "s2")); err != nil || len(results) != 0 {
		t.Fatalf("snapshots must be scoped per server: %d %v", len(results), err)
	}
}

func TestCompleteUnlockDetectionRun(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)
	detected := now.Add(time.Minute)

	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeUnlock, "", now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	applied, err := r.CompleteUnlockDetectionRun(ctx, run, []repo.UnlockResult{
		{Platform: "netflix", Status: "true", Region: "US"},
		{Platform: "gemini", Status: "false"},
	}, detected, "", now)
	if err != nil || !applied {
		t.Fatalf("complete: applied=%v err=%v", applied, err)
	}
	done, err := r.GetDetectionRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if done.State != repo.DetectionStateCompleted || done.Error != "" || !done.FinishedAt.Equal(detected) {
		t.Fatalf("unexpected completed run: %+v", done)
	}
	if !done.StartedAt.Equal(now) {
		t.Fatalf("claim must stamp started_at inside the tx: %+v", done)
	}
	results, err := r.ListUnlockDetectionResults(ctx, serverID)
	if err != nil || len(results) != 2 || results[0].Platform != "gemini" || results[1].Platform != "netflix" {
		t.Fatalf("snapshots must be stored: %+v %v", results, err)
	}
	if !results[0].DetectedAt.Equal(detected) {
		t.Fatalf("detected_at = %v, want %v", results[0].DetectedAt, detected)
	}

	late, err := r.CompleteUnlockDetectionRun(ctx, run, []repo.UnlockResult{
		{Platform: "netflix", Status: "unknown"},
	}, detected.Add(time.Hour), "", now)
	if err != nil || late {
		t.Fatalf("duplicate report must be a no-op, applied=%v err=%v", late, err)
	}
	results, _ = r.ListUnlockDetectionResults(ctx, serverID)
	if results[1].Status != "true" || !results[1].DetectedAt.Equal(detected) {
		t.Fatalf("duplicate report must not rewrite snapshots: %+v", results[1])
	}

	fail, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeUnlock, "", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("create failing run: %v", err)
	}
	applied, err = r.CompleteUnlockDetectionRun(ctx, fail, nil, detected, "all platforms failed", now.Add(2*time.Minute))
	if err != nil || !applied {
		t.Fatalf("complete failed run: applied=%v err=%v", applied, err)
	}
	failed, _ := r.GetDetectionRun(ctx, fail.ID)
	if failed.State != repo.DetectionStateFailed || failed.Error != "all platforms failed" {
		t.Fatalf("unexpected failed run: %+v", failed)
	}
	results, _ = r.ListUnlockDetectionResults(ctx, serverID)
	if len(results) != 2 {
		t.Fatalf("failed run must not store snapshots, got %d", len(results))
	}
}

func TestUpsertBackRouteDetectionResults(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	detected := time.Unix(1800000000, 0)

	if err := r.UpsertBackRouteDetectionResults(ctx, serverID, []repo.BackRouteResult{
		{City: "guangzhou", Telecom: "163", Unicom: "169", Mobile: "CMI"},
		{City: "shanghai", Telecom: "CN2 GIA", Unicom: "9929", Mobile: "CMIN2"},
		{City: "beijing", Telecom: "CN2 GT", Unicom: "4837", Mobile: "CMI Basic"},
	}, detected); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	results, err := r.ListBackRouteDetectionResults(ctx, serverID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 snapshots, got %d", len(results))
	}
	for i, want := range []string{"shanghai", "beijing", "guangzhou"} {
		if results[i].City != want {
			t.Fatalf("snapshots must follow the fixed city order, index %d = %s, want %s: %+v", i, results[i].City, want, results)
		}
	}
	if results[0].Telecom != "CN2 GIA" || results[0].Unicom != "9929" || results[0].Mobile != "CMIN2" {
		t.Fatalf("unexpected shanghai snapshot: %+v", results[0])
	}
	if results[1].Telecom != "CN2 GT" || results[1].Unicom != "4837" || results[1].Mobile != "CMI Basic" {
		t.Fatalf("unexpected beijing snapshot: %+v", results[1])
	}
	if !results[2].DetectedAt.Equal(detected) {
		t.Fatalf("detected_at = %v, want %v", results[2].DetectedAt, detected)
	}

	updated := detected.Add(time.Minute)
	if err := r.UpsertBackRouteDetectionResults(ctx, serverID, []repo.BackRouteResult{
		{City: "shanghai", Telecom: "163", Unicom: "169", Mobile: "CMI"},
	}, updated); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	results, _ = r.ListBackRouteDetectionResults(ctx, serverID)
	if len(results) != 3 {
		t.Fatalf("upsert must keep one row per city, got %d", len(results))
	}
	if results[0].Telecom != "163" || results[0].Unicom != "169" || results[0].Mobile != "CMI" || !results[0].DetectedAt.Equal(updated) {
		t.Fatalf("snapshot must be replaced on re-detect: %+v", results[0])
	}

	if results, err := r.ListBackRouteDetectionResults(ctx, mustCreateServer(t, r, "s2")); err != nil || len(results) != 0 {
		t.Fatalf("snapshots must be scoped per server: %d %v", len(results), err)
	}
}

func TestCompleteBackRouteDetectionRun(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)
	detected := now.Add(time.Minute)

	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeBackRoute, "", now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	applied, err := r.CompleteBackRouteDetectionRun(ctx, run, []repo.BackRouteResult{
		{City: "beijing", Telecom: "163", Unicom: "169", Mobile: "CMI"},
		{City: "shanghai", Telecom: "CN2 GIA", Unicom: "9929", Mobile: "CMIN2"},
	}, detected, "", now)
	if err != nil || !applied {
		t.Fatalf("complete: applied=%v err=%v", applied, err)
	}
	done, err := r.GetDetectionRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if done.State != repo.DetectionStateCompleted || done.Error != "" || !done.FinishedAt.Equal(detected) {
		t.Fatalf("unexpected completed run: %+v", done)
	}
	if !done.StartedAt.Equal(now) {
		t.Fatalf("claim must stamp started_at inside the tx: %+v", done)
	}
	results, err := r.ListBackRouteDetectionResults(ctx, serverID)
	if err != nil || len(results) != 2 || results[0].City != "shanghai" || results[1].City != "beijing" {
		t.Fatalf("snapshots must be stored: %+v %v", results, err)
	}
	if !results[0].DetectedAt.Equal(detected) {
		t.Fatalf("detected_at = %v, want %v", results[0].DetectedAt, detected)
	}

	late, err := r.CompleteBackRouteDetectionRun(ctx, run, []repo.BackRouteResult{
		{City: "shanghai", Telecom: "163", Unicom: "169", Mobile: "CMI"},
	}, detected.Add(time.Hour), "", now)
	if err != nil || late {
		t.Fatalf("duplicate report must be a no-op, applied=%v err=%v", late, err)
	}
	results, _ = r.ListBackRouteDetectionResults(ctx, serverID)
	if results[0].Telecom != "CN2 GIA" || !results[0].DetectedAt.Equal(detected) {
		t.Fatalf("duplicate report must not rewrite snapshots: %+v", results[0])
	}

	fail, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeBackRoute, "", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("create failing run: %v", err)
	}
	applied, err = r.CompleteBackRouteDetectionRun(ctx, fail, nil, detected, "mtr not found", now.Add(2*time.Minute))
	if err != nil || !applied {
		t.Fatalf("complete failed run: applied=%v err=%v", applied, err)
	}
	failed, _ := r.GetDetectionRun(ctx, fail.ID)
	if failed.State != repo.DetectionStateFailed || failed.Error != "mtr not found" {
		t.Fatalf("unexpected failed run: %+v", failed)
	}
	results, _ = r.ListBackRouteDetectionResults(ctx, serverID)
	if len(results) != 2 {
		t.Fatalf("failed run must not store snapshots, got %d", len(results))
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
	if err := r.UpsertUnlockDetectionResults(ctx, serverID, []repo.UnlockResult{
		{Platform: "netflix", Status: "true", Region: "US"},
	}, now); err != nil {
		t.Fatalf("unlock upsert: %v", err)
	}
	if err := r.UpsertBackRouteDetectionResults(ctx, serverID, []repo.BackRouteResult{
		{City: "shanghai", Telecom: "CN2 GIA", Unicom: "9929", Mobile: "CMIN2"},
	}, now); err != nil {
		t.Fatalf("back_route upsert: %v", err)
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
	if results, err := r.ListUnlockDetectionResults(ctx, serverID); err != nil || len(results) != 0 {
		t.Fatalf("unlock snapshots must cascade delete, got %d %v", len(results), err)
	}
	if results, err := r.ListBackRouteDetectionResults(ctx, serverID); err != nil || len(results) != 0 {
		t.Fatalf("back_route snapshots must cascade delete, got %d %v", len(results), err)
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

func TestFailStaleDetectionRuns(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)
	r.Now = func() time.Time { return now }

	oldPending, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("create old pending: %v", err)
	}
	oldRunning, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeUnlock, "", now.Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("create old running: %v", err)
	}
	if err := r.ClaimDetectionRun(ctx, oldRunning.ID, now.Add(-time.Hour)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	// Claim time (started_at) keys the stale horizon for running runs.
	freshPending, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeBackRoute, "", now)
	if err != nil {
		t.Fatalf("create fresh pending: %v", err)
	}

	failed, err := r.FailStaleDetectionRuns(ctx, now.Add(-15*time.Minute))
	if err != nil {
		t.Fatalf("fail stale: %v", err)
	}
	if failed != 2 {
		t.Fatalf("expected 2 stale runs failed, got %d", failed)
	}

	stalePending, _ := r.GetDetectionRun(ctx, oldPending.ID)
	if stalePending.State != repo.DetectionStateFailed || stalePending.Error == "" || !stalePending.FinishedAt.Equal(now) {
		t.Fatalf("stale pending must be failed with reason and current finish time: %+v", stalePending)
	}
	staleRunning, _ := r.GetDetectionRun(ctx, oldRunning.ID)
	if staleRunning.State != repo.DetectionStateFailed || staleRunning.Error == "" || !staleRunning.FinishedAt.Equal(now) {
		t.Fatalf("stale running must be failed with current finish time: %+v", staleRunning)
	}
	fresh, _ := r.GetDetectionRun(ctx, freshPending.ID)
	if fresh.State != repo.DetectionStatePending {
		t.Fatalf("fresh run must stay pending: %+v", fresh)
	}

	// Terminal runs are never touched and the sweep is idempotent.
	failedAgain, err := r.FailStaleDetectionRuns(ctx, now.Add(-15*time.Minute))
	if err != nil || failedAgain != 0 {
		t.Fatalf("stale sweep must be idempotent: %d %v", failedAgain, err)
	}

	// Freeing the active-run slot allows a new run of the same type.
	if _, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Minute)); err != nil {
		t.Fatalf("active slot must be free after reclaim: %v", err)
	}
}

func TestDeleteOldDetectionRuns(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)

	oldCompleted, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(-48*time.Hour))
	if err != nil {
		t.Fatalf("create old: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, oldCompleted.ID, "", now.Add(-24*time.Hour)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	oldFailed, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeUnlock, "", now.Add(-48*time.Hour))
	if err != nil {
		t.Fatalf("create old failed: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, oldFailed.ID, "boom", now.Add(-24*time.Hour)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	freshCompleted, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeBackRoute, "", now.Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("create fresh: %v", err)
	}
	if err := r.CompleteDetectionRun(ctx, freshCompleted.ID, "", now.Add(-time.Hour)); err != nil {
		t.Fatalf("complete: %v", err)
	}

	deleted, err := r.DeleteOldDetectionRuns(ctx, now.Add(-2*time.Hour), 500)
	if err != nil {
		t.Fatalf("delete old: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected 2 old terminal runs deleted, got %d", deleted)
	}
	if _, err := r.GetDetectionRun(ctx, oldCompleted.ID); err == nil {
		t.Fatal("old completed run must be deleted")
	}
	if _, err := r.GetDetectionRun(ctx, oldFailed.ID); err == nil {
		t.Fatal("old failed run must be deleted")
	}
	if _, err := r.GetDetectionRun(ctx, freshCompleted.ID); err != nil {
		t.Fatalf("fresh run must survive: %v", err)
	}

	// Bounded batches: a small limit deletes in slices until drained.
	completed, _ := r.ListRecentDetectionRuns(ctx, serverID, 100)
	deleted = 0
	for {
		n, err := r.DeleteOldDetectionRuns(ctx, now, 1)
		if err != nil {
			t.Fatalf("bounded delete: %v", err)
		}
		deleted += n
		if n < 1 {
			break
		}
	}
	if deleted != int64(len(completed)) {
		t.Fatalf("bounded drain must remove every terminal run: %d of %d", deleted, len(completed))
	}
}
