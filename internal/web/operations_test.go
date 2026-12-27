package web_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"vps-node/internal/repo"
)

func TestSubscriptionAccessCountsAndRedacts(t *testing.T) {
	e := newTestEnv(t)
	user := e.seedUser(t, "subscriber")
	node := seedSubscriptionNode(t, e, user, "access")
	link := createSubscriptionLink(t, e, user)
	cookie := e.login(t)
	access := "/api/users/" + formatID(user) + "/subscription/access"
	if resp, _ := e.do(t, "GET", access, nil, nil); resp.StatusCode != 401 {
		t.Fatalf("access log accessible without admin: %d", resp.StatusCode)
	}
	for _, flag := range []string{"general", "clash-meta", "sing-box"} {
		resp, _ := fetchSubscription(t, e, link, flag, "")
		if resp.StatusCode != 200 {
			t.Fatalf("%s failed: %d", flag, resp.StatusCode)
		}
		fetchSubscription(t, e, link, flag, "")
		fetchSubscription(t, e, link, flag, resp.Header.Get("ETag"))
	}
	e.doWithHeader(t, "HEAD", link, nil, "User-Agent", "Shadowrocket/1 private-credential")
	if err := e.repo.SetUserStatus(t.Context(), user, "disabled"); err != nil {
		t.Fatal(err)
	}
	e.do(t, "GET", link, nil, nil)
	resp, body := e.do(t, "GET", access, nil, cookie)
	if resp.StatusCode != 200 || strings.Contains(body, "private-credential") || strings.Contains(body, "127.0.0.1") || strings.Contains(body, link) {
		t.Fatal(body)
	}
	var page struct {
		Total int
		Items []struct {
			Status, Nodes          int
			Method, Client, Subnet string
		}
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 11 || len(page.Items) != 11 || page.Items[0].Status != 403 || page.Items[1].Client != "Shadowrocket" || page.Items[1].Method != "HEAD" {
		t.Fatal(body)
	}
	for i, item := range page.Items[2:] {
		if item.Subnet != "127.0.0.0/24" || i%3 == 0 && (item.Status != 304 || item.Nodes != 0) || i%3 != 0 && (item.Status != 200 || item.Nodes != 1) {
			t.Fatalf("node %d access page %s", node, body)
		}
	}
}

func TestPreviewConsidersEffectiveGrantsAndRollsBack(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := t.Context()
	server := e.seedServer(t, "preview")
	node := e.seedNode(t, server, "original", 443)
	user := e.seedUser(t, "group-only")
	other := e.seedUser(t, "custom")
	group, err := e.repo.CreateGroup(ctx, repo.GroupParams{Name: "shared", NodeIDs: []int64{node}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.repo.SetGroupUsersAndBump(ctx, group, []int64{user, other}); err != nil {
		t.Fatal(err)
	}
	custom, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "extra", SourceType: "links", ContentEnc: []byte("test")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.Exec("INSERT INTO user_custom_nodes(user_id,custom_node_id,created_at) VALUES(?,?,1)", other, custom); err != nil {
		t.Fatal(err)
	}
	before := e.revision(t, server)
	for _, tc := range []struct {
		scope, action string
		ids           []int64
	}{
		{"nodes", "disabled", []int64{node, node}}, {"nodes", "delete", []int64{node}}, {"users", "group", []int64{user, other}},
	} {
		resp, body := e.do(t, "POST", "/api/"+tc.scope+"/batch-preview", map[string]any{"ids": tc.ids, "action": tc.action}, cookie)
		var page struct{ Impact repo.BatchImpact }
		if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &page) != nil {
			t.Fatal(body)
		}
		b := page.Impact
		if len(b.Servers) != 1 || len(b.Nodes) != 1 || len(b.Users) != 2 || len(b.Groups) != 1 || len(b.Lost) != 1 || b.Lost[0] != "user-group-only" {
			t.Fatal(body)
		}
	}
	granted, err := e.repo.ListSubscriptionNodes(ctx, user)
	if err != nil || len(granted) != 1 || e.revision(t, server) != before {
		t.Fatalf("preview affected grants: %v %v", granted, err)
	}
	copyID, err := e.repo.CreateNode(ctx, repo.NewNode{ServerID: server, Address: "copy.example.com", Name: "copy", Protocol: repo.ProtocolVLESS, Port: 443, Status: "disabled"})
	if err != nil {
		t.Fatal(err)
	}
	impact, err := e.repo.BatchPreview(ctx, true, []int64{copyID}, "active", nil)
	if err != nil || len(impact.Skipped) != 1 || len(impact.Nodes) != 0 {
		t.Fatalf("conflict: %+v %v", impact, err)
	}
}

func TestHealthSettingsAndManualQueue(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	node := e.seedNode(t, e.seedServer(t, "health"), "tcp", 443)
	url := "/api/nodes/" + formatID(node) + "/health"
	config := map[string]any{"interval_minutes": 0, "auto_hide": true, "fail_after": 3, "recover_after": 2}
	if resp, _ := e.do(t, "PUT", url, config, cookie); resp.StatusCode < 400 {
		t.Fatal("accepted auto hide without periodic recovery")
	}
	config["interval_minutes"] = 5
	for _, method := range []string{"PUT", "POST", "GET"} {
		var payload any
		if method == "PUT" {
			payload = config
		}
		resp, body := e.do(t, method, url, payload, cookie)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"due":1`) || !strings.Contains(body, `"auto_hide":true`) {
			t.Fatal(method, body)
		}
	}
	resp, body := e.do(t, "GET", "/api/nodes", nil, cookie)
	if resp.StatusCode != 200 || !strings.Contains(body, `"health":{`) {
		t.Fatal(body)
	}
}
