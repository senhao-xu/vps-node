package web_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func idsOf(t *testing.T, v any) []int64 {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %#v", v)
	}
	out := make([]int64, 0, len(raw))
	for _, x := range raw {
		out = append(out, int64(x.(float64)))
	}
	return out
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func eligibleIDs(t *testing.T, e *testEnv, serverID int64) []int64 {
	t.Helper()
	users, err := e.repo.ListEligibleUsersByServer(context.Background(), serverID, time.Now())
	if err != nil {
		t.Fatalf("eligible users: %v", err)
	}
	ids := []int64{}
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	return ids
}

func TestGroupCRUDAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)

	resp, body := e.do(t, "POST", "/api/groups", map[string]any{"name": "  vip  ", "description": "d", "node_ids": []int64{nodeID, nodeID}, "custom_node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	g := jsonMap(t, body)
	if g["name"] != "vip" || !sameIDs(idsOf(t, g["node_ids"]), []int64{nodeID}) || g["user_count"].(float64) != 0 {
		t.Fatalf("unexpected group: %s", body)
	}
	groupID := int64(g["id"].(float64))

	resp, body = e.do(t, "POST", "/api/groups", map[string]any{"name": "vip", "node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{"name": " "}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty name: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{"name": "x", "node_ids": []int64{9999}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown node: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{"name": "x", "custom_node_ids": []int64{9999}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown custom node: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{"name": "vip2", "node_ids": []int64{}, "custom_node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	if g := jsonMap(t, body); g["name"] != "vip2" || len(idsOf(t, g["node_ids"])) != 0 {
		t.Fatalf("update result: %s", body)
	}

	// Full update contract: both grant fields must be present; an omitted
	// field must not silently clear the group's grants (400 invalid_request).
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{"name": "vip2", "custom_node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("update without node_ids: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{"name": "vip2", "node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("update without custom_node_ids: %d %s", resp.StatusCode, body)
	}
	if g, err := e.repo.GetGroup(context.Background(), groupID); err != nil || len(g.NodeIDs) != 0 || len(g.CustomNodeIDs) != 0 {
		t.Fatalf("failed updates must not mutate grants: %+v %v", g, err)
	}

	// Missing user must win over unknown group validation on the user-side PUT.
	resp, body = e.do(t, "PUT", "/api/users/424242/groups", map[string]any{"group_ids": []int64{9999}}, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("groups of unknown user: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", "/api/groups", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	if items := jsonMap(t, body)["items"].([]any); len(items) != 1 {
		t.Fatalf("list items: %s", body)
	}

	resp, _ = e.do(t, "DELETE", fmt.Sprintf("/api/groups/%d", groupID), nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "GET", fmt.Sprintf("/api/groups/%d", groupID), nil, cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("members of deleted group: %d", resp.StatusCode)
	}
}

// A user granted only through a group must reach the agent config,
// subscription and telemetry paths, and every grant change must bump the
// owning server's revision.
func TestGroupGrantsReachRuntimeAndBumpRevision(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	s1 := e.seedServer(t, "s1")
	s2 := e.seedServer(t, "s2")
	n1 := e.seedNode(t, s1, "n1", 443)
	n2 := e.seedNode(t, s2, "n2", 443)
	u1 := e.seedUser(t, "u1")
	u2 := e.seedUser(t, "u2")

	resp, body := e.do(t, "POST", "/api/groups", map[string]any{"name": "g", "node_ids": []int64{n1}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))
	if got := eligibleIDs(t, e, s1); len(got) != 0 {
		t.Fatalf("no members yet, eligible = %v", got)
	}

	// Membership via group side.
	rev1 := e.revision(t, s1)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{u1}}, cookie)
	if resp.StatusCode != http.StatusOK || !sameIDs(idsOf(t, jsonMap(t, body)["user_ids"]), []int64{u1}) {
		t.Fatalf("set members: %d %s", resp.StatusCode, body)
	}
	if e.revision(t, s1) <= rev1 {
		t.Fatal("membership change must bump server revision")
	}
	if got := eligibleIDs(t, e, s1); !sameIDs(got, []int64{u1}) {
		t.Fatalf("eligible after join = %v", got)
	}
	pairs, err := e.repo.ListUserNodePairsByServer(ctx, s1)
	if err != nil || len(pairs) != 1 || pairs[0].UserID != u1 || pairs[0].NodeID != n1 {
		t.Fatalf("telemetry pairs = %v, %v", pairs, err)
	}
	subNodes, err := e.repo.ListSubscriptionNodes(ctx, u1)
	if err != nil || len(subNodes) != 1 || subNodes[0].ID != n1 {
		t.Fatalf("subscription nodes = %v, %v", subNodes, err)
	}

	// Unchanged membership PUT must not bump.
	rev1 = e.revision(t, s1)
	e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{u1}}, cookie)
	if e.revision(t, s1) != rev1 {
		t.Fatal("no-op membership PUT must not bump")
	}

	// Adding a node to the group bumps the new node's server and grants it.
	rev2 := e.revision(t, s2)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{"name": "g", "node_ids": []int64{n1, n2}, "custom_node_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	if e.revision(t, s2) <= rev2 {
		t.Fatal("adding node to group with members must bump its server")
	}
	if got := eligibleIDs(t, e, s2); !sameIDs(got, []int64{u1}) {
		t.Fatalf("eligible s2 = %v", got)
	}

	// Inherited markers + effective counts on admin endpoints.
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/nodes", u1), nil, cookie)
	m := jsonMap(t, body)
	if resp.StatusCode != http.StatusOK || len(idsOf(t, m["node_ids"])) != 0 || !sameIDs(idsOf(t, m["group_node_ids"]), []int64{n1, n2}) {
		t.Fatalf("user nodes: %s", body)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d", u1), nil, cookie)
	m = jsonMap(t, body)
	if m["node_count"].(float64) != 2 || !sameIDs(idsOf(t, m["group_ids"]), []int64{groupID}) {
		t.Fatalf("user detail: %s", body)
	}
	resp, body = e.do(t, "GET", fmt.Sprintf("/api/nodes/%d/users", n1), nil, cookie)
	m = jsonMap(t, body)
	if len(idsOf(t, m["user_ids"])) != 0 || !sameIDs(idsOf(t, m["group_user_ids"]), []int64{u1}) {
		t.Fatalf("node users: %s", body)
	}

	// Direct grant layer remains independent: direct n1 for u2.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/nodes", u2), map[string]any{"node_ids": []int64{n1}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("direct grant: %d %s", resp.StatusCode, body)
	}
	if got := eligibleIDs(t, e, s1); !sameIDs(got, []int64{u1, u2}) {
		t.Fatalf("eligible s1 with direct+group = %v", got)
	}

	// Membership via user side: remove u1 from all groups -> revoked + bumped.
	rev1, rev2 = e.revision(t, s1), e.revision(t, s2)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/groups", u1), map[string]any{"group_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user groups: %d %s", resp.StatusCode, body)
	}
	if e.revision(t, s1) <= rev1 || e.revision(t, s2) <= rev2 {
		t.Fatal("leaving a group must bump all previously reachable servers")
	}
	if got := eligibleIDs(t, e, s2); len(got) != 0 {
		t.Fatalf("eligible s2 after leave = %v", got)
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/users/%d/groups", u1), map[string]any{"group_ids": []int64{424242}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown group: %d %s", resp.StatusCode, body)
	}

	// Rejoin, then delete the group: revoked + bumped, direct grant of u2 kept.
	e.do(t, "PUT", fmt.Sprintf("/api/users/%d/groups", u1), map[string]any{"group_ids": []int64{groupID}}, cookie)
	rev2 = e.revision(t, s2)
	resp, _ = e.do(t, "DELETE", fmt.Sprintf("/api/groups/%d", groupID), nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if e.revision(t, s2) <= rev2 {
		t.Fatal("deleting a group with members must bump its servers")
	}
	if got := eligibleIDs(t, e, s1); !sameIDs(got, []int64{u2}) {
		t.Fatalf("eligible s1 after group delete = %v", got)
	}
}

func TestUserCreateWithGroups(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	s1 := e.seedServer(t, "s1")
	n1 := e.seedNode(t, s1, "n1", 443)
	resp, body := e.do(t, "POST", "/api/groups", map[string]any{"name": "g", "node_ids": []int64{n1}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))

	rev := e.revision(t, s1)
	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "alice", "group_ids": []int64{groupID}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if !sameIDs(idsOf(t, m["group_ids"]), []int64{groupID}) || m["node_count"].(float64) != 1 {
		t.Fatalf("created user: %s", body)
	}
	if e.revision(t, s1) <= rev {
		t.Fatal("creating a user in a group must bump the group's servers")
	}

	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "bob", "group_ids": []int64{999}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown group on create: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", "/api/users", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	for _, it := range jsonMap(t, body)["items"].([]any) {
		u := it.(map[string]any)
		if u["username"] == "alice" && !sameIDs(idsOf(t, u["group_ids"]), []int64{groupID}) {
			t.Fatalf("list group_ids: %v", u)
		}
	}
}

