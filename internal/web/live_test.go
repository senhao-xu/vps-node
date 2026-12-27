package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/agentstate"
)

func liveReport(t *testing.T, e *testEnv, key string, report agentstate.LiveReport) agentstate.LiveCommands {
	t.Helper()
	res, body := e.doAgent(t, "POST", "/api/agent/live", report, key)
	var commands agentstate.LiveCommands
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &commands) != nil {
		t.Fatalf("live report: %d %s", res.StatusCode, body)
	}
	return commands
}

func TestLiveConnectionsOwnershipAndClose(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	a, b := e.seedServer(t, "a"), e.seedServer(t, "b")
	key, other := e.agentKey(t, cookie, a), e.agentKey(t, cookie, b)
	node, otherNode := e.seedNode(t, a, "first", 443), e.seedNode(t, b, "second", 443)
	user := e.seedUser(t, "alice")
	if err := e.repo.AuthorizeUserNode(t.Context(), user, node); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{key, other} {
		if status, hb := heartbeatResponse(t, e, token, nil); status != 200 || hb["live"] != true {
			t.Fatalf("heartbeat: %d %v", status, hb)
		}
	}
	if res, _ := e.do(t, "GET", "/api/connections", nil, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous access: %d", res.StatusCode)
	}
	if res, _ := e.doAgent(t, "POST", "/api/agent/live", agentstate.LiveReport{Generation: "stale"}, key); res.StatusCode != 409 {
		t.Fatal("accepted snapshot from a previous restore")
	}
	url := fmt.Sprintf("/api/connections?user_id=%d", user)
	e.do(t, "GET", url, nil, cookie)
	if liveReport(t, e, other, agentstate.LiveReport{}).Watch {
		t.Fatal("watch requested from an unrelated server")
	}
	if cmd := liveReport(t, e, key, agentstate.LiveReport{}); !cmd.Watch || !cmd.Targets {
		t.Fatalf("missing watch request: %+v", cmd)
	}
	at := time.Now().Unix()
	report := agentstate.LiveReport{Activity: agentstate.Activity{TCP: 2}, Connections: []agentstate.Connection{
		{ID: "wanted", UserID: user, NodeID: node, Started: at, Active: at, Host: "private.example", Port: 443, Network: "tcp"},
		{ID: "foreign", UserID: user, NodeID: otherNode, Started: at, Active: at, Network: "tcp"},
	}}
	liveReport(t, e, key, report)
	_, body := e.do(t, "GET", "/api/dashboard", nil, cookie)
	dashboard := jsonMap(t, body)
	if dashboard["connections_current"] != float64(2) || dashboard["nodes_online"] != float64(2) {
		t.Fatalf("dashboard counts: %s", body)
	}
	_, body = e.do(t, "GET", url, nil, cookie)
	if !strings.Contains(body, "private.example") || strings.Contains(body, "foreign") || !strings.Contains(body, "user-alice") {
		t.Fatalf("snapshot: %s", body)
	}
	if err := e.repo.SetSetting(t.Context(), "collection.visits", "false"); err != nil {
		t.Fatal(err)
	}
	_, body = e.do(t, "GET", url, nil, cookie)
	if strings.Contains(body, "private.example") || !strings.Contains(body, `"port":0`) {
		t.Fatalf("old destinations still visible: %s", body)
	}
	res, body := e.do(t, "POST", "/api/connections/close", map[string]any{"items": []map[string]any{
		{"id": "wanted", "server_id": a}, {"id": "foreign", "server_id": a}, {"id": "wanted", "server_id": b},
	}}, cookie)
	if res.StatusCode != http.StatusAccepted || jsonMap(t, body)["queued"] != float64(1) {
		t.Fatalf("close: %d %s", res.StatusCode, body)
	}
	if cmd := liveReport(t, e, other, agentstate.LiveReport{}); len(cmd.Close) != 0 {
		t.Fatalf("wrong agent received a close: %+v", cmd)
	}
	if cmd := liveReport(t, e, key, report); cmd.Targets || len(cmd.Close) != 1 || cmd.Close[0] != "wanted" {
		t.Fatalf("close not delivered: %+v", cmd)
	}
	if cmd := liveReport(t, e, key, agentstate.LiveReport{Connections: []agentstate.Connection{}}); len(cmd.Close) != 0 {
		t.Fatalf("acknowledged close still queued: %+v", cmd)
	}
	_, body = e.do(t, "GET", url, nil, cookie)
	if !strings.Contains(body, `"items":[]`) {
		t.Fatalf("snapshot not cleared: %s", body)
	}
}

