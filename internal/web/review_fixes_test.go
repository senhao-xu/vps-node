package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"vps-node/internal/repo"
)

func TestNodeListRejectsNonNumericServerID(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	for _, raw := range []string{"1abc", "0", "-3", "abc"} {
		resp, body := e.do(t, "GET", fmt.Sprintf("/api/nodes?server_id=%s", raw), nil, cookie)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
			t.Fatalf("server_id=%q must be 400 invalid_request, got %d %s", raw, resp.StatusCode, body)
		}
	}

	serverID := e.seedServer(t, "s1")
	e.seedNode(t, serverID, "n1", 8000)
	resp, body := e.do(t, "GET", fmt.Sprintf("/api/nodes?server_id=%d", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("numeric server_id must pass, got %d %s", resp.StatusCode, body)
	}
	if items := jsonMap(t, body)["items"].([]any); len(items) != 1 {
		t.Fatalf("expected 1 node, got %s", body)
	}
}

func TestNameLengthCountsRunesNotBytes(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	longBytes := strings.Repeat("中", 129) // 129 runes, 387 bytes
	resp, body := e.do(t, "POST", "/api/servers", map[string]any{"name": longBytes}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("129-rune server name must be 422, got %d %s", resp.StatusCode, body)
	}

	okBytes := strings.Repeat("中", 128) // 128 runes, 384 bytes — valid by rune count
	resp, body = e.do(t, "POST", "/api/servers", map[string]any{"name": okBytes}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("128-rune server name must be accepted, got %d %s", resp.StatusCode, body)
	}

	serverID := e.seedServer(t, "s1")
	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "n.example.com", "name": longBytes,
		"protocol": repo.ProtocolShadowsocks, "port": 8388,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("129-rune node name must be 422, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": longBytes, "source_type": "links", "content": "ss://YWVzLTI1Ni1nY206cGFzc0AxLjIuMy40OjQ0Mw#x",
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("129-rune custom node name must be 422, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": okBytes, "source_type": "links", "content": "ss://YWVzLTI1Ni1nY206cGFzc0AxLjIuMy40OjQ0Mw#x",
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("128-rune custom node name must be accepted, got %d %s", resp.StatusCode, body)
	}
}
