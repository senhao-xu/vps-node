package web_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func detectionResultsPayload(runID int64, ok bool, finishedAt time.Time, results []map[string]any) map[string]any {
	payload := map[string]any{
		"run_id":      runID,
		"type":        "ip",
		"ok":          ok,
		"error":       "",
		"started_at":  finishedAt.Add(-5 * time.Second).UTC().Format(time.RFC3339),
		"finished_at": finishedAt.UTC().Format(time.RFC3339),
	}
	if results != nil {
		payload["results"] = results
	}
	return payload
}

func ipResultItem(source string) map[string]any {
	return map[string]any{
		"source": source, "ip_version": "v4", "ip": "203.0.113.7",
		"asn": "AS4837", "as_org": "CHINA UNICOM Backbone", "country": "CN", "city": "Shanghai",
		"ip_type": "isp", "native": "native", "latitude": 31.22, "longitude": 121.45,
	}
}

func TestAgentDetectionPendingScope(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverA := e.seedServer(t, "a")
	serverB := e.seedServer(t, "b")
	tokenA := e.agentKey(t, cookie, serverA)
	tokenB := e.agentKey(t, cookie, serverB)

	resp, body := e.doAgent(t, "GET", "/api/agent/detections/pending", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pending without key must be 401, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.doAgent(t, "GET", "/api/agent/detections/pending", nil, tokenA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["epoch"].(float64) != 0 {
		t.Fatalf("initial epoch must be 0, got %s", body)
	}
	if runs, ok := m["runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("initial runs must be empty, got %s", body)
	}

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverA),
		map[string]any{"params": map[string]any{"source": "ip-api.com"}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.doAgent(t, "GET", "/api/agent/detections/pending", nil, tokenA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending after create: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["epoch"].(float64) != 1 {
		t.Fatalf("epoch must be 1 after create, got %s", body)
	}
	runs := m["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("expected 1 pending run, got %s", body)
	}
	offer := runs[0].(map[string]any)
	if offer["id"].(float64) != float64(runID) || offer["type"] != "ip" {
		t.Fatalf("unexpected offer: %s", body)
	}
	params, ok := offer["params"].(map[string]any)
	if !ok || params["source"] != "ip-api.com" {
		t.Fatalf("params must carry the stored source, got %s", body)
	}

	resp, body = e.doAgent(t, "GET", "/api/agent/detections/pending", nil, tokenB)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending for server B: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["epoch"].(float64) != 0 || len(m["runs"].([]any)) != 0 {
		t.Fatalf("agent B must not see server A runs, got %s", body)
	}

	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", map[string]any{
		"run_id": runID, "type": "ip", "ok": true,
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
	}, tokenB)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("cross-server run_id must be 404, got %d %s", resp.StatusCode, body)
	}

	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("rejected report must not move the run, got %+v %v", run, err)
	}
}

