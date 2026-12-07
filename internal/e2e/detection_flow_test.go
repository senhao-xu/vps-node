package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/agentclient"
)

func (e *panelEnv) doStatus(method, path string, body any, cookie *http.Cookie) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal: %v", err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestDetectionEndToEndFlow(t *testing.T) {
	env := newPanelEnv(t)
	cookie := env.login()
	ctx := context.Background()

	server1, key1 := createDetectionServer(t, env, cookie, "DET-01")
	server2, key2 := createDetectionServer(t, env, cookie, "DET-02")
	agent1 := newDetectionAgent(t, env, key1)
	agent2 := newDetectionAgent(t, env, key2)

	// Admin triggers an IP detection with a specific source.
	resp, body := env.do("POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", server1),
		map[string]any{"params": map[string]any{"source": "ip-api.com"}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ip run: %d %s", resp.StatusCode, body)
	}
	runID := int64(body["id"].(float64))
	if body["type"] != "ip" || body["state"] != "pending" {
		t.Fatalf("unexpected run DTO: %s", body)
	}

	overview := getDetectionsOverview(t, env, cookie, server1)
	if overview["epoch"].(float64) != 1 {
		t.Fatalf("epoch must be 1 after run creation, got %s", overview)
	}
	runs := overview["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("expected 1 pending run, got %s", overview)
	}
	pendingRun := runs[0].(map[string]any)
	if pendingRun["id"].(float64) != float64(runID) || pendingRun["state"] != "pending" {
		t.Fatalf("unexpected run in overview: %s", overview)
	}
	if params := pendingRun["params"].(map[string]any); params["source"] != "ip-api.com" {
		t.Fatalf("run params must carry the source, got %s", overview)
	}

	// Agents observe the epoch through the heartbeat.
	hb, err := agent1.Heartbeat(ctx, detectionHeartbeat())
	if err != nil {
		t.Fatalf("heartbeat server1: %v", err)
	}
	if hb.DetectionEpoch != 1 {
		t.Fatalf("heartbeat detection_epoch = %d, want 1", hb.DetectionEpoch)
	}
	hb2, err := agent2.Heartbeat(ctx, detectionHeartbeat())
	if err != nil {
		t.Fatalf("heartbeat server2: %v", err)
	}
	if hb2.DetectionEpoch != 0 {
		t.Fatalf("server2 detection_epoch = %d, want 0", hb2.DetectionEpoch)
	}

	// Pending pull is scoped per server.
	pending1, err := agent1.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending server1: %v", err)
	}
	if pending1.Epoch != 1 || len(pending1.Runs) != 1 || pending1.Runs[0].ID != runID || pending1.Runs[0].Type != "ip" {
		t.Fatalf("unexpected pending offer for server1: %+v", pending1)
	}
	var params struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal(pending1.Runs[0].Params, &params); err != nil || params.Source != "ip-api.com" {
		t.Fatalf("offer params must carry the source: %+v %v", pending1.Runs[0].Params, err)
	}
	pending2, err := agent2.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending server2: %v", err)
	}
	if pending2.Epoch != 0 || len(pending2.Runs) != 0 {
		t.Fatalf("server2 agent must not see server1 runs: %+v", pending2)
	}

	// Agent reports success with two source snapshots.
	now := time.Now().UTC()
	ipItems := []agentclient.IPResultItem{
		{Source: "ip-api.com", IPVersion: "v4", IP: "203.0.113.7", ASN: "AS4837", ASOrg: "CHINA UNICOM Backbone",
			Country: "CN", City: "Shanghai", IPType: "isp", Native: "native", Latitude: 31.22, Longitude: 121.45},
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "198.51.100.9", ASN: "AS13335", ASOrg: "Cloudflare, Inc.",
			Country: "US", City: "Ashburn", IPType: "hosting", Native: "broadcast", Latitude: 39.04, Longitude: -77.49},
	}
	rawItems, err := marshalDetectionItems(ipItems)
	if err != nil {
		t.Fatalf("marshal items: %v", err)
	}
	ack, err := agent1.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "ip", OK: true,
		StartedAt:  now.Add(-10 * time.Second),
		FinishedAt: now,
		Results:    rawItems,
	})
	if err != nil {
		t.Fatalf("detection results: %v", err)
	}
	if !ack.Accepted || ack.RunState != "completed" {
		t.Fatalf("unexpected ack: %+v", ack)
	}

	before := getDetectionsOverview(t, env, cookie, server1)
	completed := before["runs"].([]any)
	if len(completed) != 1 || completed[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("run must be completed in the overview: %s", before)
	}
	snapshots := before["ip"].([]any)
	if len(snapshots) != 2 {
		t.Fatalf("expected 2 ip snapshots, got %s", before)
	}
	first := snapshots[0].(map[string]any)
	if first["source"] != "ip-api.com" || first["ip"] != "203.0.113.7" || first["asn"] != "AS4837" ||
		first["as_org"] != "CHINA UNICOM Backbone" || first["country"] != "CN" || first["city"] != "Shanghai" ||
		first["ip_type"] != "isp" || first["native"] != "native" ||
		first["latitude"] != 31.22 || first["longitude"] != 121.45 || first["detected_at"] == "" {
		t.Fatalf("unexpected first snapshot: %s", before)
	}
	second := snapshots[1].(map[string]any)
	if second["source"] != "ip.net.coffee" || second["ip"] != "198.51.100.9" || second["asn"] != "AS13335" ||
		second["as_org"] != "Cloudflare, Inc." || second["country"] != "US" || second["city"] != "Ashburn" ||
		second["ip_type"] != "hosting" || second["native"] != "broadcast" ||
		second["latitude"] != 39.04 || second["longitude"] != -77.49 {
		t.Fatalf("unexpected second snapshot: %s", before)
	}

	// Duplicate report for a terminal run is a 200 no-op that rewrites nothing.
	dupItems, err := marshalDetectionItems([]agentclient.IPResultItem{
		{Source: "ip-api.com", IPVersion: "v4", IP: "100.64.0.1", Country: "XX"},
	})
	if err != nil {
		t.Fatalf("marshal items: %v", err)
	}
	dupAck, err := agent1.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "ip", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Results:    dupItems,
	})
	if err != nil {
		t.Fatalf("duplicate report: %v", err)
	}
	if dupAck.Accepted || dupAck.RunState != "completed" {
		t.Fatalf("duplicate report must be accepted:false, got %+v", dupAck)
	}
	afterDup := getDetectionsOverview(t, env, cookie, server1)
	if detectionsFingerprint(t, before) != detectionsFingerprint(t, afterDup) {
		t.Fatalf("duplicate report must not change the overview:\nbefore %s\nafter  %s",
			detectionsFingerprint(t, before), detectionsFingerprint(t, afterDup))
	}

	// A second server's agent must not report on server1's run.
	_, err = agent2.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "ip", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
	})
	var apiErr *agentclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		t.Fatalf("cross-server run report must be 404, got %v", err)
	}

	// Failure path: a second run reports a source failure without touching snapshots.
	resp, body = env.do("POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", server1), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create failing run: %d %s", resp.StatusCode, body)
	}
	failRunID := int64(body["id"].(float64))
	overview = getDetectionsOverview(t, env, cookie, server1)
	if overview["epoch"].(float64) != 2 {
		t.Fatalf("epoch must be 2 after the second run, got %s", overview)
	}
	pending1, err = agent1.DetectionPending(ctx)
	if err != nil || len(pending1.Runs) != 1 || pending1.Runs[0].ID != failRunID {
		t.Fatalf("pending must expose the new run: %+v %v", pending1, err)
	}
	failAck, err := agent1.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: failRunID, Type: "ip", OK: false, Error: "source ip-api.com unreachable",
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("failed report: %v", err)
	}
	if !failAck.Accepted || failAck.RunState != "failed" {
		t.Fatalf("unexpected failed ack: %+v", failAck)
	}
	overview = getDetectionsOverview(t, env, cookie, server1)
	runs = overview["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs in the overview, got %s", overview)
	}
	newest := runs[0].(map[string]any)
	if newest["id"].(float64) != float64(failRunID) || newest["state"] != "failed" || newest["error"] != "source ip-api.com unreachable" {
		t.Fatalf("failed run must expose state and error newest-first: %s", overview)
	}
	if runs[1].(map[string]any)["state"] != "completed" {
		t.Fatalf("first run must stay completed: %s", overview)
	}
	if got := len(overview["ip"].([]any)); got != 2 {
		t.Fatalf("failed run must not store snapshots, got %d", got)
	}
	if overview["epoch"].(float64) != 2 {
		t.Fatalf("terminal reports must not bump the epoch, got %s", overview)
	}

	// Offline server: creating a run never fails and the run stays pending until
	// the agent shows up and consumes it.
	resp, body = env.do("POST", fmt.Sprintf("/api/servers/%d/detections/ip/run", server2),
		map[string]any{"params": map[string]any{"source": "ippure.com"}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create run on server2: %d %s", resp.StatusCode, body)
	}
	server2RunID := int64(body["id"].(float64))
	overview2 := getDetectionsOverview(t, env, cookie, server2)
	if overview2["epoch"].(float64) != 1 {
		t.Fatalf("server2 epoch must be 1, got %s", overview2)
	}
	if r := overview2["runs"].([]any); len(r) != 1 || r[0].(map[string]any)["state"] != "pending" {
		t.Fatalf("run must stay pending without an agent, got %s", overview2)
	}
	pending2, err = agent2.DetectionPending(ctx)
	if err != nil || len(pending2.Runs) != 1 || pending2.Runs[0].ID != server2RunID {
		t.Fatalf("server2 agent must pick up the pending run: %+v %v", pending2, err)
	}
	pureItems, err := marshalDetectionItems([]agentclient.IPResultItem{
		{Source: "ippure.com", IPVersion: "v4", IP: "192.0.2.55", ASN: "AS6939", ASOrg: "Hurricane Electric",
			Country: "DE", City: "Frankfurt", IPType: "isp", Native: "native", Latitude: 50.11, Longitude: 8.68},
	})
	if err != nil {
		t.Fatalf("marshal items: %v", err)
	}
	ack2, err := agent2.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: server2RunID, Type: "ip", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Results:    pureItems,
	})
	if err != nil || !ack2.Accepted || ack2.RunState != "completed" {
		t.Fatalf("server2 report: ack=%+v err=%v", ack2, err)
	}
	overview2 = getDetectionsOverview(t, env, cookie, server2)
	if r := overview2["runs"].([]any); len(r) != 1 || r[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("server2 run must be completed: %s", overview2)
	}
	snapshots2 := overview2["ip"].([]any)
	if len(snapshots2) != 1 || snapshots2[0].(map[string]any)["source"] != "ippure.com" ||
		snapshots2[0].(map[string]any)["ip"] != "192.0.2.55" {
		t.Fatalf("unexpected server2 snapshot: %s", overview2)
	}
	pending1, err = agent1.DetectionPending(ctx)
	if err != nil || pending1.Epoch != 2 || len(pending1.Runs) != 0 {
		t.Fatalf("terminal runs must leave the pending set: %+v %v", pending1, err)
	}
}

