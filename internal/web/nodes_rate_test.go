package web_test

import (
	"fmt"
	"net/http"
	"testing"

	"vps-node/internal/repo"
)

func TestNodeRateUpperBound(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	settings := map[string]any{
		"private_key":      testRealityPrivateKey(t),
		"reality_settings": map[string]any{"server_name": "example.com"},
	}

	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "node.example.com", "name": "huge", "protocol": "vless", "port": 443,
		"settings": settings, "rate": 1e18,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("an unbounded rate must be rejected: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "node.example.com", "name": "max", "protocol": "vless", "port": 444,
		"settings": settings, "rate": repo.MaxNodeRate,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("the maximum rate must be accepted: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"rate": 1e18}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("update must reject an unbounded rate: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/nodes/batch-rate", map[string]any{"ids": []int64{nodeID}, "rate": 1e18}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("batch rate must reject an unbounded rate: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/nodes/batch-rate", map[string]any{"ids": []int64{nodeID}, "rate": 2}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a rate within bounds must be applied: %d %s", resp.StatusCode, body)
	}
}

func TestNodeUpdateKeepsLegacyRateEditable(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "legacy", 445)

	// A rate stored before the cap existed — a restored backup, or a row
	// written by an older panel — must not block unrelated edits.
	if _, err := e.db.Exec(`UPDATE nodes SET rate = 5000 WHERE id = ?`, nodeID); err != nil {
		t.Fatalf("seed legacy rate: %v", err)
	}
	resp, body := e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"name": "renamed"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a stored out-of-range rate must not block unrelated edits: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["name"]; got != "renamed" {
		t.Fatalf("the edit must be applied, got name %v", got)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", nodeID), map[string]any{"rate": 1e18}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("an explicitly submitted out-of-range rate must be rejected: %d %s", resp.StatusCode, body)
	}
}