func TestAgentDetectionResultsLifecycle(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	createRun := func(t *testing.T, params any) int64 {
		t.Helper()
		payload := map[string]any{}
		if params != nil {
			payload["params"] = params
		}
		resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), payload, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create run: %d %s", resp.StatusCode, body)
		}
		return int64(jsonMap(t, body)["id"].(float64))
	}

	finished := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	runID := createRun(t, map[string]any{"source": "ip-api.com"})
	payload := detectionResultsPayload(runID, true, finished, []map[string]any{ipResultItem("ip-api.com")})
	resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("results upload: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "completed" {
		t.Fatalf("unexpected ack: %s", body)
	}

	results, err := e.repo.ListIPDetectionResults(ctx, serverID)
	if err != nil || len(results) != 1 {
		t.Fatalf("expected 1 snapshot, got %d %v", len(results), err)
	}
	snap := results[0]
	if snap.ServerID != serverID || snap.Source != "ip-api.com" || snap.IP != "203.0.113.7" ||
		snap.ASN != "AS4837" || snap.ASOrg != "CHINA UNICOM Backbone" || snap.Country != "CN" ||
		snap.City != "Shanghai" || snap.IPType != "isp" || snap.Native != "native" ||
		snap.Latitude != 31.22 || snap.Longitude != 121.45 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if !snap.DetectedAt.Equal(finished) {
		t.Fatalf("detected_at must equal finished_at, got %v want %v", snap.DetectedAt, finished)
	}
	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStateCompleted || run.Error != "" {
		t.Fatalf("run must be completed: %+v %v", run, err)
	}
	if run.StartedAt.IsZero() || run.StartedAt.Unix() == 0 || !run.FinishedAt.Equal(finished) {
		t.Fatalf("run timestamps not stored: %+v", run)
	}

	stalePayload := detectionResultsPayload(runID, true, time.Now().UTC(), []map[string]any{ipResultItem("ip-api.com")})
	stalePayload["results"].([]map[string]any)[0]["ip"] = "198.51.100.9"
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", stalePayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate upload: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != false || m["run_state"] != "completed" {
		t.Fatalf("duplicate upload must be accepted:false no-op, got %s", body)
	}
	results, _ = e.repo.ListIPDetectionResults(ctx, serverID)
	if len(results) != 1 || results[0].IP != "203.0.113.7" || !results[0].DetectedAt.Equal(finished) {
		t.Fatalf("duplicate upload must not rewrite the snapshot: %+v", results)
	}

	failRun := createRun(t, nil)
	failPayload := detectionResultsPayload(failRun, false, time.Now().UTC(), nil)
	failPayload["error"] = "source timeout"
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", failPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("failed report: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "failed" {
		t.Fatalf("unexpected failed ack: %s", body)
	}
	failed, err := e.repo.GetDetectionRun(ctx, failRun)
	if err != nil || failed.State != repo.DetectionStateFailed || failed.Error != "source timeout" {
		t.Fatalf("run must be failed with error stored: %+v %v", failed, err)
	}
	if results, _ := e.repo.ListIPDetectionResults(ctx, serverID); len(results) != 1 {
		t.Fatalf("failed report must not store snapshots, got %d", len(results))
	}

	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", failPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate failed upload: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != false || m["run_state"] != "failed" {
		t.Fatalf("duplicate failed upload must be a no-op, got %s", body)
	}

	reject := func(name string, payload map[string]any, wantCode int, wantErr string) {
		t.Helper()
		resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
		if resp.StatusCode != wantCode || (wantErr != "" && errorCode(t, body) != wantErr) {
			t.Fatalf("%s: expected %d %s, got %d %s", name, wantCode, wantErr, resp.StatusCode, body)
		}
	}
	unknownRun := createRun(t, nil)
	reject("unknown type", map[string]any{
		"run_id": unknownRun, "type": "bogus", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusUnprocessableEntity, "validation")
	reject("missing run_id", map[string]any{
		"type": "ip", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusUnprocessableEntity, "validation")
	reject("bad timestamp", map[string]any{
		"run_id": unknownRun, "type": "ip", "ok": true,
		"started_at": "not-a-time", "finished_at": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusUnprocessableEntity, "validation")
	reject("stale timestamp", map[string]any{
		"run_id": unknownRun, "type": "ip", "ok": true,
		"started_at":  time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusUnprocessableEntity, "validation")
	reject("missing finished_at", map[string]any{
		"run_id": unknownRun, "type": "ip", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusUnprocessableEntity, "validation")

	oversizedResults := make([]map[string]any, 65)
	for i := range oversizedResults {
		oversizedResults[i] = ipResultItem("ip-api.com")
	}
	reject("results over cap", map[string]any{
		"run_id": unknownRun, "type": "ip", "ok": true,
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
		"results":     oversizedResults,
	}, http.StatusRequestEntityTooLarge, "payload_too_large")

	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", map[string]string{"run_id": "not-a-number"}, token)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed body must be 400, got %d %s", resp.StatusCode, body)
	}

	run, err = e.repo.GetDetectionRun(ctx, unknownRun)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("rejected uploads must leave the run pending, got %+v %v", run, err)
	}
}

func TestAgentUnlockDetectionResultsLifecycle(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)
	before, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	revBefore := e.revision(t, serverID)

	createUnlockRun := func(t *testing.T) int64 {
		t.Helper()
		resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/unlock/run", serverID), map[string]any{}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create unlock run: %d %s", resp.StatusCode, body)
		}
		return int64(jsonMap(t, body)["id"].(float64))
	}

	finished := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	runID := createUnlockRun(t)
	payload := map[string]any{
		"run_id": runID, "type": "unlock", "ok": true,
		"started_at":  finished.Add(-5 * time.Second).UTC().Format(time.RFC3339),
		"finished_at": finished.UTC().Format(time.RFC3339),
		"results": []map[string]any{
			{"platform": "netflix", "status": "true", "region": "US"},
			{"platform": "chatgpt", "status": "reject", "region": ""},
			{"platform": "gemini", "status": "unknown", "region": ""},
		},
	}
	resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unlock results upload: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "completed" {
		t.Fatalf("unexpected ack: %s", body)
	}

	results, err := e.repo.ListUnlockDetectionResults(ctx, serverID)
	if err != nil || len(results) != 3 {
		t.Fatalf("expected 3 unlock snapshots, got %d %v", len(results), err)
	}
	if results[0].Platform != "chatgpt" || results[0].Status != "reject" || results[0].Region != "" {
		t.Fatalf("unexpected chatgpt snapshot: %+v", results[0])
	}
	if results[1].Platform != "gemini" || results[1].Status != "unknown" {
		t.Fatalf("unexpected gemini snapshot: %+v", results[1])
	}
	if results[2].Platform != "netflix" || results[2].Status != "true" || results[2].Region != "US" {
		t.Fatalf("unexpected netflix snapshot: %+v", results[2])
	}
	if !results[2].DetectedAt.Equal(finished) {
		t.Fatalf("detected_at must equal finished_at, got %v want %v", results[2].DetectedAt, finished)
	}
	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStateCompleted || run.Error != "" {
		t.Fatalf("run must be completed: %+v %v", run, err)
	}

	dupPayload := map[string]any{
		"run_id": runID, "type": "unlock", "ok": true,
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{
			{"platform": "netflix", "status": "false", "region": "CN"},
		},
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", dupPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate unlock upload: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != false || m["run_state"] != "completed" {
		t.Fatalf("duplicate unlock upload must be accepted:false no-op, got %s", body)
	}
	results, _ = e.repo.ListUnlockDetectionResults(ctx, serverID)
	if len(results) != 3 || results[2].Status != "true" || results[2].Region != "US" || !results[2].DetectedAt.Equal(finished) {
		t.Fatalf("duplicate upload must not rewrite unlock snapshots: %+v", results)
	}

	reject := func(name string, payload map[string]any, wantErr string) {
		t.Helper()
		resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != wantErr {
			t.Fatalf("%s: expected 422 %s, got %d %s", name, wantErr, resp.StatusCode, body)
		}
	}
	badStatusRun := createUnlockRun(t)
	reject("invalid status", map[string]any{
		"run_id": badStatusRun, "type": "unlock", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{{"platform": "disney", "status": "maybe", "region": ""}},
	}, "validation")
	reject("empty platform", map[string]any{
		"run_id": badStatusRun, "type": "unlock", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{{"platform": "", "status": "true", "region": ""}},
	}, "validation")
	reject("oversized platform", map[string]any{
		"run_id": badStatusRun, "type": "unlock", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{{"platform": strings.Repeat("x", 65), "status": "true", "region": ""}},
	}, "validation")
	reject("oversized region", map[string]any{
		"run_id": badStatusRun, "type": "unlock", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{{"platform": "claude", "status": "true", "region": strings.Repeat("x", 33)}},
	}, "validation")
	reject("malformed item", map[string]any{
		"run_id": badStatusRun, "type": "unlock", "ok": true,
		"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{{"platform": 123, "status": "true", "region": ""}},
	}, "validation")

	run, err = e.repo.GetDetectionRun(ctx, badStatusRun)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("rejected unlock uploads must leave the run pending, got %+v %v", run, err)
	}
	if err := e.repo.CompleteDetectionRun(ctx, badStatusRun, "cleanup", time.Now().UTC()); err != nil {
		t.Fatalf("cleanup badStatusRun: %v", err)
	}

	failRun := createUnlockRun(t)
	failPayload := map[string]any{
		"run_id": failRun, "type": "unlock", "ok": false, "error": "probe timeout",
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", failPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("failed unlock report: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "failed" {
		t.Fatalf("unexpected failed unlock ack: %s", body)
	}
	failed, err := e.repo.GetDetectionRun(ctx, failRun)
	if err != nil || failed.State != repo.DetectionStateFailed || failed.Error != "probe timeout" {
		t.Fatalf("unlock run must be failed with error stored: %+v %v", failed, err)
	}
	if results, _ := e.repo.ListUnlockDetectionResults(ctx, serverID); len(results) != 3 {
		t.Fatalf("failed unlock report must not store snapshots, got %d", len(results))
	}

	after, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server after unlock flow: %v", err)
	}
	if (before.LastSeenAt == nil) != (after.LastSeenAt == nil) ||
		(before.LastSeenAt != nil && after.LastSeenAt.Unix() != before.LastSeenAt.Unix()) {
		t.Fatalf("unlock detection flow must not touch last_seen_at: %v -> %v", before.LastSeenAt, after.LastSeenAt)
	}
	if after.Status != before.Status {
		t.Fatalf("unlock detection flow must not change server status: %s -> %s", before.Status, after.Status)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("unlock detection flow must not bump server_revision: %d -> %d", revBefore, rev)
	}
}