func TestUnlockDetectionEndToEndFlow(t *testing.T) {
	env := newPanelEnv(t)
	cookie := env.login()
	ctx := context.Background()

	serverID, key := createDetectionServer(t, env, cookie, "DET-UNLOCK")
	agent := newDetectionAgent(t, env, key)

	resp, body := env.do("POST", fmt.Sprintf("/api/servers/%d/detections/unlock/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create unlock run: %d %s", resp.StatusCode, body)
	}
	runID := int64(body["id"].(float64))
	if body["type"] != "unlock" || body["state"] != "pending" {
		t.Fatalf("unexpected unlock run DTO: %s", body)
	}
	if _, has := body["params"]; has {
		t.Fatalf("unlock run must not carry params, got %s", body)
	}

	pending, err := agent.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending.Epoch != 1 || len(pending.Runs) != 1 || pending.Runs[0].ID != runID || pending.Runs[0].Type != "unlock" {
		t.Fatalf("unexpected pending offer: %+v", pending)
	}

	now := time.Now().UTC()
	unlockItems := []agentclient.UnlockResultItem{
		{Platform: "netflix", Status: "true", Region: "US"},
		{Platform: "claude", Status: "false", Region: ""},
	}
	rawItems := make([]agentclient.DetectionItem, 0, len(unlockItems))
	for _, item := range unlockItems {
		buf, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal unlock item: %v", err)
		}
		rawItems = append(rawItems, buf)
	}
	ack, err := agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "unlock", OK: true,
		StartedAt:  now.Add(-5 * time.Second),
		FinishedAt: now,
		Results:    rawItems,
	})
	if err != nil {
		t.Fatalf("unlock results: %v", err)
	}
	if !ack.Accepted || ack.RunState != "completed" {
		t.Fatalf("unexpected unlock ack: %+v", ack)
	}

	overview := getDetectionsOverview(t, env, cookie, serverID)
	snapshots := overview["unlock"].([]any)
	if len(snapshots) != 2 {
		t.Fatalf("expected 2 unlock snapshots, got %s", overview)
	}
	first := snapshots[0].(map[string]any)
	if first["platform"] != "claude" || first["status"] != "false" || first["detected_at"] == nil {
		t.Fatalf("unexpected claude snapshot: %s", overview)
	}
	second := snapshots[1].(map[string]any)
	if second["platform"] != "netflix" || second["status"] != "true" || second["region"] != "US" {
		t.Fatalf("unexpected netflix snapshot: %s", overview)
	}
	completed := overview["runs"].([]any)
	if len(completed) != 1 || completed[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("unlock run must be completed in the overview: %s", overview)
	}

	dupRaw, err := json.Marshal(agentclient.UnlockResultItem{Platform: "netflix", Status: "false", Region: "CN"})
	if err != nil {
		t.Fatalf("marshal duplicate item: %v", err)
	}
	dupAck, err := agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "unlock", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Results:    []agentclient.DetectionItem{dupRaw},
	})
	if err != nil {
		t.Fatalf("duplicate unlock report: %v", err)
	}
	if dupAck.Accepted || dupAck.RunState != "completed" {
		t.Fatalf("duplicate unlock report must be accepted:false, got %+v", dupAck)
	}
	afterDup := getDetectionsOverview(t, env, cookie, serverID)
	if detectionsFingerprint(t, overview) != detectionsFingerprint(t, afterDup) {
		t.Fatalf("duplicate unlock report must not change the overview")
	}
}

