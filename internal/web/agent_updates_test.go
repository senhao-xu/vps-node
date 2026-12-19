package web_test

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-node/internal/agentupdate"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

const (
	updateVersion = "v2.1.0"
	updateRoute   = "/api/servers/agent-updates"
	updateBody    = "\x1f\x8bcompressed-binary"
)

func newUpdatePanel(test *testing.T) (*testEnv, *http.Cookie) {
	test.Helper()
	return newAgentBuildPanel(test, "")
}

// newAgentBuildPanel is an update-capable panel whose build carries the given
// Agent code digest ("" for a build without one).
func newAgentBuildPanel(test *testing.T, agentDigest string) (*testEnv, *http.Cookie) {
	test.Helper()
	path := filepath.Join(test.TempDir(), "signed.gz")
	if err := os.WriteFile(path, []byte(updateBody), 0600); err != nil {
		test.Fatal(err)
	}
	panel := newTestEnvWithOptions(test, func(options *web.Options) {
		options.PanelVersion = updateVersion
		options.AgentDigest = agentDigest
		options.BackupDir = test.TempDir()
		options.LoadAgentBundle = func(version, arch string) (agentupdate.Manifest, string, error) {
			if arch != "amd64" {
				return agentupdate.Manifest{}, "", os.ErrNotExist
			}
			return agentupdate.Manifest{Version: version, Arch: arch, Signature: "fixture"}, path, nil
		}
	})
	return panel, panel.login(test)
}

func updateRequest(ids ...int64) map[string]any {
	return map[string]any{"ids": ids, "target_version": updateVersion}
}

func updateHeartbeat(test *testing.T, panel *testEnv, token string, fields map[string]any) map[string]any {
	test.Helper()
	if fields == nil {
		fields = map[string]any{}
	}
	fields["update_arch"] = "amd64"
	status, response := heartbeatResponse(test, panel, token, fields)
	if status != 200 {
		test.Fatalf("heartbeat %d %v", status, response)
	}
	command, _ := response["update"].(map[string]any)
	return command
}

func TestAgentUpdateSelectionAndAuthorization(test *testing.T) {
	panel, cookie := newUpdatePanel(test)
	serverID := panel.seedServer(test, "online")
	token := panel.agentKey(test, cookie, serverID)
	request := updateRequest(serverID)
	response, _ := panel.doAgent(test, "POST", updateRoute, request, token)
	if response.StatusCode != 401 {
		test.Fatal("agent authorized to queue updates")
	}
	response, _ = panel.doWithHeaders(test, "POST", updateRoute, request, cookie, map[string]string{"Origin": "https://elsewhere.test"})
	if response.StatusCode != 403 {
		test.Fatal("cross site administration permitted")
	}
	oversized := make([]int64, 501)
	for index := range oversized {
		oversized[index] = int64(index + 1)
	}
	for _, invalid := range []map[string]any{updateRequest(), updateRequest(0), updateRequest(oversized...), {"ids": []int64{serverID}}} {
		response, body := panel.do(test, "POST", updateRoute, invalid, cookie)
		if response.StatusCode != 422 || errorCode(test, body) != "validation" {
			test.Fatalf("invalid request %d %s", response.StatusCode, body)
		}
	}
	for _, name := range []string{"old agent", "missing bundle", "offline", "already current", "disabled"} {
		identifier := panel.seedServer(test, name)
		key := panel.agentKey(test, cookie, identifier)
		switch name {
		case "old agent":
			heartbeatResponse(test, panel, key, nil)
		case "missing bundle":
			heartbeatResponse(test, panel, key, map[string]any{"update_arch": "arm64"})
		case "offline":
			updateHeartbeat(test, panel, key, nil)
			if _, err := panel.db.Exec(`UPDATE servers SET last_seen_at=1 WHERE id=?`, identifier); err != nil {
				test.Fatal(err)
			}
		case "already current":
			updateHeartbeat(test, panel, key, map[string]any{"version": updateVersion})
		case "disabled":
			panel.do(test, "PUT", fmt.Sprintf("/api/servers/%d", identifier), map[string]any{"status": "disabled"}, cookie)
			updateHeartbeat(test, panel, key, nil)
		}
		response, body := panel.do(test, "POST", updateRoute, updateRequest(identifier), cookie)
		if response.StatusCode != 409 || errorCode(test, body) != "conflict" {
			test.Fatalf("accepted %s %d %s", name, response.StatusCode, body)
		}
	}
	if updateHeartbeat(test, panel, token, nil) != nil {
		test.Fatal("unsolicited command")
	}
	request["target_version"] = "wrong"
	response, _ = panel.do(test, "POST", updateRoute, request, cookie)
	if response.StatusCode != 409 {
		test.Fatal("stale target accepted")
	}
	response, body := panel.do(test, "POST", updateRoute, updateRequest(serverID, serverID, 9999), cookie)
	if response.StatusCode != 202 || jsonMap(test, body)["queued"] != float64(1) || jsonMap(test, body)["skipped"] != float64(1) {
		test.Fatalf("unexpected queue: %d %s", response.StatusCode, body)
	}
	response, _ = panel.do(test, "POST", updateRoute, updateRequest(serverID), cookie)
	if response.StatusCode != 409 {
		test.Fatal("duplicate task accepted")
	}
}