// A group-granted custom source exposes all entries even when the user also
// has a direct entry whitelist for that source.
func TestGroupCustomNodeOverridesDirectWhitelist(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	u1 := e.seedUser(t, "u1")
	c1, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c1", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{1}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	c2, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c2", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{2}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	key := fmt.Sprintf("%064x", 1)
	if err := e.repo.SetUserCustomNodesAndEntries(ctx, u1, []int64{c1}, map[int64][]string{c1: {key}}); err != nil {
		t.Fatalf("direct grant: %v", err)
	}
	wl, err := e.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, u1)
	if err != nil || len(wl[c1]) != 1 {
		t.Fatalf("direct whitelist must apply before group grant: %v %v", wl, err)
	}

	resp, body := e.do(t, "POST", "/api/groups", map[string]any{"name": "g", "custom_node_ids": []int64{c1, c2}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))
	e.do(t, "PUT", fmt.Sprintf("/api/users/%d/groups", u1), map[string]any{"group_ids": []int64{groupID}}, cookie)

	wl, err = e.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, u1)
	if err != nil || len(wl) != 0 {
		t.Fatalf("group grant must lift whitelist: %v %v", wl, err)
	}
	active, err := e.repo.ListActiveCustomNodesByUser(ctx, u1)
	if err != nil || len(active) != 2 {
		t.Fatalf("effective custom nodes = %v %v", active, err)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/users/%d/custom-nodes", u1), nil, cookie)
	m := jsonMap(t, body)
	if resp.StatusCode != http.StatusOK || !sameIDs(idsOf(t, m["custom_node_ids"]), []int64{c1}) || !sameIDs(idsOf(t, m["group_custom_node_ids"]), []int64{c1, c2}) {
		t.Fatalf("user custom nodes: %s", body)
	}
}