func TestBackRouteDetectionEndToEndFlow(t *testing.T) {
	env := newPanelEnv(t)
	cookie := env.login()
	ctx := context.Background()

	serverID, key := createDetectionServer(t, env, cookie, "DET-BACKROUTE")
	agent := newDetectionAgent(t, env, key)

	resp, body := env.do("POST", fmt.Sprintf("/api/servers/%d/detections/back_route/run", serverID), map[string]any{}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create back_route run: %d %s", resp.StatusCode, body)
	}
	runID := int64(body["id"].(float64))
	if body["type"] != "back_route" || body["state"] != "pending" {
		t.Fatalf("unexpected back_route run DTO: %s", body)
	}
	if _, has := body["params"]; has {
		t.Fatalf("back_route run must not carry params, got %s", body)
	}

	pending, err := agent.DetectionPending(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending.Epoch != 1 || len(pending.Runs) != 1 || pending.Runs[0].ID != runID || pending.Runs[0].Type != "back_route" {
		t.Fatalf("unexpected pending offer: %+v", pending)
	}

	now := time.Now().UTC()
	backRouteItems := []agentclient.BackRouteResultItem{
		{City: "guangzhou", Telecom: "163", Unicom: "169", Mobile: "CMI"},
		{City: "shanghai", Telecom: "CN2 GIA", Unicom: "9929", Mobile: "CMIN2"},
		{City: "beijing", Telecom: "CN2 GT", Unicom: "4837", Mobile: "CMI Basic"},
	}
	rawItems := make([]agentclient.DetectionItem, 0, len(backRouteItems))
	for _, item := range backRouteItems {
		buf, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal back_route item: %v", err)
		}
		rawItems = append(rawItems, buf)
	}
	ack, err := agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: runID, Type: "back_route", OK: true,
		StartedAt:  now.Add(-15 * time.Second),
		FinishedAt: now,
		Results:    rawItems,
	})
	if err != nil {
		t.Fatalf("back_route results: %v", err)
	}
	if !ack.Accepted || ack.RunState != "completed" {
		t.Fatalf("unexpected back_route ack: %+v", ack)
	}

	overview := getDetectionsOverview(t, env, cookie, serverID)
	snapshots := overview["back_route"].([]any)
	if len(snapshots) != 3 {
		t.Fatalf("expected 3 back_route snapshots in fixed city order, got %s", overview)
	}
	first := snapshots[0].(map[string]any)
	if first["city"] != "shanghai" || first["telecom"] != "CN2 GIA" || first["unicom"] != "9929" || first["mobile"] != "CMIN2" || first["detected_at"] == nil {
		t.Fatalf("unexpected shanghai snapshot: %s", overview)
	}
	second := snapshots[1].(map[string]any)
	if second["city"] != "beijing" || second["telecom"] != "CN2 GT" || second["mobile"] != "CMI Basic" {
		t.Fatalf("unexpected beijing snapshot: %s", overview)
	}
	third := snapshots[2].(map[string]any)
	if third["city"] != "guangzhou" || third["unicom"] != "169" || third["mobile"] != "CMI" {
		t.Fatalf("unexpected guangzhou snapshot: %s", overview)
	}
	completed := overview["runs"].([]any)
	if len(completed) != 1 || completed[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("back_route run must be completed in the overview: %s", overview)
	}

	// A report with an invalid city is rejected and leaves the run pending; the
	// panel stays 409-free because the run is already terminal for the retry.
	dupRunResp, dupRunBody := env.do("POST", fmt.Sprintf("/api/servers/%d/detections/back_route/run", serverID), map[string]any{}, cookie)
	if dupRunResp.StatusCode != http.StatusCreated {
		t.Fatalf("create second back_route run: %d %s", dupRunResp.StatusCode, dupRunBody)
	}
	secondRunID := int64(dupRunBody["id"].(float64))
	invalidRaw, err := json.Marshal(agentclient.BackRouteResultItem{City: "tokyo", Telecom: "163", Unicom: "169", Mobile: "CMI"})
	if err != nil {
		t.Fatalf("marshal invalid item: %v", err)
	}
	_, err = agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: secondRunID, Type: "back_route", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Results:    []agentclient.DetectionItem{invalidRaw},
	})
	var apiErr *agentclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid city report must be 422, got %v", err)
	}
	okRaw, err := json.Marshal(agentclient.BackRouteResultItem{City: "shanghai", Telecom: "CN2 GT", Unicom: "4837", Mobile: "CMI"})
	if err != nil {
		t.Fatalf("marshal item: %v", err)
	}
	retryAck, err := agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: secondRunID, Type: "back_route", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Results:    []agentclient.DetectionItem{okRaw},
	})
	if err != nil || !retryAck.Accepted || retryAck.RunState != "completed" {
		t.Fatalf("retry after invalid city: ack=%+v err=%v", retryAck, err)
	}
	finalOverview := getDetectionsOverview(t, env, cookie, serverID)
	finalSnapshots := finalOverview["back_route"].([]any)
	if len(finalSnapshots) != 3 {
		t.Fatalf("second run must upsert snapshots idempotently, got %s", finalOverview)
	}
	if finalSnapshots[0].(map[string]any)["telecom"] != "CN2 GT" {
		t.Fatalf("second run must replace the shanghai snapshot: %s", finalOverview)
	}

	// Duplicate report for the terminal second run rewrites nothing.
	dupAck, err := agent.DetectionResults(ctx, agentclient.DetectionResultRequest{
		RunID: secondRunID, Type: "back_route", OK: true,
		StartedAt:  now,
		FinishedAt: now.Add(2 * time.Second),
		Results:    []agentclient.DetectionItem{okRaw},
	})
	if err != nil {
		t.Fatalf("duplicate back_route report: %v", err)
	}
	if dupAck.Accepted || dupAck.RunState != "completed" {
		t.Fatalf("duplicate back_route report must be accepted:false, got %+v", dupAck)
	}
	afterDup := getDetectionsOverview(t, env, cookie, serverID)
	if detectionsFingerprint(t, finalOverview) != detectionsFingerprint(t, afterDup) {
		t.Fatalf("duplicate back_route report must not change the overview")
	}
}