func TestAgentBackRouteDetectionResultsLifecycle(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)
	before, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	revBefore := e.revision(t, serverID)

	createBackRouteRun := func(t *testing.T) int64 {
		t.Helper()
		resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/back_route/run", serverID), map[string]any{}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create back_route run: %d %s", resp.StatusCode, body)
		}
		return int64(jsonMap(t, body)["id"].(float64))
	}

	finished := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	runID := createBackRouteRun(t)
	payload := map[string]any{
		"run_id": runID, "type": "back_route", "ok": true,
		"started_at":  finished.Add(-10 * time.Second).UTC().Format(time.RFC3339),
		"finished_at": finished.UTC().Format(time.RFC3339),
		"results": []map[string]any{
			{"city": "guangzhou", "telecom": "163", "unicom": "169", "mobile": "CMI"},
			{"city": "shanghai", "telecom": "CN2 GIA", "unicom": "9929", "mobile": "CMIN2"},
			{"city": "beijing", "telecom": "CN2 GT", "unicom": "4837", "mobile": "CMI Basic"},
		},
	}
	resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("back_route results upload: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "completed" {
		t.Fatalf("unexpected ack: %s", body)
	}

	results, err := e.repo.ListBackRouteDetectionResults(ctx, serverID)
	if err != nil || len(results) != 3 {
		t.Fatalf("expected 3 back_route snapshots, got %d %v", len(results), err)
	}
	for i, want := range []string{"shanghai", "beijing", "guangzhou"} {
		if results[i].City != want {
			t.Fatalf("snapshots must follow the fixed city order, index %d = %s, want %s", i, results[i].City, want)
		}
	}
	if results[0].Telecom != "CN2 GIA" || results[0].Unicom != "9929" || results[0].Mobile != "CMIN2" {
		t.Fatalf("unexpected shanghai snapshot: %+v", results[0])
	}
	if results[1].Mobile != "CMI Basic" || results[2].Unicom != "169" {
		t.Fatalf("unexpected snapshots: %+v", results)
	}
	if !results[0].DetectedAt.Equal(finished) {
		t.Fatalf("detected_at must equal finished_at, got %v want %v", results[0].DetectedAt, finished)
	}
	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStateCompleted || run.Error != "" {
		t.Fatalf("run must be completed: %+v %v", run, err)
	}

	dupPayload := map[string]any{
		"run_id": runID, "type": "back_route", "ok": true,
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
		"results": []map[string]any{
			{"city": "shanghai", "telecom": "163", "unicom": "169", "mobile": "CMI"},
		},
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", dupPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate back_route upload: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != false || m["run_state"] != "completed" {
		t.Fatalf("duplicate back_route upload must be accepted:false no-op, got %s", body)
	}
	results, _ = e.repo.ListBackRouteDetectionResults(ctx, serverID)
	if len(results) != 3 || results[0].Telecom != "CN2 GIA" || !results[0].DetectedAt.Equal(finished) {
		t.Fatalf("duplicate upload must not rewrite back_route snapshots: %+v", results)
	}

	reject := func(name string, payload map[string]any) {
		t.Helper()
		resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: expected 422 validation, got %d %s", name, resp.StatusCode, body)
		}
	}
	badItemRun := createBackRouteRun(t)
	base := func(results []map[string]any) map[string]any {
		return map[string]any{
			"run_id": badItemRun, "type": "back_route", "ok": true,
			"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
			"results": results,
		}
	}
	reject("unknown city", base([]map[string]any{{"city": "tokyo", "telecom": "163", "unicom": "169", "mobile": "CMI"}}))
	reject("empty city", base([]map[string]any{{"city": "", "telecom": "163", "unicom": "169", "mobile": "CMI"}}))
	reject("oversized telecom", base([]map[string]any{{"city": "shanghai", "telecom": strings.Repeat("x", 33), "unicom": "169", "mobile": "CMI"}}))
	reject("oversized mobile", base([]map[string]any{{"city": "shanghai", "telecom": "163", "unicom": "169", "mobile": strings.Repeat("x", 33)}}))
	reject("malformed item", base([]map[string]any{{"city": 123, "telecom": "163", "unicom": "169", "mobile": "CMI"}}))

	run, err = e.repo.GetDetectionRun(ctx, badItemRun)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("rejected back_route uploads must leave the run pending, got %+v %v", run, err)
	}
	if err := e.repo.CompleteDetectionRun(ctx, badItemRun, "cleanup", time.Now().UTC()); err != nil {
		t.Fatalf("cleanup badItemRun: %v", err)
	}

	failRun := createBackRouteRun(t)
	failPayload := map[string]any{
		"run_id": failRun, "type": "back_route", "ok": false, "error": "mtr not found: mtr",
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", failPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("failed back_route report: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "failed" {
		t.Fatalf("unexpected failed back_route ack: %s", body)
	}
	failed, err := e.repo.GetDetectionRun(ctx, failRun)
	if err != nil || failed.State != repo.DetectionStateFailed || failed.Error != "mtr not found: mtr" {
		t.Fatalf("back_route run must be failed with error stored: %+v %v", failed, err)
	}
	if results, _ := e.repo.ListBackRouteDetectionResults(ctx, serverID); len(results) != 3 {
		t.Fatalf("failed back_route report must not store snapshots, got %d", len(results))
	}

	after, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server after back_route flow: %v", err)
	}
	if (before.LastSeenAt == nil) != (after.LastSeenAt == nil) ||
		(before.LastSeenAt != nil && after.LastSeenAt.Unix() != before.LastSeenAt.Unix()) {
		t.Fatalf("back_route detection flow must not touch last_seen_at: %v -> %v", before.LastSeenAt, after.LastSeenAt)
	}
	if after.Status != before.Status {
		t.Fatalf("back_route detection flow must not change server status: %s -> %s", before.Status, after.Status)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("back_route detection flow must not bump server_revision: %d -> %d", revBefore, rev)
	}
}

