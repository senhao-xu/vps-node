package web_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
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

// Group create/update echo the per-source entry whitelists, an omitted
// custom_node_entries field clears them (full-replace contract), entry-only
// changes never bump a server revision, and invalid payloads get 422.
func TestGroupCustomNodeEntriesEchoAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	s1 := e.seedServer(t, "s1")
	n1 := e.seedNode(t, s1, "n1", 443)
	u1 := e.seedUser(t, "u-entries")
	c1, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c1", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{1}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	keyA := fmt.Sprintf("%064x", 1)
	keyB := fmt.Sprintf("%064x", 2)

	entryPayload := func(keys ...string) []any {
		return []any{map[string]any{"custom_node_id": c1, "entry_keys": keys}}
	}

	resp, body := e.do(t, "POST", "/api/groups", map[string]any{
		"name": "g", "node_ids": []int64{n1}, "custom_node_ids": []int64{c1},
		"custom_node_entries": entryPayload(keyA),
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))
	entries := jsonMap(t, body)["custom_node_entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("create echo: %s", body)
	}
	first := entries[0].(map[string]any)
	if int64(first["custom_node_id"].(float64)) != c1 {
		t.Fatalf("create echo source: %s", body)
	}
	keys := asStrings(t, first["entry_keys"])
	if len(keys) != 1 || keys[0] != keyA {
		t.Fatalf("create echo keys: %s", body)
	}

	// Membership join bumps, then an entry-only update must not bump again.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d/users", groupID), map[string]any{"user_ids": []int64{u1}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join: %d %s", resp.StatusCode, body)
	}
	rev := e.revision(t, s1)
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{
		"name": "g", "node_ids": []int64{n1}, "custom_node_ids": []int64{c1},
		"custom_node_entries": entryPayload(keyB),
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	if e.revision(t, s1) != rev {
		t.Fatal("entry-only group update must not bump the server revision")
	}
	if got, err := e.repo.GetGroup(ctx, groupID); err != nil || len(got.CustomNodeEntries[c1]) != 1 || got.CustomNodeEntries[c1][0] != keyB {
		t.Fatalf("stored entries = %+v %v", got.CustomNodeEntries, err)
	}

	// Omitting custom_node_entries clears the whitelists.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{
		"name": "g", "node_ids": []int64{n1}, "custom_node_ids": []int64{c1},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update without entries: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["custom_node_entries"].([]any); len(got) != 0 {
		t.Fatalf("omitted custom_node_entries must clear whitelists: %s", body)
	}
	if got, err := e.repo.GetGroup(ctx, groupID); err != nil || len(got.CustomNodeEntries) != 0 {
		t.Fatalf("cleared entries = %+v %v", got.CustomNodeEntries, err)
	}

	// Validation: a whitelist for a source outside custom_node_ids.
	for name, payload := range map[string]map[string]any{
		"create ungranted source": {
			"name": "g-bad", "custom_node_ids": []int64{},
			"custom_node_entries": entryPayload(keyA),
		},
		"create other source": {
			"name": "g-bad2", "custom_node_ids": []int64{c1},
			"custom_node_entries": []any{map[string]any{"custom_node_id": c1 + 100, "entry_keys": []string{keyA}}},
		},
		"create short key": {
			"name": "g-bad3", "custom_node_ids": []int64{c1},
			"custom_node_entries": entryPayload("abc"),
		},
		"create uppercase key": {
			"name": "g-bad4", "custom_node_ids": []int64{c1},
			"custom_node_entries": entryPayload(strings.ToUpper(fmt.Sprintf("%064x", 0xabcdef))),
		},
	} {
		resp, body = e.do(t, "POST", "/api/groups", payload, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{
		"name": "g", "node_ids": []int64{n1}, "custom_node_ids": []int64{},
		"custom_node_entries": entryPayload(keyA),
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("update ungranted source: %d %s", resp.StatusCode, body)
	}
	if got, err := e.repo.GetGroup(ctx, groupID); err != nil || len(got.CustomNodeEntries) != 0 || len(got.NodeIDs) != 1 {
		t.Fatalf("failed update must not mutate grants: %+v %v", got.CustomNodeEntries, err)
	}
}

func asStrings(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %#v", v)
	}
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		out = append(out, x.(string))
	}
	return out
}

