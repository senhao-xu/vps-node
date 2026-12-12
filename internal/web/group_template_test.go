package web_test

import (
	"fmt"
	"net/http"
	"testing"
)

// Group CRUD echoes the traffic template; user create/update honor
// traffic_source semantics.
func TestGroupTrafficTemplateEndpoints(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "POST", "/api/groups", map[string]any{
		"name": "tpl", "transfer_enable": 1099511627776,
		"traffic_reset_mode": "monthly_calendar", "speed_limit": 20, "device_limit": 2,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group: %d %s", resp.StatusCode, body)
	}
	g := jsonMap(t, body)
	if g["transfer_enable"].(float64) != 1099511627776 || g["traffic_reset_mode"].(string) != "monthly_calendar" ||
		g["speed_limit"].(float64) != 20 || g["device_limit"].(float64) != 2 {
		t.Fatalf("template echo: %s", body)
	}
	groupID := int64(g["id"].(float64))

	resp, body = e.do(t, "POST", "/api/groups", map[string]any{
		"name": "bad-mode", "traffic_reset_mode": "weekly",
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid reset mode must 422: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/groups", map[string]any{
		"name": "bad-quota", "transfer_enable": -1,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("negative quota must 422: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/groups/%d", groupID), map[string]any{
		"name": "tpl", "node_ids": []any{}, "custom_node_ids": []any{},
		"transfer_enable": 100, "traffic_reset_mode": "none", "speed_limit": 0, "device_limit": 0,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update group: %d %s", resp.StatusCode, body)
	}
	if jsonMap(t, body)["transfer_enable"].(float64) != 100 {
		t.Fatalf("template update echo: %s", body)
	}

	// Create with source=group materializes the template.
	userID := e.seedUser(t, "tpl-user")
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID)+"/groups", map[string]any{"group_ids": []int64{groupID}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join group: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID), map[string]any{"traffic_source": "group"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch to group source: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["traffic_source"].(string) != "group" || m["transfer_enable"].(float64) != 100 {
		t.Fatalf("materialized user: %s", body)
	}
	if m["next_reset_at"] != nil {
		t.Fatalf("none mode must clear next_reset_at: %s", body)
	}

	// source=group combined with explicit fields → 422.
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID), map[string]any{
		"traffic_source": "group", "transfer_enable": 5,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("group source + explicit quota must 422: %d %s", resp.StatusCode, body)
	}

	// Editing the quota detaches the user from the template.
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID), map[string]any{"transfer_enable": 777}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("quota edit: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["traffic_source"].(string) != "custom" || m["transfer_enable"].(float64) != 777 {
		t.Fatalf("quota edit must detach: %s", body)
	}

	// source=group without a group → 422.
	other := e.seedUser(t, "tpl-user-nogroup")
	resp, body = e.do(t, "PUT", "/api/users/"+formatID(other), map[string]any{"traffic_source": "group"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("group source without membership must 422: %d %s", resp.StatusCode, body)
	}

	// Create with source=group and explicit fields → 422.
	resp, body = e.do(t, "POST", "/api/users", map[string]any{
		"username": "tpl-conflict", "traffic_source": "group", "group_ids": []int64{groupID}, "transfer_enable": 5,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("create with group source + quota must 422: %d %s", resp.StatusCode, body)
	}

	// Create with source=group materializes on the spot.
	resp, body = e.do(t, "POST", "/api/users", map[string]any{
		"username": "tpl-created", "traffic_source": "group", "group_ids": []int64{groupID},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create with group source: %d %s", resp.StatusCode, body)
	}
	m = jsonMap(t, body)
	if m["traffic_source"].(string) != "group" || m["transfer_enable"].(float64) != 100 {
		t.Fatalf("created user must materialize: %s", body)
	}
}