func TestAgentDetectionResultsLivenessRedLines(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.doAgent(t, "POST", "/api/agent/heartbeat", validHB(), token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", resp.StatusCode, body)
	}
	before, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	revBefore := e.revision(t, serverID)

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.doAgent(t, "GET", "/api/agent/detections/pending", nil, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending: %d %s", resp.StatusCode, body)
	}
	epoch := jsonMap(t, body)["epoch"].(float64)
	if epoch != 1 {
		t.Fatalf("pending epoch must be 1, got %s", body)
	}

	payload := detectionResultsPayload(runID, true, time.Now().UTC(), []map[string]any{ipResultItem("ip.net.coffee")})
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["accepted"] != true {
		t.Fatalf("results upload: %d %s", resp.StatusCode, body)
	}

	after, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatalf("get server after: %v", err)
	}
	if before.LastSeenAt == nil || after.LastSeenAt == nil || after.LastSeenAt.Unix() != before.LastSeenAt.Unix() {
		t.Fatalf("detection flow must not touch last_seen_at: %v -> %v", before.LastSeenAt, after.LastSeenAt)
	}
	if after.Status != before.Status {
		t.Fatalf("detection flow must not change server status: %s -> %s", before.Status, after.Status)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("detection flow must not bump server_revision: %d -> %d", revBefore, rev)
	}

	resp, body = e.doAgent(t, "POST", "/api/agent/heartbeat", validHB(), token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat after detection: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["detection_epoch"].(float64); got != 1 {
		t.Fatalf("heartbeat must carry detection_epoch 1, got %s", body)
	}
}