func TestGroupAgentConfigAndAuthBoundary(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	s1 := e.seedServer(t, "s1")
	agentKey := e.agentKey(t, cookie, s1)

	// Unauthenticated and agent credentials must be rejected on group endpoints.
	if resp, _ := e.do(t, "GET", "/api/groups", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/groups: %d", resp.StatusCode)
	}
	if resp, _ := e.doAgent(t, "GET", "/api/groups", nil, agentKey); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("agent key on /api/groups: %d", resp.StatusCode)
	}

	// Create a valid VLESS Reality node via API so sing-box config renders cleanly.
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": s1,
		"name":      "hk-vless",
		"address":   "hk.example.com",
		"protocol":  "vless",
		"port":      443,
		"settings": map[string]any{
			"private_key": testRealityPrivateKey(t),
			"reality_settings": map[string]any{
				"server_name": "www.example.com",
				"short_id":    "01020304",
			},
		},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create node: %d %s", resp.StatusCode, body)
	}
	n1 := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/groups", map[string]any{"name": "vip", "node_ids": []int64{n1}}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))

	u1 := e.seedUser(t, "11111111-1111-4111-8111-111111111111")
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{u1}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign member: %d %s", resp.StatusCode, body)
	}
	// GET/PUT /api/groups/:id/users must also return the full users list with group_ids.
	m := jsonMap(t, body)
	usersList, ok := m["users"].([]any)
	if !ok || len(usersList) != 1 || !sameIDs(idsOf(t, usersList[0].(map[string]any)["group_ids"]), []int64{groupID}) {
		t.Fatalf("group users payload missing hydrated users: %s", body)
	}

	// Agent config must contain u1 on n1 even though user_nodes is empty.
	resp, body = e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config: %d %s", resp.StatusCode, body)
	}
	cfg := jsonMap(t, body)
	rev := int64(cfg["revision"].(float64))
	inbounds := cfg["config"].(map[string]any)["singbox"].(map[string]any)["inbounds"].([]any)
	if len(inbounds) != 1 {
		t.Fatalf("expected 1 inbound, got %d", len(inbounds))
	}
	if got := len(inbounds[0].(map[string]any)["users"].([]any)); got != 1 {
		t.Fatalf("expected 1 group-authorized user in inbound, got %d", got)
	}

	// Removing u1 from the group bumps revision and empties inbound users.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove member: %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", fmt.Sprintf("/api/agent/config?version=%d", rev), nil, agentKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent config after revoke: %d %s", resp.StatusCode, body)
	}
	cfg = jsonMap(t, body)
	if cfg["status"] != "updated" {
		t.Fatalf("expected updated config after group revocation, got %s", body)
	}
	inbounds = cfg["config"].(map[string]any)["singbox"].(map[string]any)["inbounds"].([]any)
	if usersRaw, exists := inbounds[0].(map[string]any)["users"]; exists && usersRaw != nil {
		if got := len(usersRaw.([]any)); got != 0 {
			t.Fatalf("expected 0 users after group revocation, got %d", got)
		}
	}
}
