package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestServerDetectionRunAdminMatrix(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")

	runURL := func(id int64, typ string) string {
		return fmt.Sprintf("/api/servers/%d/detections/%s/run", id, typ)
	}

	resp, body := e.do(t, "POST", runURL(serverID, "ip"), map[string]any{}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("run without session must be 401, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", runURL(99999, "ip"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("run on unknown server must be 404, got %d %s", resp.StatusCode, body)
	}

	revBefore := e.revision(t, serverID)
	resp, body = e.do(t, "POST", runURL(serverID, "ip"),
		map[string]any{"params": map[string]any{"source": "ip.net.coffee", "junk": 1}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ip run: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	runID := int64(m["id"].(float64))
	if m["type"] != "ip" || m["state"] != "pending" || m["error"] != "" {
		t.Fatalf("unexpected run DTO: %s", body)
	}
	params := m["params"].(map[string]any)
	if params["source"] != "ip.net.coffee" {
		t.Fatalf("params must carry source, got %s", body)
	}
	if _, has := m["started_at"]; !has {
		t.Fatalf("run DTO must carry started_at key: %s", body)
	}
	if m["started_at"] != nil || m["finished_at"] != nil {
		t.Fatalf("fresh run must have null timestamps, got %s", body)
	}
	if _, has := m["requested_at"]; !has {
		t.Fatalf("run DTO must carry requested_at: %s", body)
	}
	if epoch, err := e.repo.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 1 {
		t.Fatalf("epoch must be 1 after create, got %d %v", epoch, err)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("run creation must not bump server_revision: %d -> %d", revBefore, rev)
	}

	stored, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || stored.ParamsJSON != `{"source":"ip.net.coffee"}` {
		t.Fatalf("stored params must be canonical json, got %+v %v", stored, err)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "ip"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("duplicate active run must be 409, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "ip"),
		map[string]any{"params": map[string]any{"source": "evil.example"}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unknown source must be 422, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "unlock"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unlock run must be 422 reserved, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", runURL(serverID, "back_route"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("back_route run must be 422 reserved, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", runURL(serverID, "mystery"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("unknown type must be 422, got %d %s", resp.StatusCode, body)
	}

	if err := e.repo.CompleteDetectionRun(ctx, runID, "", time.Now().UTC()); err != nil {
		t.Fatalf("complete run: %v", err)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "ip"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create after terminal must be 201: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if _, has := m["params"]; has {
		t.Fatalf("run without params must omit params, got %s", body)
	}
	if epoch, err := e.repo.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 2 {
		t.Fatalf("epoch must be 2 after second create, got %d %v", epoch, err)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("run creation must never bump server_revision, got %d", rev)
	}
}

func TestServerDetectionsOverview(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverA := e.seedServer(t, "a")
	serverB := e.seedServer(t, "b")

	resp, body := e.do(t, "GET", "/api/servers/99999/detections", nil, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("overview of unknown server must be 404, got %d %s", resp.StatusCode, body)
	}

	now := time.Now().UTC().Truncate(time.Second)
	first, err := e.repo.CreateDetectionRun(ctx, serverA, repo.DetectionTypeIP, "", now.Add(-2*time.Minute))
	if err != nil {
		t.Fatalf("seed run 1: %v", err)
	}
	if applied, err := e.repo.CompleteIPDetectionRun(ctx, first, []repo.IPDetectionResult{
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "203.0.113.7", ASN: "AS4837", ASOrg: "CHINA UNICOM Backbone",
			Country: "CN", City: "Shanghai", IPType: "isp", Native: "native", Latitude: 31.22, Longitude: 121.45},
	}, now.Add(-time.Minute), "", now.Add(-time.Minute)); err != nil || !applied {
		t.Fatalf("complete run 1: applied=%v err=%v", applied, err)
	}
	second, err := e.repo.CreateDetectionRun(ctx, serverA, repo.DetectionTypeIP, `{"source":"ip-api.com"}`, now)
	if err != nil {
		t.Fatalf("seed run 2: %v", err)
	}
	if applied, err := e.repo.CompleteIPDetectionRun(ctx, second, []repo.IPDetectionResult{
		{Source: "ip-api.com", IPVersion: "v4", IP: "198.51.100.9", Country: "US", IPType: "hosting"},
	}, now, "source timeout", now); err != nil || !applied {
		t.Fatalf("complete run 2 as failed: applied=%v err=%v", applied, err)
	}
	failed, err := e.repo.GetDetectionRun(ctx, second.ID)
	if err != nil || failed.State != repo.DetectionStateFailed {
		t.Fatalf("run must be failed: %+v %v", failed, err)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverA), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["epoch"].(float64) != 2 {
		t.Fatalf("epoch must be 2, got %s", body)
	}
	runs := m["runs"].([]any)
	if len(runs) != 2 || runs[0].(map[string]any)["id"].(float64) != float64(second.ID) {
		t.Fatalf("runs must be newest first, got %s", body)
	}
	if runs[1].(map[string]any)["state"] != "completed" || runs[0].(map[string]any)["state"] != "failed" {
		t.Fatalf("run states mismatch: %s", body)
	}
	if params, has := runs[1].(map[string]any)["params"]; has && params != nil {
		t.Fatalf("run without params must omit params, got %s", body)
	}
	if params := runs[0].(map[string]any)["params"]; params == nil || params.(map[string]any)["source"] != "ip-api.com" {
		t.Fatalf("params must round-trip, got %s", body)
	}
	if errText := runs[0].(map[string]any)["error"]; errText != "source timeout" {
		t.Fatalf("failed run must expose error, got %s", body)
	}
	if startedAt := runs[1].(map[string]any)["started_at"]; startedAt == nil {
		t.Fatalf("completed run must expose started_at, got %s", body)
	}

	ipSnapshots := m["ip"].([]any)
	if len(ipSnapshots) != 1 {
		t.Fatalf("failed run must not store its snapshot, got %d: %s", len(ipSnapshots), body)
	}
	if ipSnapshots[0].(map[string]any)["source"] != "ip.net.coffee" {
		t.Fatalf("snapshots must be ordered by source, got %s", body)
	}
	coffee := ipSnapshots[0].(map[string]any)
	if coffee["ip"] != "203.0.113.7" || coffee["asn"] != "AS4837" || coffee["as_org"] != "CHINA UNICOM Backbone" ||
		coffee["country"] != "CN" || coffee["city"] != "Shanghai" || coffee["ip_type"] != "isp" ||
		coffee["native"] != "native" || coffee["latitude"] != 31.22 || coffee["longitude"] != 121.45 {
		t.Fatalf("unexpected snapshot: %s", body)
	}
	if _, has := coffee["detected_at"]; !has {
		t.Fatalf("snapshot must carry detected_at: %s", body)
	}
	if _, has := coffee["ip_version"]; has {
		t.Fatalf("snapshot must not carry ip_version, got %s", body)
	}
	if unlock, ok := m["unlock"].([]any); !ok || len(unlock) != 0 {
		t.Fatalf("unlock must be an empty array, got %s", body)
	}
	if backRoute, ok := m["back_route"].([]any); !ok || len(backRoute) != 0 {
		t.Fatalf("back_route must be an empty array, got %s", body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverB), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview server B: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["epoch"].(float64) != 0 || len(m["runs"].([]any)) != 0 || len(m["ip"].([]any)) != 0 {
		t.Fatalf("overview must be scoped per server, got %s", body)
	}
}

func TestServerDetectionsOverviewCapsRuns(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	now := time.Now().UTC().Truncate(time.Second)

	for i := 0; i < 12; i++ {
		run, err := e.repo.CreateDetectionRun(ctx, serverID, repo.DetectionTypeIP, "", now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("seed run %d: %v", i, err)
		}
		if err := e.repo.ClaimDetectionRun(ctx, run.ID, run.RequestedAt); err != nil {
			t.Fatalf("claim run %d: %v", i, err)
		}
		errMsg := ""
		if i == 3 {
			errMsg = "boom"
		}
		if err := e.repo.CompleteDetectionRun(ctx, run.ID, errMsg, run.RequestedAt); err != nil {
			t.Fatalf("complete run %d: %v", i, err)
		}
	}

	resp, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	runs := m["runs"].([]any)
	if len(runs) != 10 {
		t.Fatalf("overview must cap runs at 10, got %d: %s", len(runs), body)
	}
	for i := 1; i < len(runs); i++ {
		prev, _ := time.Parse(time.RFC3339, runs[i-1].(map[string]any)["requested_at"].(string))
		cur, _ := time.Parse(time.RFC3339, runs[i].(map[string]any)["requested_at"].(string))
		if prev.Before(cur) {
			t.Fatalf("runs must be newest first: %s", body)
		}
	}
	if epoch := m["epoch"].(float64); epoch != 12 {
		t.Fatalf("epoch must count all runs, got %s", body)
	}
	var rawRuns []map[string]any
	raw, _ := json.Marshal(runs)
	if err := json.Unmarshal(raw, &rawRuns); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	failedSeen := false
	for _, r := range rawRuns {
		if r["state"] == "failed" {
			failedSeen = true
			if r["error"] != "boom" {
				t.Fatalf("failed run must expose error, got %s", body)
			}
		}
	}
	if !failedSeen {
		t.Fatalf("failed run must surface its state, got %s", body)
	}
}
