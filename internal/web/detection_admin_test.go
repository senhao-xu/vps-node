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

	// Unlock runs are available: no parameters, empty body tolerated.
	resp, body = e.do(t, "POST", runURL(serverID, "unlock"), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create unlock run with empty body: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	unlockRunID := int64(m["id"].(float64))
	if m["type"] != "unlock" || m["state"] != "pending" || m["error"] != "" {
		t.Fatalf("unexpected unlock run DTO: %s", body)
	}
	if _, has := m["params"]; has {
		t.Fatalf("unlock run must not carry params, got %s", body)
	}
	storedUnlock, err := e.repo.GetDetectionRun(ctx, unlockRunID)
	if err != nil || storedUnlock.ParamsJSON != "" {
		t.Fatalf("unlock run must store empty params_json, got %+v %v", storedUnlock, err)
	}
	if epoch, err := e.repo.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 2 {
		t.Fatalf("epoch must be 2 after unlock create, got %d %v", epoch, err)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "unlock"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("duplicate active unlock run must be 409, got %d %s", resp.StatusCode, body)
	}

	if err := e.repo.CompleteDetectionRun(ctx, unlockRunID, "", time.Now().UTC()); err != nil {
		t.Fatalf("complete unlock run: %v", err)
	}
	resp, body = e.do(t, "POST", runURL(serverID, "unlock"),
		map[string]any{"params": map[string]any{"junk": "x", "nested": map[string]any{"deep": 1}}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("unlock run with junk params must be 201, got %d %s", resp.StatusCode, body)
	}
	storedUnlock, err = e.repo.GetDetectionRun(ctx, int64(jsonMap(t, body)["id"].(float64)))
	if err != nil || storedUnlock.ParamsJSON != "" {
		t.Fatalf("unlock run must ignore params entirely, got %+v %v", storedUnlock, err)
	}

	// Back-route runs are available: same no-parameter semantics as unlock.
	resp, body = e.do(t, "POST", runURL(serverID, "back_route"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create back_route run with empty body: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	backRouteRunID := int64(m["id"].(float64))
	if m["type"] != "back_route" || m["state"] != "pending" || m["error"] != "" {
		t.Fatalf("unexpected back_route run DTO: %s", body)
	}
	if _, has := m["params"]; has {
		t.Fatalf("back_route run must not carry params, got %s", body)
	}
	storedBackRoute, err := e.repo.GetDetectionRun(ctx, backRouteRunID)
	if err != nil || storedBackRoute.ParamsJSON != "" {
		t.Fatalf("back_route run must store empty params_json, got %+v %v", storedBackRoute, err)
	}
	if epoch, err := e.repo.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 4 {
		t.Fatalf("epoch must be 4 after back_route create, got %d %v", epoch, err)
	}

	resp, body = e.do(t, "POST", runURL(serverID, "back_route"), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("duplicate active back_route run must be 409, got %d %s", resp.StatusCode, body)
	}

	if err := e.repo.CompleteDetectionRun(ctx, backRouteRunID, "", time.Now().UTC()); err != nil {
		t.Fatalf("complete back_route run: %v", err)
	}
	resp, body = e.do(t, "POST", runURL(serverID, "back_route"),
		map[string]any{"params": map[string]any{"junk": "x", "nested": map[string]any{"deep": 1}}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("back_route run with junk params must be 201, got %d %s", resp.StatusCode, body)
	}
	storedBackRoute, err = e.repo.GetDetectionRun(ctx, int64(jsonMap(t, body)["id"].(float64)))
	if err != nil || storedBackRoute.ParamsJSON != "" {
		t.Fatalf("back_route run must ignore params entirely, got %+v %v", storedBackRoute, err)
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
	if epoch, err := e.repo.GetDetectionEpoch(ctx, serverID); err != nil || epoch != 6 {
		t.Fatalf("epoch must be 6 after all creates, got %d %v", epoch, err)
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
	backRouteRun, err := e.repo.CreateDetectionRun(ctx, serverA, repo.DetectionTypeBackRoute, "", now.Add(-30*time.Second))
	if err != nil {
		t.Fatalf("seed back_route run: %v", err)
	}
	if applied, err := e.repo.CompleteBackRouteDetectionRun(ctx, backRouteRun, []repo.BackRouteResult{
		{City: "guangzhou", Telecom: "163", Unicom: "169", Mobile: "CMI"},
		{City: "shanghai", Telecom: "CN2 GIA", Unicom: "9929", Mobile: "CMIN2"},
		{City: "beijing", Telecom: "CN2 GT", Unicom: "4837", Mobile: "CMI Basic"},
	}, now.Add(-30*time.Second), "", now.Add(-30*time.Second)); err != nil || !applied {
		t.Fatalf("complete back_route run: applied=%v err=%v", applied, err)
	}
	unlockRun, err := e.repo.CreateDetectionRun(ctx, serverA, repo.DetectionTypeUnlock, "", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("seed unlock run: %v", err)
	}
	if applied, err := e.repo.CompleteUnlockDetectionRun(ctx, unlockRun, []repo.UnlockResult{
		{Platform: "netflix", Status: "true", Region: "US"},
		{Platform: "chatgpt", Status: "reject", Region: ""},
	}, now.Add(time.Minute), "", now.Add(time.Minute)); err != nil || !applied {
		t.Fatalf("complete unlock run: applied=%v err=%v", applied, err)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverA), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["epoch"].(float64) != 4 {
		t.Fatalf("epoch must be 4, got %s", body)
	}
	runs := m["runs"].([]any)
	if len(runs) != 4 || runs[0].(map[string]any)["id"].(float64) != float64(unlockRun.ID) {
		t.Fatalf("runs must be newest first, got %s", body)
	}
	if runs[3].(map[string]any)["state"] != "completed" || runs[2].(map[string]any)["state"] != "completed" || runs[1].(map[string]any)["state"] != "failed" ||
		runs[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("run states mismatch: %s", body)
	}
	if params, has := runs[2].(map[string]any)["params"]; has && params != nil {
		t.Fatalf("run without params must omit params, got %s", body)
	}
	if params := runs[1].(map[string]any)["params"]; params == nil || params.(map[string]any)["source"] != "ip-api.com" {
		t.Fatalf("params must round-trip, got %s", body)
	}
	if errText := runs[1].(map[string]any)["error"]; errText != "source timeout" {
		t.Fatalf("failed run must expose error, got %s", body)
	}
	if startedAt := runs[2].(map[string]any)["started_at"]; startedAt == nil {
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
	unlockSnapshots := m["unlock"].([]any)
	if len(unlockSnapshots) != 2 {
		t.Fatalf("expected 2 unlock snapshots ordered by platform, got %d: %s", len(unlockSnapshots), body)
	}
	chatgptSnap := unlockSnapshots[0].(map[string]any)
	if chatgptSnap["platform"] != "chatgpt" || chatgptSnap["status"] != "reject" || chatgptSnap["region"] != "" {
		t.Fatalf("unexpected chatgpt snapshot: %s", body)
	}
	netflixSnap := unlockSnapshots[1].(map[string]any)
	if netflixSnap["platform"] != "netflix" || netflixSnap["status"] != "true" || netflixSnap["region"] != "US" {
		t.Fatalf("unexpected netflix snapshot: %s", body)
	}
	if _, has := netflixSnap["detected_at"]; !has || netflixSnap["detected_at"] == nil {
		t.Fatalf("unlock snapshot must carry detected_at: %s", body)
	}
	backRouteSnapshots := m["back_route"].([]any)
	if len(backRouteSnapshots) != 3 {
		t.Fatalf("expected 3 back_route snapshots in fixed city order, got %d: %s", len(backRouteSnapshots), body)
	}
	shanghai := backRouteSnapshots[0].(map[string]any)
	if shanghai["city"] != "shanghai" || shanghai["telecom"] != "CN2 GIA" || shanghai["unicom"] != "9929" || shanghai["mobile"] != "CMIN2" {
		t.Fatalf("unexpected shanghai snapshot: %s", body)
	}
	beijingSnap := backRouteSnapshots[1].(map[string]any)
	if beijingSnap["city"] != "beijing" || beijingSnap["telecom"] != "CN2 GT" || beijingSnap["unicom"] != "4837" || beijingSnap["mobile"] != "CMI Basic" {
		t.Fatalf("unexpected beijing snapshot: %s", body)
	}
	guangzhou := backRouteSnapshots[2].(map[string]any)
	if guangzhou["city"] != "guangzhou" || guangzhou["telecom"] != "163" || guangzhou["unicom"] != "169" || guangzhou["mobile"] != "CMI" {
		t.Fatalf("unexpected guangzhou snapshot: %s", body)
	}
	if _, has := shanghai["detected_at"]; !has || shanghai["detected_at"] == "" {
		t.Fatalf("back_route snapshot must carry detected_at: %s", body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverB), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview server B: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["epoch"].(float64) != 0 || len(m["runs"].([]any)) != 0 || len(m["ip"].([]any)) != 0 || len(m["unlock"].([]any)) != 0 {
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
