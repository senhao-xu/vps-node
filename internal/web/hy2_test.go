package web_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHY2ManagedRangesAndSubscription(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	server := e.seedServer(t, "hy")
	token := e.agentKey(t, cookie, server)
	cert, key := testTLSMaterial(t, "hy.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	create := func(port int, mode, interval string, want int) int64 {
		t.Helper()
		resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
			"protocol": "hysteria2", "server_id": server, "name": "hy", "address": "192.0.2.1", "port": port,
			"settings": map[string]any{"certificate": cert, "private_key": key, "tls": map[string]string{"server_name": "hy.example.com"}, "hop_mode": mode, "hop_interval": interval},
		}, cookie)
		if resp.StatusCode != want {
			t.Fatalf("got %d want %d: %s", resp.StatusCode, want, body)
		}
		if want != 201 {
			return 0
		}
		return int64(jsonMap(t, body)["id"].(float64))
	}
	first := create(443, "auto", "", 201)
	second := create(8443, "auto", "", 201)
	create(1443, "custom", "30999-31000", 409)
	create(1443, "manual", "29999-30000", 409)
	create(30001, "manual", "", 409)
	create(1443, "custom", "", 422)
	create(1443, "unknown", "", 422)
	config := func() map[string]any {
		resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, token)
		if resp.StatusCode != 200 {
			t.Fatal(body)
		}
		m := jsonMap(t, body)
		return m["hy2_forwarding"].(map[string]any)
	}
	payload := config()
	rules := payload["rules"].([]any)
	if payload["backend"] != "auto" || len(rules) != 2 || rules[0].(map[string]any)["start"] != float64(30000) || rules[1].(map[string]any)["start"] != float64(29000) {
		t.Fatalf("unexpected allocation %v", payload)
	}
	user := e.seedUser(t, "hyuser")
	if err := e.repo.AuthorizeUserNode(ctx, user, first); err != nil {
		t.Fatal(err)
	}
	_, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	path := extractPath(subscriptionURL(t, body))
	check := func(want bool) {
		t.Helper()
		resp, body := e.do(t, "GET", path+"?flag=general", nil, nil)
		links, err := base64.StdEncoding.DecodeString(body)
		if resp.StatusCode != 200 || err != nil || !strings.Contains(string(links), "hysteria2://") || strings.Contains(string(links), "mport=30000-30999") != want {
			t.Fatalf("general hopping want %v got %q", want, links)
		}
		resp, body = e.do(t, "GET", path+"?flag=clash-meta", nil, nil)
		if resp.StatusCode != 200 || strings.Contains(body, "30000-30999") != want {
			t.Fatalf("clash hopping want %v", want)
		}
		resp, body = e.do(t, "GET", fmt.Sprintf("/api/nodes/%d/share?user_id=%d", first, user), nil, cookie)
		if resp.StatusCode != 200 || strings.Contains(body, "mport=30000-30999") != want {
			t.Fatalf("share hopping want %v", want)
		}
	}
	check(false)
	report := map[string]any{"backend": "iptables-nft", "ipv4": true, "ipv6": true, "rules": rules}
	heartbeat := func() {
		if code, _ := heartbeatResponse(t, e, token, map[string]any{"hy2_status": report}); code != 200 {
			t.Fatal(code)
		}
	}
	heartbeat()
	check(true)
	report["ipv4"] = false
	heartbeat()
	check(false)
	report["ipv4"] = true
	heartbeat()
	check(true)
	put := func(path string, data map[string]any, want int) {
		t.Helper()
		resp, body := e.do(t, "PUT", path, data, cookie)
		if resp.StatusCode != want {
			t.Fatalf("PUT %s %d %s", path, resp.StatusCode, body)
		}
	}
	put("/api/nodes/"+formatID(first), map[string]any{"port": 29000}, 409)
	// The primary hostname can resolve to either family. Test both single-
	// family reports before the Agent confirms the full range for both.
	put("/api/nodes/"+formatID(first), map[string]any{"address": "hy.example.com"}, 200)
	for _, families := range []struct{ v4, v6 bool }{{true, false}, {false, true}, {true, true}} {
		report["ipv4"], report["ipv6"] = families.v4, families.v6
		heartbeat()
		check(families.v4 && families.v6)
	}
	put("/api/nodes/"+formatID(first), map[string]any{"address": "2001:db8::2"}, 200)
	for _, ipv6 := range []bool{true, false} {
		report["ipv4"], report["ipv6"] = !ipv6, ipv6
		heartbeat()
		check(ipv6)
	}
	put("/api/nodes/"+formatID(first), map[string]any{"address": "192.0.2.1", "ipv6_enabled": true, "ipv6_address": "2001:db8::1"}, 200)
	for _, ipv4 := range []bool{true, false} {
		report["ipv4"], report["ipv6"] = ipv4, !ipv4
		heartbeat()
		_, body := e.do(t, "GET", path+"?flag=general", nil, nil)
		decoded, err := base64.StdEncoding.DecodeString(body)
		links := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		if err != nil || len(links) != 2 || strings.Contains(links[0], "mport=") != ipv4 || strings.Contains(links[1], "mport=") == ipv4 {
			t.Fatalf("family-specific hopping ipv4=%v: %q", ipv4, links)
		}
		_, clash := e.do(t, "GET", path+"?flag=clash-meta", nil, nil)
		if strings.Count(clash, "30000-30999") != 1 {
			t.Fatal("only the confirmed family should receive a range")
		}
	}
	// Only IPv6 is confirmed. The explicitly designated IPv6 entry can hop
	// even though the primary hostname still needs IPv4 confirmation.
	put("/api/nodes/"+formatID(first), map[string]any{"address": "hy.example.com", "ipv6_address": "hy6.example.com"}, 200)
	report["ipv4"], report["ipv6"] = false, true
	heartbeat()
	_, shared := e.do(t, "GET", fmt.Sprintf("/api/nodes/%d/share?user_id=%d", first, user), nil, cookie)
	links := jsonMap(t, shared)["links"].([]any)
	if len(links) != 2 || strings.Contains(links[0].(string), "mport=") || !strings.Contains(links[1].(string), "mport=30000-30999") {
		t.Fatalf("wrong address families for shared links: %v", links)
	}
	put("/api/nodes/"+formatID(first), map[string]any{"port": 444}, 200)
	check(false)
	put("/api/nodes/"+formatID(second), map[string]any{"status": "disabled"}, 200)
	if len(config()["rules"].([]any)) != 1 {
		t.Fatal("disabled node still forwarded")
	}
	serverPath := "/api/servers/" + formatID(server)
	put(serverPath, map[string]any{"hy2_backend": "invalid"}, 422)
	put(serverPath, map[string]any{"hy2_backend": "manual"}, 200)
	if cfg := config(); cfg["backend"] != "manual" || cfg["rules"] != nil {
		t.Fatal(cfg)
	}
	check(true)
	put(serverPath, map[string]any{"hy2_backend": "nftables"}, 200)
	check(false)
	// Copying an auto-allocated HY2 node clears its hop_interval so enabling the
	// copy allocates a fresh block instead of conflicting with the source node.
	copyResp, copyBody := e.do(t, "POST", "/api/nodes/"+formatID(first)+"/copy", nil, cookie)
	if copyResp.StatusCode != 201 {
		t.Fatalf("copy: %d %s", copyResp.StatusCode, copyBody)
	}
	copied := int64(jsonMap(t, copyBody)["id"].(float64))
	_, detailBody := e.do(t, "GET", "/api/nodes/"+formatID(copied), nil, cookie)
	copiedSettings := jsonMap(t, detailBody)["settings"].(map[string]any)
	if copiedSettings["hop_mode"] != "auto" || copiedSettings["hop_interval"] != nil {
		t.Fatalf("copied auto node should defer range allocation: %+v", copiedSettings)
	}
	// Disabled edits may temporarily hold a colliding port without 409; enabling
	// with a free port allocates a fresh non-overlapping range.
	put("/api/nodes/"+formatID(copied), map[string]any{"port": 30005, "status": "disabled"}, 200)
	put("/api/nodes/"+formatID(copied), map[string]any{"status": "active"}, 409)
	batchEnable := func(ids ...int64) []any {
		t.Helper()
		resp, raw := e.do(t, "POST", "/api/nodes/batch-status", map[string]any{
			"ids": ids, "status": "active",
		}, cookie)
		result := jsonMap(t, raw)
		if resp.StatusCode != 200 || result["updated"] != float64(1) {
			t.Fatalf("batch enable: %d %s", resp.StatusCode, raw)
		}
		return result["skipped"].([]any)
	}
	if skipped := batchEnable(second, copied); len(skipped) != 1 || skipped[0].(map[string]any)["id"] != float64(copied) {
		t.Fatalf("only the copy overlapping the first node should be skipped: %v", skipped)
	}
	put("/api/nodes/"+formatID(copied), map[string]any{"port": 9443}, 200)
	if skipped := batchEnable(copied); len(skipped) != 0 {
		t.Fatalf("copy with a free port was skipped: %v", skipped)
	}
	_, detailBody = e.do(t, "GET", "/api/nodes/"+formatID(copied), nil, cookie)
	if got := jsonMap(t, detailBody)["settings"].(map[string]any)["hop_interval"]; got != "28000-28999" {
		t.Fatalf("enabled copy allocated %v, want 28000-28999", got)
	}
	put("/api/nodes/"+formatID(second), map[string]any{"status": "disabled"}, 200)
	resp, _ := e.do(t, "DELETE", "/api/nodes/"+formatID(copied), nil, cookie)
	if resp.StatusCode != 200 {
		t.Fatalf("delete copy: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "DELETE", "/api/nodes/"+formatID(first), nil, cookie)
	if resp.StatusCode != 200 || config()["rules"] != nil {
		t.Fatalf("delete: %d rules %v", resp.StatusCode, config())
	}
}
