package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestServerSNIDetectionRunParams(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")

	runURL := fmt.Sprintf("/api/servers/%d/detections/sni/run", serverID)

	// No body: the panel builds the pool from the latest IP detection country.
	if err := e.repo.UpsertIPDetectionResults(ctx, serverID, []repo.IPDetectionResult{
		{Source: "ip.net.coffee", IPVersion: "v4", IP: "203.0.113.7", Country: "JP"},
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", runURL, nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sni run without body: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))
	stored, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	var params struct {
		Hosts []string `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(stored.ParamsJSON), &params); err != nil {
		t.Fatalf("stored sni params must be json: %s", stored.ParamsJSON)
	}
	if len(params.Hosts) == 0 || params.Hosts[0] != "www.sony.jp" {
		t.Fatalf("JP country must pick the JP regional pool first, got %v", params.Hosts)
	}
	for _, host := range params.Hosts {
		if host == "www.ebay.com" {
			t.Fatalf("US-only hosts must not appear in the JP pool: %v", params.Hosts)
		}
	}

	if err := e.repo.CompleteDetectionRun(ctx, runID, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// Explicit hosts override the pool; duplicates fold and case normalizes.
	resp, body = e.do(t, "POST", runURL, map[string]any{
		"params": map[string]any{"hosts": []string{"Example.COM.", "example.com", "www.kernel.org"}},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sni run with hosts: %d %s", resp.StatusCode, body)
	}
	stored, err = e.repo.GetDetectionRun(ctx, int64(jsonMap(t, body)["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stored.ParamsJSON), &params); err != nil {
		t.Fatal(err)
	}
	if len(params.Hosts) != 2 || params.Hosts[0] != "example.com" || params.Hosts[1] != "www.kernel.org" {
		t.Fatalf("hosts must normalize and dedupe, got %v", params.Hosts)
	}
	if err := e.repo.CompleteDetectionRun(ctx, int64(jsonMap(t, body)["id"].(float64)), "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	reject := func(name string, params map[string]any) {
		t.Helper()
		resp, body := e.do(t, "POST", runURL, map[string]any{"params": params}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: expected 422 validation, got %d %s", name, resp.StatusCode, body)
		}
	}
	reject("scheme not a host", map[string]any{"hosts": []string{"https://www.kernel.org"}})
	reject("ip literal", map[string]any{"hosts": []string{"203.0.113.9"}})
	reject("wildcard", map[string]any{"hosts": []string{"*.kernel.org"}})
	reject("oversized host", map[string]any{"hosts": []string{strings.Repeat("a", 254) + ".com"}})
	reject("too many hosts", map[string]any{"hosts": func() []string {
		hosts := make([]string, 33)
		for i := range hosts {
			hosts[i] = fmt.Sprintf("host%d.example.com", i)
		}
		return hosts
	}()})

	// Unknown country (or none detected) falls back to the global pool.
	other := e.seedServer(t, "s2")
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/sni/run", other), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sni run without country: %d %s", resp.StatusCode, body)
	}
	stored, err = e.repo.GetDetectionRun(ctx, int64(jsonMap(t, body)["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stored.ParamsJSON), &params); err != nil {
		t.Fatal(err)
	}
	if len(params.Hosts) == 0 || params.Hosts[0] != "www.kernel.org" {
		t.Fatalf("unknown country must fall back to the global pool, got %v", params.Hosts)
	}
}

func TestAgentSNIDetectionResultsLifecycle(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)
	revBefore := e.revision(t, serverID)

	resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/sni/run", serverID), nil, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sni run: %d %s", resp.StatusCode, body)
	}
	runID := int64(jsonMap(t, body)["id"].(float64))

	finished := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	payload := map[string]any{
		"run_id": runID, "type": "sni", "ok": true,
		"started_at":  finished.Add(-5 * time.Second).UTC().Format(time.RFC3339),
		"finished_at": finished.UTC().Format(time.RFC3339),
		"results": []map[string]any{
			{"host": "slow.example.com", "status": "ok", "tls_version": "TLSv1.3", "alpn": "h2", "http_status": 200, "cdn": "Direct", "rtt_ms": 88.5},
			{"host": "fast.example.com", "status": "ok", "tls_version": "TLSv1.3", "alpn": "h2", "http_status": 301, "cdn": "Akamai", "rtt_ms": 12},
			{"host": "cf.example.com", "status": "warn", "tls_version": "TLSv1.3", "alpn": "h2", "http_status": 200, "cdn": "CF", "notes": "free public CDN (CF)", "rtt_ms": 9},
			{"host": "dead.example.com", "status": "fail", "tls_version": "", "alpn": "", "http_status": 0, "notes": "dial failed"},
		},
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sni results upload: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["accepted"] != true || m["run_state"] != "completed" {
		t.Fatalf("unexpected ack: %s", body)
	}

	results, err := e.repo.ListSNIDetectionResults(ctx, serverID)
	if err != nil || len(results) != 4 {
		t.Fatalf("expected 4 sni snapshots, got %d %v", len(results), err)
	}
	if results[0].Host != "fast.example.com" || results[0].Status != "ok" || results[0].RTTMS != 12 {
		t.Fatalf("ok results must rank by ascending rtt: %+v", results[0])
	}
	if results[1].Host != "slow.example.com" || results[1].RTTMS != 88.5 {
		t.Fatalf("unexpected second ok snapshot: %+v", results[1])
	}
	if results[2].Host != "cf.example.com" || results[2].Status != "warn" || results[2].CDN != "CF" || results[2].Notes == "" {
		t.Fatalf("unexpected warn snapshot: %+v", results[2])
	}
	if results[3].Host != "dead.example.com" || results[3].Status != "fail" {
		t.Fatalf("unexpected fail snapshot: %+v", results[3])
	}
	if !results[0].DetectedAt.Equal(finished) {
		t.Fatalf("detected_at must equal finished_at, got %v want %v", results[0].DetectedAt, finished)
	}
	run, err := e.repo.GetDetectionRun(ctx, runID)
	if err != nil || run.State != repo.DetectionStateCompleted || run.Error != "" {
		t.Fatalf("run must be completed: %+v %v", run, err)
	}
	if rev := e.revision(t, serverID); rev != revBefore {
		t.Fatalf("detection must not bump server_revision: %d -> %d", revBefore, rev)
	}

	dupPayload := map[string]any{
		"run_id": runID, "type": "sni", "ok": true,
		"started_at":  time.Now().UTC().Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
		"results":     []map[string]any{{"host": "late.example.com", "status": "ok", "rtt_ms": 1}},
	}
	resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", dupPayload, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate sni upload: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["accepted"] != false || m["run_state"] != "completed" {
		t.Fatalf("duplicate sni upload must be a no-op, got %s", body)
	}
	results, _ = e.repo.ListSNIDetectionResults(ctx, serverID)
	if len(results) != 4 {
		t.Fatalf("duplicate upload must not add snapshots: %+v", results)
	}

	reject := func(name string, item map[string]any) {
		t.Helper()
		resp, body := e.do(t, "POST", fmt.Sprintf("/api/servers/%d/detections/sni/run", serverID), nil, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("%s: create run: %d %s", name, resp.StatusCode, body)
		}
		nextRun := int64(jsonMap(t, body)["id"].(float64))
		payload := map[string]any{
			"run_id": nextRun, "type": "sni", "ok": true,
			"started_at": time.Now().UTC().Format(time.RFC3339), "finished_at": time.Now().UTC().Format(time.RFC3339),
			"results": []map[string]any{item},
		}
		resp, body = e.doAgent(t, "POST", "/api/agent/detection-results", payload, token)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: expected 422 validation, got %d %s", name, resp.StatusCode, body)
		}
		if err := e.repo.CompleteDetectionRun(ctx, nextRun, "", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	reject("invalid host", map[string]any{"host": "not a host", "status": "ok"})
	reject("invalid status", map[string]any{"host": "a.example.com", "status": "maybe"})
	reject("invalid cdn", map[string]any{"host": "a.example.com", "status": "ok", "cdn": "AliCDN"})
	reject("negative rtt", map[string]any{"host": "a.example.com", "status": "ok", "rtt_ms": -1})
	reject("bad http status", map[string]any{"host": "a.example.com", "status": "ok", "http_status": 999})
	reject("oversized notes", map[string]any{"host": "a.example.com", "status": "ok", "notes": strings.Repeat("x", 257)})
}

func TestServerDetectionsOverviewIncludesSNI(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")

	if err := e.repo.UpsertSNIDetectionResults(ctx, serverID, []repo.SNIResult{
		{Host: "www.kernel.org", Status: "ok", TLSVersion: "TLSv1.3", ALPN: "h2", HTTPStatus: 200, CDN: "Direct", RTTMS: 17},
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	resp, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d/detections", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, body)
	}
	overview := jsonMap(t, body)
	sni, ok := overview["sni"].([]any)
	if !ok || len(sni) != 1 {
		t.Fatalf("overview must carry sni snapshots: %s", body)
	}
	first := sni[0].(map[string]any)
	if first["host"] != "www.kernel.org" || first["status"] != "ok" || first["cdn"] != "Direct" {
		t.Fatalf("unexpected sni snapshot: %s", body)
	}
	if first["rtt_ms"] != float64(17) {
		t.Fatalf("rtt must round-trip: %s", body)
	}
}