func TestMonitorAndPublicStatus(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	a := e.seedServer(t, "visible")
	key := e.agentKey(t, cookie, a)
	hidden := e.seedServer(t, "hidden")
	disabled := e.seedServer(t, "disabled")
	if _, err := e.db.Exec("UPDATE servers SET public_visible=0 WHERE id=?", hidden); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("UPDATE servers SET status='disabled' WHERE id=?", disabled); err != nil {
		t.Fatal(err)
	}
	if res, _ := e.do(t, "GET", "/api/public/status", nil, nil); res.StatusCode != 404 {
		t.Fatalf("public by default: %d", res.StatusCode)
	}
	before := time.Now().Unix() - 300
	if _, err := e.db.Exec(`INSERT INTO server_samples(server_id,at,connected_at,instance,cpu,memory,disk) VALUES(?,?,?,'old',20,25,15)`, a, before, before); err != nil {
		t.Fatal(err)
	}
	if code, hb := heartbeatResponse(t, e, key, map[string]any{
		"instance": "new", "public_ip": "203.0.113.17",
		"activity": agentstate.Activity{TCP: 2, UDP: 1, Network: &agentstate.Network{TX: 321, RX: 456, Load: 1.2}},
	}); code != 200 {
		t.Fatalf("heartbeat: %v", hb)
	}
	res, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d/monitor?range=1h", a), nil, cookie)
	m := jsonMap(t, body)
	if res.StatusCode != 200 || len(m["outages"].([]any)) != 1 || len(m["points"].([]any)) != 2 || !strings.Contains(body, `"tx":321`) {
		t.Fatalf("history: %s", body)
	}
	if available := m["availability"].(float64); available < 19 || available > 22 {
		t.Fatalf("availability: %v", available)
	}
	if res, body = e.do(t, "PUT", "/api/settings", map[string]bool{"public_status": true}, cookie); res.StatusCode != 200 {
		t.Fatal(body)
	}
	res, body = e.do(t, "GET", "/api/public/status", nil, nil)
	items := jsonMap(t, body)["items"].([]any)
	if res.StatusCode != 200 || len(items) != 1 || strings.Contains(body, "203.0.113.17") {
		t.Fatalf("public scope: %s", body)
	}
	item := items[0].(map[string]any)
	if len(item) != 6 || item["name"] != "visible" || item["status"] != "active" || item["availability"] == nil {
		t.Fatalf("public fields: %v", item)
	}
	if res, body = e.do(t, "PUT", fmt.Sprintf("/api/servers/%d", a), map[string]string{"status": "disabled"}, cookie); res.StatusCode != 200 {
		t.Fatal(body)
	}
	if status, hb := heartbeatResponse(t, e, key, map[string]any{"stopped": true}); status != 200 || hb["disabled"] != true || hb["live"] != false {
		t.Fatalf("disabled heartbeat: %v", hb)
	}
	if detail := serverDetail(t, e, cookie, a); detail["agent_stopped"] != true || detail["config_status"] != "disabled" {
		t.Fatalf("missing stop acknowledgement: %v", detail)
	}
	_, body = e.do(t, "GET", "/api/public/status", nil, nil)
	if len(jsonMap(t, body)["items"].([]any)) != 0 {
		t.Fatalf("disabled server visible: %s", body)
	}
}