func TestAgentPendingIgnoresCompletedRuns(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))

	payload := detectionResultsPayload(runID, true, time.Now().UTC(), []map[string]any{ipResultItem("ippure.com")})
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("results upload: %d %s", resp.StatusCode, body)
	}

	resp, body = e.doAgent(t, "GET", "/api/agent/detections/pending", nil, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if runs := m["runs"].([]any); len(runs) != 0 {
		t.Fatalf("completed run must leave the pending set, got %s", body)
	}
	if epoch := m["epoch"].(float64); epoch != 1 {
		t.Fatalf("epoch must stay 1, got %s", body)
	}

	var rawParams string
	if err := e.db.QueryRow(`SELECT params_json FROM detection_runs WHERE id = ?`, runID).Scan(&rawParams); err != nil {
		t.Fatalf("read params: %v", err)
	}
	if rawParams != "" {
		t.Fatalf("run created without params must store empty params_json, got %q", rawParams)
	}
}

func TestAgentDetectionResultsTypeMismatch(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))

	now := time.Now().UTC()
	payload := detectionResultsPayload(runID, true, now, []map[string]any{
		{"platform": "netflix", "status": "true", "region": "US"},
	})
	payload["type"] = "unlock"
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("type mismatch must be 422 validation, got %d %s", resp.StatusCode, body)
	}
	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("mismatched report must leave the run pending, got %+v %v", run, err)
	}
	if results, _ := e.repo.ListUnlockDetectionResults(ctx, serverID); len(results) != 0 {
		t.Fatalf("mismatched report must not write unlock snapshots, got %+v", results)
	}
	if results, _ := e.repo.ListIPDetectionResults(ctx, serverID); len(results) != 0 {
		t.Fatalf("mismatched report must not write ip snapshots, got %+v", results)
	}
}

func TestAgentIPResultItemValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))
	now := time.Now().UTC()

	reject := func(name string, mutate func(map[string]any)) {
		t.Helper()
		item := ipResultItem("ip-api.com")
		mutate(item)
		payload := detectionResultsPayload(runID, true, now, []map[string]any{item})
		resp, body := e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s must be 422 validation, got %d %s", name, resp.StatusCode, body)
		}
	}

	reject("unknown source", func(item map[string]any) { item["source"] = "source-0" })
	reject("empty source", func(item map[string]any) { item["source"] = "" })
	reject("bad ip_version", func(item map[string]any) { item["ip_version"] = "v5" })
	reject("overlong ip", func(item map[string]any) { item["ip"] = strings.Repeat("x", 65) })
	reject("overlong asn", func(item map[string]any) { item["asn"] = strings.Repeat("A", 65) })
	reject("overlong as_org", func(item map[string]any) { item["as_org"] = strings.Repeat("O", 65) })
	reject("overlong city", func(item map[string]any) { item["city"] = strings.Repeat("C", 33) })
	reject("overlong country", func(item map[string]any) { item["country"] = strings.Repeat("N", 33) })
	reject("overlong ip_type", func(item map[string]any) { item["ip_type"] = strings.Repeat("T", 33) })
	reject("overlong native", func(item map[string]any) { item["native"] = strings.Repeat("V", 33) })

	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStatePending {
		t.Fatalf("rejected items must leave the run pending, got %+v %v", run, err)
	}

	// One report carries all three valid items; the run completes once.
	items := []map[string]any{ipResultItem("ip2location.io")}
	v6 := ipResultItem("ip.net.coffee")
	v6["ip_version"] = "v6"
	items = append(items, v6)
	noVersion := ipResultItem("ippure.com")
	noVersion["ip_version"] = ""
	items = append(items, noVersion)
	payload := detectionResultsPayload(runID, true, now, items)
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid items must be accepted, got %d %s", resp.StatusCode, body)
	}
	results, err := e.repo.ListIPDetectionResults(ctx, serverID)
	if err != nil || len(results) != 3 {
		t.Fatalf("expected 3 snapshots, got %d %v", len(results), err)
	}
	for _, res := range results {
		if res.Source == "ippure.com" && res.IPVersion != "v4" {
			t.Fatalf("empty ip_version must be accepted and default to v4 on upsert, got %q", res.IPVersion)
		}
		if res.Source == "ip.net.coffee" && res.IPVersion != "v6" {
			t.Fatalf("explicit v6 must be preserved, got %q", res.IPVersion)
		}
	}
}
