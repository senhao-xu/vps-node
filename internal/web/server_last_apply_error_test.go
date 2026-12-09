package web_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHeartbeatLastApplyErrorRoundTrip(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	const applyErr = "apply failed: start reality outbound"
	hb := validHB()
	hb["last_apply_error"] = applyErr
	resp, body := e.doAgent(t, "POST", "/api/agent/heartbeat", hb, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", resp.StatusCode, body)
	}

	s, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastApplyError != applyErr {
		t.Fatalf("repo must store last_apply_error, got %q", s.LastApplyError)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server detail: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["last_apply_error"]; got != applyErr {
		t.Fatalf("server detail must echo last_apply_error, got %v", got)
	}

	resp, body = e.do(t, "GET", "/api/servers", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server list: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	var listed bool
	for _, raw := range items {
		item := raw.(map[string]any)
		if int64(item["id"].(float64)) == serverID {
			listed = true
			if item["last_apply_error"] != applyErr {
				t.Fatalf("server list must echo last_apply_error, got %v", item["last_apply_error"])
			}
		}
	}
	if !listed {
		t.Fatal("server missing from list")
	}

	hb["last_apply_error"] = ""
	resp, body = e.doAgent(t, "POST", "/api/agent/heartbeat", hb, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clearing heartbeat: %d %s", resp.StatusCode, body)
	}
	s, err = e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastApplyError != "" {
		t.Fatalf("empty report must clear last_apply_error, got %q", s.LastApplyError)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d", serverID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server detail after clear: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["last_apply_error"]; got != "" {
		t.Fatalf("cleared last_apply_error must be an empty string, got %v", got)
	}
}

func TestHeartbeatLastApplyErrorTruncated(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "s1")
	token := e.agentKey(t, cookie, serverID)

	hb := validHB()
	hb["last_apply_error"] = strings.Repeat("中", 2000) // 6000 bytes, still valid UTF-8
	resp, body := e.doAgent(t, "POST", "/api/agent/heartbeat", hb, token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", resp.StatusCode, body)
	}
	s, err := e.repo.GetServer(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.LastApplyError) > 1024 {
		t.Fatalf("stored last_apply_error must be capped at 1024 bytes, got %d", len(s.LastApplyError))
	}
	if !utf8.ValidString(s.LastApplyError) {
		t.Fatalf("stored last_apply_error must stay valid UTF-8: %q", s.LastApplyError)
	}
	if !strings.HasPrefix(s.LastApplyError, strings.Repeat("中", 100)) {
		t.Fatalf("stored value must be a prefix of the report, got %q", s.LastApplyError[:60])
	}
}