func TestNodeSpeedSchedulingAndResultOwnership(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	a, b := e.seedServer(t, "a"), e.seedServer(t, "b")
	key, other := e.agentKey(t, cookie, a), e.agentKey(t, cookie, b)
	node := e.seedNode(t, a, "node", 443)
	url := fmt.Sprintf("/api/nodes/%d/speed", node)
	heartbeatResponse(t, e, key, nil)
	liveReport(t, e, key, agentstate.LiveReport{})
	if res, body := e.do(t, "PUT", url, map[string]int{"interval_hours": 6}, cookie); res.StatusCode != 200 || jsonMap(t, body)["next_at"].(float64) <= float64(time.Now().Unix()) {
		t.Fatal(body)
	}
	if res, body := e.do(t, "POST", url, nil, cookie); res.StatusCode != 200 || jsonMap(t, body)["state"] != "queued" {
		t.Fatal(body)
	}
	task := liveReport(t, e, key, agentstate.LiveReport{}).Test
	if task == nil || task.Tag != fmt.Sprintf("vless-%d", node) || task.ID == "" {
		t.Fatalf("task: %+v", task)
	}
	if res, _ := e.do(t, "POST", url, nil, cookie); res.StatusCode != http.StatusConflict {
		t.Fatal("duplicate measurement accepted")
	}
	result := agentstate.LiveReport{Result: &agentstate.SpeedResult{ID: task.ID, LatencyMS: 12.5, BytesPerSecond: 1234}}
	liveReport(t, e, other, result)
	_, body := e.do(t, "GET", url, nil, cookie)
	if jsonMap(t, body)["state"] != "running" {
		t.Fatalf("accepted cross-server result: %s", body)
	}
	liveReport(t, e, key, result)
	_, body = e.do(t, "GET", url, nil, cookie)
	if jsonMap(t, body)["state"] != "done" || !strings.Contains(body, `"bytes_per_second":1234`) {
		t.Fatalf("result: %s", body)
	}
	if _, err := e.db.Exec("UPDATE node_tests SET next_at=unixepoch()-1 WHERE node_id=?", node); err != nil {
		t.Fatal(err)
	}
	if next := liveReport(t, e, key, agentstate.LiveReport{}).Test; next == nil || next.ID == task.ID {
		t.Fatalf("scheduled task: %+v", next)
	}
	if _, err := e.db.Exec("UPDATE node_tests SET started_at=unixepoch()-61 WHERE node_id=?", node); err != nil {
		t.Fatal(err)
	}
	_, body = e.do(t, "GET", url, nil, cookie)
	if jsonMap(t, body)["state"] != "timeout" {
		t.Fatalf("missing timeout: %s", body)
	}
	if res, body := e.do(t, "POST", url, nil, cookie); res.StatusCode != 200 {
		t.Fatal(body)
	}
	if _, err := e.db.Exec("UPDATE node_tests SET queued_at=unixepoch()-301 WHERE node_id=?", node); err != nil {
		t.Fatal(err)
	}
	if next := liveReport(t, e, key, agentstate.LiveReport{}).Test; next != nil {
		t.Fatalf("expired manual request started: %+v", next)
	}
}

func TestNaturalExpiryFilterAndRenewal(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	id := e.seedUser(t, "renew")
	if _, err := e.db.Exec("UPDATE users SET expires_at=unixepoch()-10 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]float64{"expired": 1, "active": 0} {
		_, body := e.do(t, "GET", "/api/users?status="+status, nil, cookie)
		if jsonMap(t, body)["total"] != want {
			t.Fatalf("filter %s: %s", status, body)
		}
	}
	path := fmt.Sprintf("/api/users/%d", id)
	_, body := e.do(t, "GET", path, nil, cookie)
	if jsonMap(t, body)["status"] != "expired" {
		t.Fatal(body)
	}
	_, body = e.do(t, "PUT", path, map[string]string{"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, cookie)
	if jsonMap(t, body)["status"] != "active" {
		t.Fatalf("renewal: %s", body)
	}
}