func detectionHeartbeat() agentclient.HeartbeatRequest {
	return agentclient.HeartbeatRequest{
		Version: "0.1.0-e2e", CPUPercent: 10, MemoryPercent: 30, DiskPercent: 50, UptimeSeconds: 1234,
	}
}

func marshalDetectionItems(items []agentclient.IPResultItem) ([]agentclient.DetectionItem, error) {
	out := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		out = append(out, buf)
	}
	return out, nil
}

func createDetectionServer(t *testing.T, env *panelEnv, cookie *http.Cookie, name string) (int64, string) {
	t.Helper()
	_, out := env.do("POST", "/api/servers", map[string]string{"name": name}, cookie)
	id := int64(out["id"].(float64))
	key, _ := out["agent_key"].(string)
	if key == "" {
		t.Fatalf("create server must return agent_key, got %s", out)
	}
	return id, key
}

func newDetectionAgent(t *testing.T, env *panelEnv, key string) *agentclient.Client {
	t.Helper()
	client, err := agentclient.New(env.ts.URL)
	if err != nil {
		t.Fatalf("new agent client: %v", err)
	}
	client.SetKey(key)
	return client
}

func getDetectionsOverview(t *testing.T, env *panelEnv, cookie *http.Cookie, serverID int64) map[string]any {
	t.Helper()
	_, out := env.do("GET", fmt.Sprintf("/api/servers/%d/detections", serverID), nil, cookie)
	return out
}

func detectionsFingerprint(t *testing.T, overview map[string]any) string {
	t.Helper()
	buf, err := json.Marshal(overview)
	if err != nil {
		t.Fatalf("marshal overview: %v", err)
	}
	return string(buf)
}
