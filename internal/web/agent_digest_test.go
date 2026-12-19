package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"vps-node/internal/web"
)

const (
	panelDigest = "1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest = "2222222222222222222222222222222222222222222222222222222222222222"
)

func serverAgentUpdate(t *testing.T, panel *testEnv, cookie *http.Cookie, serverID int64) map[string]any {
	t.Helper()
	update, _ := serverDetail(t, panel, cookie, serverID)["agent_update"].(map[string]any)
	return update
}

func assertOutdated(t *testing.T, panel *testEnv, cookie *http.Cookie, serverID int64, want bool) {
	t.Helper()
	if detail := serverDetail(t, panel, cookie, serverID); detail["agent_outdated"] != want {
		t.Fatalf("server %d: agent_outdated=%v, want %v (%v)", serverID, detail["agent_outdated"], want, detail)
	}
}

func assertEligible(t *testing.T, panel *testEnv, cookie *http.Cookie, serverID int64, want bool) {
	t.Helper()
	if update := serverAgentUpdate(t, panel, cookie, serverID); update["eligible"] != want {
		t.Fatalf("server %d: eligible=%v, want %v (%v)", serverID, update["eligible"], want, update)
	}
}

// listOutdated reads agent_outdated per server id from GET /api/servers.
func listOutdated(t *testing.T, panel *testEnv, cookie *http.Cookie) map[int64]bool {
	t.Helper()
	response, body := panel.do(t, "GET", "/api/servers?page_size=100", nil, cookie)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list servers: %d %s", response.StatusCode, body)
	}
	var page struct {
		Items []struct {
			ID            int64 `json:"id"`
			AgentOutdated bool  `json:"agent_outdated"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	out := make(map[int64]bool, len(page.Items))
	for _, item := range page.Items {
		out[item.ID] = item.AgentOutdated
	}
	return out
}

func TestAgentCodeDigestDecidesOutdatedAndUpdates(t *testing.T) {
	panel, cookie := newAgentBuildPanel(t, panelDigest)
	newAgent := func(name string) (int64, string) {
		id := panel.seedServer(t, name)
		return id, panel.agentKey(t, cookie, id)
	}
	fresh, _ := newAgent("no heartbeat yet")
	sameCode, sameKey := newAgent("same code, other build")
	otherCode, otherKey := newAgent("other code")

	// Nothing is known before the first heartbeat of this panel process.
	assertOutdated(t, panel, cookie, fresh, false)

	status, response := heartbeatResponse(t, panel, sameKey, map[string]any{
		"version": "agent-image-build", "digest": panelDigest, "update_arch": "amd64",
	})
	if status != http.StatusOK || response["expected_agent_digest"] != panelDigest {
		t.Fatalf("heartbeat must announce the panel's Agent code digest: %d %v", status, response)
	}
	assertOutdated(t, panel, cookie, sameCode, false)
	assertEligible(t, panel, cookie, sameCode, false)
	if detail := serverDetail(t, panel, cookie, sameCode); detail["agent_version"] != "agent-image-build" || detail["panel_version"] != updateVersion {
		t.Fatalf("version strings must be reported unchanged: %v", detail)
	}
	if reason := serverAgentUpdate(t, panel, cookie, sameCode)["reason"]; reason != "Agent 代码已与面板一致" {
		t.Fatalf("unexpected reason for an Agent with the panel's code: %v", reason)
	}
	if response, body := panel.do(t, "POST", updateRoute, updateRequest(sameCode), cookie); response.StatusCode != 409 {
		t.Fatalf("an Agent with the panel's code must not be updated: %d %s", response.StatusCode, body)
	}

	// Other Agent code, Agents without a digest and malformed digests all
	// still need the panel's Agent.
	stale := map[int64]map[string]any{}
	for name, fields := range map[string]map[string]any{
		"agent without digest": {"version": "v1.0.0"},
		"malformed digest":     {"version": "v1.0.0", "digest": "not-a-digest"},
	} {
		id, key := newAgent(name)
		updateHeartbeat(t, panel, key, fields)
		assertOutdated(t, panel, cookie, id, true)
		assertEligible(t, panel, cookie, id, true)
		stale[id] = fields
	}
	updateHeartbeat(t, panel, otherKey, map[string]any{"version": "v1.0.0", "digest": otherDigest})
	assertOutdated(t, panel, cookie, otherCode, true)
	assertEligible(t, panel, cookie, otherCode, true)

	// The updated Agent may keep any version string: the panel's Agent code
	// digest is what makes it current.
	if response, _ := panel.do(t, "POST", updateRoute, updateRequest(otherCode), cookie); response.StatusCode != http.StatusAccepted {
		t.Fatalf("queue: %d", response.StatusCode)
	}
	command := updateHeartbeat(t, panel, otherKey, map[string]any{"version": "v1.0.0", "digest": otherDigest})
	identifier, _ := command["task_id"].(string)
	if identifier == "" {
		t.Fatalf("no update command delivered: %v", command)
	}
	for _, state := range []string{"restarting", "success"} {
		updateHeartbeat(t, panel, otherKey, map[string]any{
			"version": updateVersion, "digest": panelDigest,
			"update_status": map[string]string{"task_id": identifier, "state": state},
		})
		if got := serverAgentUpdate(t, panel, cookie, otherCode)["state"]; got != state {
			t.Fatalf("update must report %s, got %v", state, got)
		}
	}
	assertOutdated(t, panel, cookie, otherCode, false)
	assertOutdated(t, panel, cookie, otherCode, false)
	assertEligible(t, panel, cookie, otherCode, false)

	listed := listOutdated(t, panel, cookie)
	for id, want := range map[int64]bool{fresh: false, sameCode: false, otherCode: false} {
		if got, ok := listed[id]; !ok || got != want {
			t.Fatalf("server %d: list agent_outdated=%v (present %v), want %v", id, got, ok, want)
		}
	}
	for id := range stale {
		if !listed[id] {
			t.Fatalf("server %d: list must still report the outdated Agent: %v", id, listed)
		}
	}
}

// A panel build without a digest cannot trust digests: it compares versions.
func TestAgentCodeDigestNeedsAPanelDigest(t *testing.T) {
	panel, cookie := newUpdatePanel(t)
	current := panel.seedServer(t, "digest ignored, version equal")
	drifted := panel.seedServer(t, "matching digest is not trusted")
	updateHeartbeat(t, panel, panel.agentKey(t, cookie, current), map[string]any{"version": updateVersion, "digest": otherDigest})
	updateHeartbeat(t, panel, panel.agentKey(t, cookie, drifted), map[string]any{"version": "v1.0.0", "digest": panelDigest})
	assertOutdated(t, panel, cookie, current, false)
	assertEligible(t, panel, cookie, current, false)
	assertOutdated(t, panel, cookie, drifted, true)
	assertEligible(t, panel, cookie, drifted, true)
}

func TestAgentCodeDigestNeverOutdatedOnUnknownPanelBuilds(t *testing.T) {
	for _, version := range []string{"", "dev"} {
		panel := newTestEnvWithOptions(t, func(options *web.Options) {
			options.PanelVersion = version
			options.AgentDigest = panelDigest
		})
		cookie := panel.login(t)
		id := panel.seedServer(t, "other code")
		_, response := heartbeatResponse(t, panel, panel.agentKey(t, cookie, id), map[string]any{"version": "v1.0.0", "digest": otherDigest})
		if fmt.Sprint(response["expected_agent_digest"]) != panelDigest {
			t.Fatalf("the digest is still announced: %v", response)
		}
		assertOutdated(t, panel, cookie, id, false)
	}
}