// Effective entry-whitelist semantics:
//   - group whitelist overrides the direct whitelist of the same source
//   - two restricting groups union (never intersect)
//   - one unrestricted group wins over restricting ones
//   - direct-only sources keep their direct whitelist
func TestGroupCustomNodeEntryScopeMatrix(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	u1 := e.seedUser(t, "u-matrix")
	u2 := e.seedUser(t, "u-direct-only")

	c1, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c1", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{1}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	c2, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c2", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{2}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	c3, err := e.repo.CreateCustomNode(ctx, repo.NewCustomNode{Name: "c3", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte{3}})
	if err != nil {
		t.Fatalf("custom node: %v", err)
	}
	keyA := fmt.Sprintf("%064x", 1)
	keyB := fmt.Sprintf("%064x", 2)
	// keyC is only in u1's direct whitelist — never in any group whitelist —
	// so the effective scope proves the group side wins (no direct∪group).
	keyC := fmt.Sprintf("%064x", 3)

	// u1 direct: c1 restricted to {A,C}, c3 restricted to {A} (c3 direct-only).
	if err := e.repo.SetUserCustomNodesAndEntries(ctx, u1, []int64{c1, c3}, map[int64][]string{c1: {keyA, keyC}, c3: {keyA}}); err != nil {
		t.Fatalf("direct grant: %v", err)
	}
	// u2 direct: c1 restricted to {B}, no groups.
	if err := e.repo.SetUserCustomNodesAndEntries(ctx, u2, []int64{c1}, map[int64][]string{c1: {keyB}}); err != nil {
		t.Fatalf("direct grant: %v", err)
	}

	// g1: c1 restricted to {A} (union member), c2 restricted to {A,B}.
	resp, body := e.do(t, "POST", "/api/groups", map[string]any{
		"name": "g1", "custom_node_ids": []int64{c1, c2},
		"custom_node_entries": []any{
			map[string]any{"custom_node_id": c1, "entry_keys": []string{keyA}},
			map[string]any{"custom_node_id": c2, "entry_keys": []string{keyA, keyB}},
		},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create g1: %d %s", resp.StatusCode, body)
	}
	g1 := int64(jsonMap(t, body)["id"].(float64))
	// g2: c2 granted without a whitelist → unrestricted.
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{
		"name": "g2", "custom_node_ids": []int64{c2},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create g2: %d %s", resp.StatusCode, body)
	}
	g2 := int64(jsonMap(t, body)["id"].(float64))
	// g3: c1 restricted to {B} (union member).
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{
		"name": "g3", "custom_node_ids": []int64{c1},
		"custom_node_entries": []any{map[string]any{"custom_node_id": c1, "entry_keys": []string{keyB}}},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create g3: %d %s", resp.StatusCode, body)
	}
	g3 := int64(jsonMap(t, body)["id"].(float64))

	u3 := e.seedUser(t, "u-groups-only")
	// A user may belong to at most one group: a multi-group save is 422.
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(u1)+"/groups", map[string]any{"group_ids": []int64{g1, g2, g3}}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("multi-group save must be 422: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(u1)+"/groups", map[string]any{"group_ids": []int64{g1}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join group: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(u3)+"/groups", map[string]any{"group_ids": []int64{g2}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join group (u3): %d %s", resp.StatusCode, body)
	}

	// Effective render scope: c1 = {A} (the group scope wins over the direct
	// {A,C}), c2 = {A,B} (restricting whitelist), c3 direct-only {A}.
	wl, err := e.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, u1)
	if err != nil {
		t.Fatalf("effective: %v", err)
	}
	if len(wl[c1]) != 1 || wl[c1][keyA] != struct{}{} {
		t.Fatalf("c1 must follow the group whitelist: %v", wl[c1])
	}
	if _, ok := wl[c1][keyC]; ok {
		t.Fatalf("group scope must win over the direct whitelist: %v", wl[c1])
	}
	if len(wl[c2]) != 2 || wl[c2][keyA] != struct{}{} || wl[c2][keyB] != struct{}{} {
		t.Fatalf("c2 must use the group restricting whitelist: %v", wl[c2])
	}
	if len(wl[c3]) != 1 || wl[c3][keyA] != struct{}{} {
		t.Fatalf("direct-only c3 must keep its whitelist: %v", wl[c3])
	}
	if len(wl) != 3 {
		t.Fatalf("unexpected effective entries: %v", wl)
	}

	// The group scope the user custom-nodes API exposes: c1 and c2 restricted.
	scope, err := e.repo.ListGroupCustomNodeEntryScopeByUser(ctx, u1)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	if len(scope[c1]) != 1 || scope[c1][keyA] != struct{}{} {
		t.Fatalf("scope c1 = %v", scope[c1])
	}
	if len(scope[c2]) != 2 {
		t.Fatalf("scope c2 = %v", scope[c2])
	}

	resp, body = e.do(t, "GET", "/api/users/"+formatID(u1)+"/custom-nodes", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user custom nodes: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	groupEntries := m["group_custom_node_entries"].([]any)
	if len(groupEntries) != 2 {
		t.Fatalf("group_custom_node_entries echo: %s", body)
	}
	echo := groupEntries[0].(map[string]any)
	if int64(echo["custom_node_id"].(float64)) != c1 {
		t.Fatalf("group echo source: %s", body)
	}
	keys := asStrings(t, echo["entry_keys"])
	if len(keys) != 1 || keys[0] != keyA {
		t.Fatalf("group echo keys: %s", body)
	}
	directEntries := m["custom_node_entries"].([]any)
	if len(directEntries) != 2 {
		t.Fatalf("direct layer must stay untouched: %s", body)
	}
	// The direct whitelist {A,C} stays stored verbatim even though the render
	// ignores it for the group-granted c1.
	for _, raw := range directEntries {
		entry := raw.(map[string]any)
		if int64(entry["custom_node_id"].(float64)) != c1 {
			continue
		}
		directKeys := asStrings(t, entry["entry_keys"])
		if len(directKeys) != 2 || directKeys[0] != keyA || directKeys[1] != keyC {
			t.Fatalf("direct c1 whitelist must stay stored: %s", body)
		}
	}

	// Direct-only user u2 is unaffected by the group layer.
	wl2, err := e.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, u2)
	if err != nil || len(wl2[c1]) != 1 || wl2[c1][keyB] != struct{}{} {
		t.Fatalf("direct-only whitelist must be unchanged: %v %v", wl2, err)
	}

	// Groups-only user u3 (no direct grants): g2 grants c2 without a
	// whitelist, so c2 is fully allowed and absent from the effective map.
	wl3, err := e.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, u3)
	if err != nil {
		t.Fatalf("effective (u3): %v", err)
	}
	if len(wl3) != 0 {
		t.Fatalf("unrestricted group grant must leave no entry whitelist: %v %v", wl3, err)
	}
}