func TestAgentUpdateDownloadAndConfirm(test *testing.T) {
	panel, cookie := newUpdatePanel(test)
	serverID := panel.seedServer(test, "server")
	token := panel.agentKey(test, cookie, serverID)
	other := panel.agentKey(test, cookie, panel.seedServer(test, "other"))
	updateHeartbeat(test, panel, token, nil)
	updateHeartbeat(test, panel, other, nil)
	status := func() map[string]any {
		return serverDetail(test, panel, cookie, serverID)["agent_update"].(map[string]any)
	}
	if status()["eligible"] != true {
		test.Fatal("online capable agent should be eligible")
	}
	panel.do(test, "POST", updateRoute, updateRequest(serverID), cookie)
	command := updateHeartbeat(test, panel, token, nil)
	identifier := command["task_id"].(string)
	if _, err := hex.DecodeString(identifier); len(identifier) != 32 || err != nil || command["manifest"].(map[string]any)["signature"] != "fixture" {
		test.Fatalf("invalid command %v", command)
	}
	if command := updateHeartbeat(test, panel, token, nil); command["task_id"] != identifier {
		test.Fatalf("lost heartbeat response must redeliver same task: %v", command)
	}
	path := "/api/agent/update/" + identifier
	response, _ := panel.do(test, "GET", path, nil, cookie)
	if response.StatusCode != 401 {
		test.Fatal("admin downloaded agent-only payload")
	}
	response, _ = panel.doAgent(test, "GET", path, nil, other)
	if response.StatusCode != 404 {
		test.Fatal("cross-server download allowed")
	}
	response, _ = panel.doAgent(test, "HEAD", path, nil, token)
	if response.StatusCode != 405 {
		test.Fatalf("HEAD download should return 405, got %d", response.StatusCode)
	}
	if status()["state"] != "queued" {
		test.Fatalf("HEAD mutated task state to %v", status()["state"])
	}
	response, body := panel.doAgent(test, "GET", path, nil, token)
	if response.StatusCode != 200 || body != updateBody || response.Header.Get("Content-Encoding") != "" || response.Header.Get("Content-Type") != "application/gzip" {
		test.Fatalf("bad payload %d", response.StatusCode)
	}
	if status()["state"] != "restarting" || updateHeartbeat(test, panel, token, nil) != nil {
		test.Fatal("task restarted after download")
	}
	for _, fields := range []map[string]any{
		{"version": updateVersion, "update_status": map[string]string{"task_id": "wrong", "state": "success"}},
		{"update_status": map[string]string{"task_id": identifier, "state": "success"}},
		{"version": updateVersion, "last_apply_error": "failed", "update_status": map[string]string{"task_id": identifier, "state": "success"}},
	} {
		updateHeartbeat(test, panel, token, fields)
		if status()["state"] != "restarting" {
			test.Fatal("invalid confirmation accepted")
		}
	}
	for _, state := range []string{"restarting", "success"} {
		updateHeartbeat(test, panel, token, map[string]any{"version": updateVersion, "update_status": map[string]string{"task_id": identifier, "state": state}})
		if status()["state"] != state || status()["eligible"] != false {
			test.Fatalf("expected %s: %v", state, status())
		}
	}
	response, _ = panel.doAgent(test, "GET", path, nil, token)
	if response.StatusCode != 404 {
		test.Fatal("terminal task still accessible")
	}
	_, body = panel.do(test, "GET", "/api/servers", nil, cookie)
	if !strings.Contains(body, `"state":"success"`) || strings.Contains(body, identifier) || strings.Contains(body, token) {
		test.Fatal("server list must expose state, not credentials or command")
	}
	if serverDetail(test, panel, cookie, serverID)["revision"] != float64(0) {
		test.Fatal("update changed config revision")
	}
	updateHeartbeat(test, panel, token, map[string]any{"update_status": map[string]string{"task_id": "wrong", "state": "rolled_back"}})
	if status()["state"] != "success" {
		test.Fatal("unrelated rollback replaced task status")
	}
	updateHeartbeat(test, panel, token, map[string]any{"update_status": map[string]string{"task_id": identifier, "state": "rolled_back"}})
	if status()["state"] != "rolled_back" || status()["eligible"] != true {
		test.Fatal("rollback after a subsequent container restart must be visible and retryable")
	}
}

