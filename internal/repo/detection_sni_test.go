package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestUpsertSNIDetectionResults(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	detected := time.Unix(1800000000, 0)

	if err := r.UpsertSNIDetectionResults(ctx, serverID, []repo.SNIResult{
		{Host: "zulu.example.com", Status: "ok", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 200, CDN: "Direct", RTTMS: 40},
		{Host: "alpha.example.com", Status: "ok", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 200, CDN: "Fastly", RTTMS: 8},
		{Host: "mid.example.com", Status: "warn", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 301, RedirectHost: "other.example.com", CDN: "Akamai", Notes: "redirects to other.example.com", RTTMS: 9},
		{Host: "dead.example.com", Status: "fail", Notes: "dial failed"},
	}, detected); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	results, err := r.ListSNIDetectionResults(ctx, serverID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 snapshots, got %d", len(results))
	}
	for i, want := range []string{"alpha.example.com", "zulu.example.com", "mid.example.com", "dead.example.com"} {
		if results[i].Host != want {
			t.Fatalf("snapshots must rank ok->warn->fail then rtt: got %q at %d (%+v)", results[i].Host, i, results)
		}
	}
	dead := results[3]
	if dead.TLSVersion != "" || dead.HTTPStatus != 0 || !dead.DetectedAt.Equal(detected) {
		t.Fatalf("unexpected fail snapshot: %+v", dead)
	}

	updated := detected.Add(time.Minute)
	if err := r.UpsertSNIDetectionResults(ctx, serverID, []repo.SNIResult{
		{Host: "dead.example.com", Status: "ok", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 200, CDN: "Direct", RTTMS: 5},
	}, updated); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	results, _ = r.ListSNIDetectionResults(ctx, serverID)
	if len(results) != 4 {
		t.Fatalf("upsert must keep one row per host, got %d", len(results))
	}
	if results[0].Host != "dead.example.com" || results[0].RTTMS != 5 {
		t.Fatalf("snapshot must be replaced on re-detect: %+v", results[0])
	}

	if results, err := r.ListSNIDetectionResults(ctx, mustCreateServer(t, r, "s2")); err != nil || len(results) != 0 {
		t.Fatalf("snapshots must be scoped per server: %d %v", len(results), err)
	}
}

func TestCompleteSNIDetectionRun(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	now := time.Unix(1800000000, 0)
	detected := now.Add(time.Minute)

	run, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeSNI, `{"hosts":["www.kernel.org"]}`, now)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	applied, err := r.CompleteSNIDetectionRun(ctx, run, []repo.SNIResult{
		{Host: "www.kernel.org", Status: "ok", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 200, CDN: "Direct", RTTMS: 17},
	}, detected, "", now)
	if err != nil || !applied {
		t.Fatalf("complete: applied=%v err=%v", applied, err)
	}
	stored, err := r.GetDetectionRun(ctx, run.ID)
	if err != nil || stored.State != repo.DetectionStateCompleted || stored.Error != "" {
		t.Fatalf("run must be completed: %+v %v", stored, err)
	}
	results, err := r.ListSNIDetectionResults(ctx, serverID)
	if err != nil || len(results) != 1 || results[0].Host != "www.kernel.org" {
		t.Fatalf("snapshot must be stored: %v", err)
	}

	// Duplicate report hits the terminal-state no-op.
	applied, err = r.CompleteSNIDetectionRun(ctx, run, []repo.SNIResult{
		{Host: "other.example.com", Status: "fail"},
	}, detected.Add(time.Minute), "", now)
	if err != nil || applied {
		t.Fatalf("duplicate report must be a no-op: applied=%v err=%v", applied, err)
	}
	results, _ = r.ListSNIDetectionResults(ctx, serverID)
	if len(results) != 1 {
		t.Fatalf("duplicate report must not write snapshots: %+v", results)
	}

	// Failure path: error text recorded, no snapshots.
	failRun, err := r.CreateDetectionRun(ctx, serverID, repo.DetectionTypeSNI, "", now)
	if err != nil {
		t.Fatal(err)
	}
	applied, err = r.CompleteSNIDetectionRun(ctx, failRun, nil, detected.Add(2*time.Minute), "probe exploded", now)
	if err != nil || !applied {
		t.Fatalf("failed complete: applied=%v err=%v", applied, err)
	}
	stored, _ = r.GetDetectionRun(ctx, failRun.ID)
	if stored.State != repo.DetectionStateFailed || stored.Error != "probe exploded" {
		t.Fatalf("failed run must carry the error: %+v", stored)
	}
	results, _ = r.ListSNIDetectionResults(ctx, serverID)
	if len(results) != 1 {
		t.Fatalf("failed run must not write snapshots: %+v", results)
	}
}