// A group-only user's subscription render honors the group entry whitelist.
func TestSubscriptionGroupWhitelistRender(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	cookie := e.login(t)
	user := e.seedUser(t, "group-render")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	link := extractPath(subscriptionURL(t, body))

	const linkA = "ss://aes-128-gcm:secret@a.example.com:8388#A"
	const linkC = "ss://aes-128-gcm:secret@c.example.com:8388#C"
	resp, body = e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name": "group-render-ext", "source_type": "links",
		"content": linkA + "\n" + linkC,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatal(body)
	}
	customID := int64(jsonMap(t, body)["id"].(float64))

	resp, body = e.do(t, "GET", "/api/custom-nodes/"+formatID(customID)+"/nodes", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("entries view: %d %s", resp.StatusCode, body)
	}
	keyA := ""
	for _, raw := range jsonMap(t, body)["entries"].([]any) {
		entry := raw.(map[string]any)
		if entry["name"] == "A" {
			keyA, _ = entry["key"].(string)
		}
	}
	if len(keyA) != 64 {
		t.Fatalf("entry A must carry a 64-char key: %s", body)
	}

	resp, body = e.do(t, "POST", "/api/groups", map[string]any{
		"name": "g-render", "custom_node_ids": []int64{customID},
		"custom_node_entries": []any{map[string]any{"custom_node_id": customID, "entry_keys": []string{keyA}}},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group: %d %s", resp.StatusCode, body)
	}
	groupID := int64(jsonMap(t, body)["id"].(float64))
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(user)+"/groups", map[string]any{"group_ids": []int64{groupID}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join group: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", link+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("general: %d %s", resp.StatusCode, body)
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	general := string(decoded)
	if !strings.Contains(general, linkA) || strings.Contains(general, "c.example.com") {
		t.Fatalf("group whitelist must filter the render: %s", general)
	}

	// Removing the group whitelist restores every line.
	resp, body = e.do(t, "PUT", "/api/groups/"+formatID(groupID), map[string]any{
		"name": "g-render", "node_ids": []int64{}, "custom_node_ids": []int64{customID},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear group whitelist: %d %s", resp.StatusCode, body)
	}
	clock.advance(subscriptionCacheTestTTL)
	resp, body = e.do(t, "GET", link+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("general after clear: %d %s", resp.StatusCode, body)
	}
	decoded, err = base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(string(decoded), "c.example.com") {
		t.Fatalf("no whitelist must restore every entry: %s", decoded)
	}
}