type blockingResponseWriter struct {
	header  http.Header
	status  int
	entered chan struct{}
	release chan struct{}
	once    bool
}

func (w *blockingResponseWriter) Header() http.Header { return w.header }

func (w *blockingResponseWriter) WriteHeader(code int) { w.status = code }

func (w *blockingResponseWriter) Write(p []byte) (int, error) {
	if !w.once {
		w.once = true
		close(w.entered)
		<-w.release
	}
	return len(p), nil
}

func TestAgentUpdateDownloadReleasesMaintenanceLock(test *testing.T) {
	path := filepath.Join(test.TempDir(), "signed.gz")
	if err := os.WriteFile(path, []byte(updateBody), 0600); err != nil {
		test.Fatal(err)
	}
	var handlerRepo *repo.Repo
	panel := newTestEnvWithOptions(test, func(options *web.Options) {
		handlerRepo = options.Repo
		options.PanelVersion = updateVersion
		options.BackupDir = test.TempDir()
		options.LoadAgentBundle = func(version, arch string) (agentupdate.Manifest, string, error) {
			return agentupdate.Manifest{Version: version, Arch: arch, Signature: "fixture"}, path, nil
		}
	})
	cookie := panel.login(test)
	serverID := panel.seedServer(test, "stream")
	token := panel.agentKey(test, cookie, serverID)
	updateHeartbeat(test, panel, token, nil)
	panel.do(test, "POST", updateRoute, updateRequest(serverID), cookie)
	command := updateHeartbeat(test, panel, token, nil)
	downloadPath := "/api/agent/update/" + command["task_id"].(string)

	// While restore holds Maintenance.Lock, download must reject with 503.
	handlerRepo.Maintenance.Lock()
	res, _ := panel.doAgent(test, "GET", downloadPath, nil, token)
	handlerRepo.Maintenance.Unlock()
	if res.StatusCode != http.StatusServiceUnavailable {
		test.Fatalf("expected 503 during maintenance, got %d", res.StatusCode)
	}

	// Once streaming begins, Maintenance.RLock must already be released so a
	// concurrent backup restore can acquire Maintenance.Lock without waiting.
	writer := &blockingResponseWriter{
		header:  make(http.Header),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	req := httptest.NewRequest(http.MethodGet, downloadPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() {
		panel.ts.Config.Handler.ServeHTTP(writer, req)
		close(done)
	}()

	select {
	case <-writer.entered:
	case <-time.After(3 * time.Second):
		test.Fatal("download did not begin streaming")
	}
	if !handlerRepo.Maintenance.TryLock() {
		close(writer.release)
		<-done
		test.Fatal("Maintenance.RLock still held while streaming agent update")
	}
	handlerRepo.Maintenance.Unlock()
	close(writer.release)
	<-done
}
