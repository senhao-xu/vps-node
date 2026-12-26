package web_test

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"vps-node/internal/web"
)

const backupPassword = "backup-only-test-passphrase"

func backupUpload(test *testing.T, panel *testEnv, cookie *http.Cookie, archive, action string, fields map[string]string, expected int) map[string]any {
	test.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			test.Fatal(err)
		}
	}
	file, err := form.CreateFormFile("file", "backup.vnbak")
	if err != nil {
		test.Fatal(err)
	}
	if _, err := io.WriteString(file, archive); err != nil {
		test.Fatal(err)
	}
	if err := form.Close(); err != nil {
		test.Fatal(err)
	}
	request, err := http.NewRequest("POST", panel.ts.URL+"/api/backups/"+action, &body)
	if err != nil {
		test.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.AddCookie(cookie)
	client := *panel.ts.Client()
	client.Timeout = time.Minute
	response, err := client.Do(request)
	if err != nil {
		test.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		test.Fatal(err)
	}
	if response.StatusCode != expected {
		test.Fatalf("backup %s: got %d, want %d", action, response.StatusCode, expected)
	}
	for _, secret := range []string{testAdminPass, backupPassword, "ext-secret", string(panel.appKey)} {
		if bytes.Contains(raw, []byte(secret)) {
			test.Fatalf("backup %s disclosed sensitive data", action)
		}
	}
	return jsonMap(test, string(raw))
}

func previewBackup(test *testing.T, panel *testEnv, cookie *http.Cookie, archive string) string {
	test.Helper()
	preview := backupUpload(test, panel, cookie, archive, "preview", map[string]string{"password": backupPassword}, http.StatusOK)
	counts := preview["counts"].(map[string]any)
	if counts["users"] != float64(1) || preview["format_version"] != float64(2) || preview["panel_version"] == nil {
		test.Fatal("missing backup metadata or incorrect user count")
	}
	for _, key := range []string{"admins", "admin_sessions", "online_devices"} {
		if _, found := counts[key]; found {
			test.Fatalf("unexpected %s in the backup", key)
		}
	}
	for _, field := range []string{"created_at", "expires_at"} {
		if _, err := time.Parse(time.RFC3339, preview[field].(string)); err != nil {
			test.Fatalf("preview %s: %v", field, err)
		}
	}
	confirmation := preview["confirmation"].(string)
	if confirmation == "" || preview["digest"].(string) == "" {
		test.Fatal("missing confirmation or digest")
	}
	return confirmation
}

func restoreBackupWithPassword(test *testing.T, panel *testEnv, cookie *http.Cookie, password, adminPassword, confirmation string, expected int) map[string]any {
	test.Helper()
	response, raw := panel.do(test, "POST", "/api/backups/restore", map[string]string{
		"password": password, "admin_password": adminPassword, "confirmation": confirmation,
	}, cookie)
	if response.StatusCode != expected {
		test.Fatalf("backup restore: got %d, want %d (%s)", response.StatusCode, expected, raw)
	}
	for _, secret := range []string{testAdminPass, backupPassword, "ext-secret", string(panel.appKey)} {
		if strings.Contains(raw, secret) {
			test.Fatalf("backup restore disclosed sensitive data")
		}
	}
	return jsonMap(test, raw)
}

func restoreBackup(test *testing.T, panel *testEnv, cookie *http.Cookie, confirmation string, expected int) map[string]any {
	test.Helper()
	return restoreBackupWithPassword(test, panel, cookie, backupPassword, testAdminPass, confirmation, expected)
}

func stagedPreviewFiles(test *testing.T, backupDir string) []string {
	test.Helper()
	entries, err := os.ReadDir(filepath.Dir(backupDir))
	if err != nil {
		test.Fatal(err)
	}
	var matches []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".staged-preview-") {
			matches = append(matches, filepath.Join(filepath.Dir(backupDir), entry.Name()))
		}
	}
	return matches
}

func TestBackupAdminBoundary(test *testing.T) {
	panel := newTestEnvWithOptions(test, func(options *web.Options) { options.BackupDir = test.TempDir() })
	cookie := panel.login(test)
	for _, endpoint := range []struct{ method, path string }{
		{"POST", "/api/backups/export"},
		{"POST", "/api/backups/preview"},
		{"DELETE", "/api/backups/preview"},
		{"POST", "/api/backups/restore"},
		{"GET", "/api/backups/safety"},
		{"GET", "/api/backups/safety/before-restore-20260101-000000-TEST.vnbak"},
		{"DELETE", "/api/backups/safety/before-restore-20260101-000000-TEST.vnbak"},
	} {
		response, _ := panel.do(test, endpoint.method, endpoint.path, nil, nil)
		if response.StatusCode != http.StatusUnauthorized {
			test.Fatalf("anonymous %s %s: %d", endpoint.method, endpoint.path, response.StatusCode)
		}
		if endpoint.method != "GET" {
			response, _ = panel.doWithHeaders(test, endpoint.method, endpoint.path, nil, cookie, map[string]string{"Origin": "https://foreign.example.org"})
			if response.StatusCode != http.StatusForbidden {
				test.Fatalf("cross-site %s %s: %d", endpoint.method, endpoint.path, response.StatusCode)
			}
		}
	}
	for _, rejected := range []struct {
		adminPassword, password string
		status                  int
	}{
		{"incorrect-admin-password", backupPassword, http.StatusForbidden},
		{testAdminPass, "\t \u3000", http.StatusUnprocessableEntity},
		{testAdminPass, testAdminPass, http.StatusUnprocessableEntity},
	} {
		response, body := panel.do(test, "POST", "/api/backups/export", map[string]string{
			"admin_password": rejected.adminPassword, "password": rejected.password,
		}, cookie)
		if response.StatusCode != rejected.status || errorCode(test, body) == "" || strings.Contains(body, rejected.adminPassword) || strings.Contains(body, rejected.password) {
			test.Fatalf("invalid credentials: got %d, want %d without secret disclosure", response.StatusCode, rejected.status)
		}
	}
}

func TestBackupPassphraseRoundTrip(test *testing.T) {
	backupDir := filepath.Join(test.TempDir(), "backups")
	panel := newTestEnvWithOptions(test, func(options *web.Options) { options.BackupDir = backupDir })
	cookie := panel.login(test)
	for _, password := range []string{"密", " " + strings.Repeat("密🔐!", 64) + " "} {
		response, archive := panel.do(test, "POST", "/api/backups/export", map[string]string{
			"admin_password": testAdminPass, "password": password,
		}, cookie)
		if response.StatusCode != http.StatusOK {
			test.Fatalf("export: got %d", response.StatusCode)
		}
		if trimmed := strings.TrimSpace(password); trimmed != password {
			backupUpload(test, panel, cookie, archive, "preview", map[string]string{"password": trimmed}, http.StatusUnprocessableEntity)
		}
		preview := backupUpload(test, panel, cookie, archive, "preview", map[string]string{"password": password}, http.StatusOK)
		restoreBackupWithPassword(test, panel, cookie, password, testAdminPass, preview["confirmation"].(string), http.StatusOK)
		if leftover := stagedPreviewFiles(test, backupDir); len(leftover) != 0 {
			test.Fatalf("expected staged preview files to be cleaned up, found %v", leftover)
		}
	}
}

func TestBackupCrossPanelRestore(test *testing.T) {
	const sourcePassword = "original-panel-password"
	source := newTestEnvWithOptions(test, func(options *web.Options) {
		options.BackupDir = test.TempDir()
		options.AdminUsername = "original-admin"
		options.AdminPassword = sourcePassword
		options.PanelVersion = "test-build"
	})
	login := map[string]string{"username": "original-admin", "password": sourcePassword}
	response, _ := source.do(test, "POST", "/api/admin/login", login, nil)
	sourceCookie := sessionCookie(test, response)
	response, body := source.do(test, "POST", "/api/servers", map[string]any{"name": "source-server"}, sourceCookie)
	if response.StatusCode != http.StatusCreated {
		test.Fatal("could not create a server")
	}
	server := jsonMap(test, body)
	serverID := int64(server["id"].(float64))
	agentKey := server["agent_key"].(string)
	nodeID := seedSSNode(test, source, sourceCookie, serverID, "managed", 8388)
	customID := createLinksCustomNode(test, source, sourceCookie, "restricted", testExternalSSLink+"\nss://aes-128-gcm:denied@example.com:9123#DENIED")
	entryKey := customNodeEntry(test, source, sourceCookie, customID, "EXT-SS")["key"].(string)
	seedCustomExitRuleSet(test, source, sourceCookie, "custom-route", nodeID, customID, entryKey)
	response, body = source.do(test, "POST", "/api/users", map[string]any{
		"username": "source-subscriber", "transfer_enable": 1024, "node_ids": []int64{nodeID},
	}, sourceCookie)
	if response.StatusCode != http.StatusCreated {
		test.Fatal("could not create a user with subscription")
	}
	user := jsonMap(test, body)
	userID := int64(user["id"].(float64))
	userPath := "/api/users/" + formatID(userID)
	subscriptionPath := extractPath(user["subscription_url"].(string))
	response, _ = source.do(test, "PUT", userPath+"/custom-nodes", map[string]any{
		"custom_node_ids":     []int64{customID},
		"custom_node_entries": []map[string]any{{"custom_node_id": customID, "entry_keys": []string{entryKey}}},
	}, sourceCookie)
	if response.StatusCode != http.StatusOK {
		test.Fatal("could not whitelist the external entry")
	}
	traffic := map[string]any{"batch_seq": 1, "records": []map[string]any{{
		"user_id": userID, "node_id": nodeID, "u": 10, "d": 20, "recorded_at": time.Now().UTC().Format(time.RFC3339),
	}}}
	response, _ = source.doAgent(test, "POST", "/api/agent/traffic", traffic, agentKey)
	if response.StatusCode != http.StatusOK {
		test.Fatal("failed to record source traffic")
	}
	response, subscription := source.do(test, "GET", subscriptionPath, nil, nil)
	decoded, err := base64.StdEncoding.DecodeString(subscription)
	if response.StatusCode != http.StatusOK || err != nil || !bytes.Contains(decoded, []byte("managed.example.com")) || !bytes.Contains(decoded, []byte("EXT-SS")) || bytes.Contains(decoded, []byte("DENIED")) {
		test.Fatal("unexpected source subscription")
	}
	response, config := source.doAgent(test, "GET", "/api/agent/config?version=0", nil, agentKey)
	if response.StatusCode != http.StatusOK || configOutboundByTag(test, config, customExitTag(customID, entryKey)) == nil {
		test.Fatal("source agent does not have the external route")
	}
	response, archive := source.do(test, "POST", "/api/backups/export", map[string]string{"admin_password": sourcePassword, "password": backupPassword}, sourceCookie)
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "application/octet-stream" || !strings.Contains(response.Header.Get("Content-Disposition"), ".vnbak") || !strings.Contains(response.Header.Get("Cache-Control"), "no-store") {
		test.Fatalf("expected a private backup attachment, got status %d", response.StatusCode)
	}
	for _, secret := range []string{backupPassword, sourcePassword, agentKey, entryKey, user["token"].(string), "source-subscriber", string(source.appKey), base64.StdEncoding.EncodeToString(source.appKey)} {
		if strings.Contains(archive, secret) {
			test.Fatal("plaintext secret found in backup")
		}
	}

	var targetOptions web.Options
	target := newTestEnvWithOptions(test, func(options *web.Options) {
		options.BackupDir = filepath.Join(test.TempDir(), "backups")
		targetOptions = *options
	})
	targetCookie := target.login(test)
	response, body = target.do(test, "POST", "/api/users", map[string]string{"username": "target-subscriber"}, targetCookie)
	if response.StatusCode != http.StatusCreated {
		test.Fatal("could not create target fixture")
	}
	previousPath := extractPath(jsonMap(test, body)["subscription_url"].(string))
	assertTargetOriginal := func() {
		test.Helper()
		var username string
		if err := target.db.QueryRow("SELECT username FROM users").Scan(&username); err != nil || username != "target-subscriber" {
			test.Fatalf("target data lost: %v", err)
		}
		if result, _ := target.do(test, "GET", previousPath, nil, nil); result.StatusCode != http.StatusOK {
			test.Fatal("original target subscription unavailable")
		}
	}
	corrupt := archive[:len(archive)-1] + string([]byte{archive[len(archive)-1] ^ 1})
	backupUpload(test, target, targetCookie, corrupt, "preview", map[string]string{"password": backupPassword}, http.StatusUnprocessableEntity)
	backupUpload(test, target, targetCookie, archive, "preview", map[string]string{"password": "wrong-backup-key"}, http.StatusUnprocessableEntity)
	if leftover := stagedPreviewFiles(test, targetOptions.BackupDir); len(leftover) != 0 {
		test.Fatalf("failed preview must not leave staged files: %v", leftover)
	}
	confirmation := previewBackup(test, target, targetCookie, archive)
	assertTargetOriginal()
	staged := stagedPreviewFiles(test, targetOptions.BackupDir)
	if len(staged) != 1 {
		test.Fatalf("expected 1 staged preview file, got %v", staged)
	}
	// Another session cannot restore or discard this session's staged preview.
	otherCookie := target.login(test)
	restoreBackup(test, target, otherCookie, confirmation, http.StatusConflict)
	if resp, _ := target.do(test, "DELETE", "/api/backups/preview?confirmation="+confirmation, nil, otherCookie); resp.StatusCode != http.StatusNoContent {
		test.Fatalf("cancel preview from other session: got %d", resp.StatusCode)
	}
	if len(stagedPreviewFiles(test, targetOptions.BackupDir)) != 1 {
		test.Fatal("other session must not delete caller's staged preview")
	}
	// Missing or stale confirmation token cannot discard a newer staged preview.
	for _, cancelPath := range []string{"/api/backups/preview", "/api/backups/preview?confirmation=stale-token"} {
		if resp, _ := target.do(test, "DELETE", cancelPath, nil, targetCookie); resp.StatusCode != http.StatusNoContent {
			test.Fatalf("stale cancel preview %s: got %d", cancelPath, resp.StatusCode)
		}
		if len(stagedPreviewFiles(test, targetOptions.BackupDir)) != 1 {
			test.Fatalf("cancel %s must not delete active staged preview", cancelPath)
		}
	}
	// Cancelling preview with the matching confirmation removes the staged file immediately.
	if resp, _ := target.do(test, "DELETE", "/api/backups/preview?confirmation="+confirmation, nil, targetCookie); resp.StatusCode != http.StatusNoContent {
		test.Fatalf("cancel preview: got %d", resp.StatusCode)
	}
	if leftover := stagedPreviewFiles(test, targetOptions.BackupDir); len(leftover) != 0 {
		test.Fatalf("cancelled preview left staged files: %v", leftover)
	}
	restoreBackup(test, target, targetCookie, confirmation, http.StatusConflict)
	// Tampering with the staged file on disk is rejected by digest verification.
	confirmation = previewBackup(test, target, targetCookie, archive)
	staged = stagedPreviewFiles(test, targetOptions.BackupDir)
	if len(staged) != 1 {
		test.Fatalf("expected 1 staged preview file, got %v", staged)
	}
	if err := os.WriteFile(staged[0], []byte(corrupt), 0o600); err != nil {
		test.Fatal(err)
	}
	restoreBackup(test, target, targetCookie, confirmation, http.StatusConflict)
	assertTargetOriginal()
	confirmation = previewBackup(test, target, targetCookie, archive)
	restoreBackupWithPassword(test, target, targetCookie, backupPassword, sourcePassword, confirmation, http.StatusForbidden)
	assertTargetOriginal()
	confirmation = previewBackup(test, target, targetCookie, archive)
	if err := os.WriteFile(targetOptions.BackupDir, nil, 0o600); err != nil {
		test.Fatal(err)
	}
	restoreBackup(test, target, targetCookie, confirmation, http.StatusInternalServerError)
	assertTargetOriginal()
	if err := os.Remove(targetOptions.BackupDir); err != nil {
		test.Fatal(err)
	}
	confirmation = previewBackup(test, target, targetCookie, archive)
	stream := openSSE(test, target, targetCookie)
	stream.next(test, 5*time.Second)
	result := restoreBackup(test, target, targetCookie, confirmation, http.StatusOK)
	if leftover := stagedPreviewFiles(test, targetOptions.BackupDir); len(leftover) != 0 {
		test.Fatalf("completed restore left staged files: %v", leftover)
	}
	select {
	case <-stream.failed:
	case <-time.After(5 * time.Second):
		test.Fatal("restore left the prior event stream open")
	}
	stream.close()
	safetyPath := result["safety_backup"].(string)
	info, err := os.Stat(safetyPath)
	if err != nil || filepath.Dir(safetyPath) != targetOptions.BackupDir || info.Mode().Perm() != 0o600 {
		test.Fatalf("unsafe or missing pre-restore archive: %v", err)
	}
	restoreBackup(test, target, targetCookie, confirmation, http.StatusConflict)
	if response, _ := target.do(test, "GET", "/api/admin/me", nil, sourceCookie); response.StatusCode != http.StatusUnauthorized {
		test.Fatal("source session imported")
	}
	if response, _ := target.do(test, "POST", "/api/admin/login", login, nil); response.StatusCode != http.StatusUnauthorized {
		test.Fatal("source administrator imported")
	}
	// A running agent can already have applied the source's next revision
	// between export and cutover.
	oldAgentRevision := source.revision(test, serverID) + 1
	var generation string
	assertMigrated := func() {
		test.Helper()
		if target.revision(test, serverID) <= source.revision(test, serverID) {
			test.Fatal("restored server revision must force agent config refresh")
		}
		if response, _ := target.do(test, "GET", previousPath, nil, nil); response.StatusCode != http.StatusNotFound {
			test.Fatal("replaced subscription still accessible")
		}
		if response, body := target.do(test, "GET", userPath+"/subscription", nil, targetCookie); response.StatusCode != http.StatusOK || extractPath(subscriptionURL(test, body)) != subscriptionPath {
			test.Fatal("target admin could not retrieve existing subscription")
		}
		if response, body := target.do(test, "GET", subscriptionPath, nil, nil); response.StatusCode != http.StatusOK || body != subscription {
			test.Fatal("subscription authorization or derived credentials changed")
		}
		if response, body := target.do(test, "GET", "/api/servers/"+formatID(serverID)+"/agent-key", nil, targetCookie); response.StatusCode != http.StatusOK || jsonMap(test, body)["agent_key"] != agentKey {
			test.Fatal("agent key unavailable on destination")
		}
		configPath := "/api/agent/config?version="
		response, body := target.doAgent(test, "GET", configPath+formatID(oldAgentRevision), nil, agentKey)
		updated := jsonMap(test, body)
		if response.StatusCode != http.StatusOK || !reflect.DeepEqual(updated["config"], jsonMap(test, config)["config"]) {
			test.Fatal("agent authentication, route or derived credentials changed")
		}
		gotGeneration, _ := updated["generation"].(string)
		if gotGeneration == "" || (generation != "" && generation != gotGeneration) {
			test.Fatal("missing or unstable generation after restore")
		}
		generation = gotGeneration
		version := formatID(target.revision(test, serverID))
		for applied, want := range map[string]string{"": "updated", "older": "updated", generation: "current"} {
			resp, raw := target.doAgent(test, "GET", configPath+version+"&generation="+applied, nil, agentKey)
			if resp.StatusCode != http.StatusOK || jsonMap(test, raw)["status"] != want {
				test.Fatalf("same revision, generation %q: expected %s", applied, want)
			}
		}
		if response, _ := target.doAgent(test, "POST", "/api/agent/traffic", traffic, agentKey); response.StatusCode != http.StatusOK {
			test.Fatal("traffic retry rejected")
		}
		var used, total, serverBytes int64
		if err := target.db.QueryRow(`SELECT (SELECT u+d FROM users), (SELECT SUM(u+d) FROM server_traffic_daily), (SELECT traffic_used_bytes FROM servers)`).Scan(&used, &total, &serverBytes); err != nil || used != 30 || total != 30 || serverBytes != 30 {
			test.Fatalf("traffic changed: user=%d daily=%d server=%d err=%v", used, total, serverBytes, err)
		}
	}
	assertMigrated()
	orphanStaged := filepath.Join(filepath.Dir(targetOptions.BackupDir), ".staged-preview-orphan.vnbak")
	unrelatedFile := filepath.Join(filepath.Dir(targetOptions.BackupDir), ".staged-preview-keep.txt")
	if err := os.WriteFile(orphanStaged, []byte("orphan"), 0o600); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(unrelatedFile, []byte("keep"), 0o600); err != nil {
		test.Fatal(err)
	}
	target.ts.Close()
	handler, err := web.New(targetOptions)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(orphanStaged); !os.IsNotExist(err) {
		test.Fatalf("expected startup cleanup to remove orphaned staged file, got err=%v", err)
	}
	if _, err := os.Stat(unrelatedFile); err != nil {
		test.Fatalf("startup cleanup must not remove non-.vnbak files: %v", err)
	}
	target.ts = httptest.NewServer(handler)
	test.Cleanup(target.ts.Close)
	targetCookie = target.login(test)
	assertMigrated()
	safetyArchive, err := os.ReadFile(safetyPath)
	if err != nil {
		test.Fatal(err)
	}
	confirmation = previewBackup(test, target, targetCookie, string(safetyArchive))
	restoreBackup(test, target, targetCookie, confirmation, http.StatusOK)
	assertTargetOriginal()
}

func TestBackupExportSucceedsAfterDeletingReferencedExitServer(t *testing.T) {
	env := newTestEnvWithOptions(t, func(options *web.Options) { options.BackupDir = t.TempDir() })
	cookie := env.login(t)
	serverA := env.seedServer(t, "entry-srv")
	serverB := env.seedServer(t, "exit-srv")
	entryID := seedSSNode(t, env, cookie, serverA, "entry-node", 10101)
	exitID := seedSSNode(t, env, cookie, serverB, "exit-node", 10102)
	seedRuleSet(t, env, cookie, "rs-cross", []int64{entryID},
		map[string]any{"type": "managed", "node_id": exitID},
		[]any{map[string]any{"exit": map[string]any{"type": "managed", "node_id": exitID}, "domains_suffix": []any{"example.com"}}})

	resp, body := env.do(t, "DELETE", "/api/servers/"+formatID(serverB), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete exit server: %d %s", resp.StatusCode, body)
	}
	resp, body = env.do(t, "POST", "/api/backups/export", map[string]any{
		"admin_password": testAdminPass,
		"password":       backupPassword,
	}, cookie)
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("backup export after deleting referenced exit server: %d %s", resp.StatusCode, body)
	}
}

func TestBackupExportWithoutHistoryAndSafetyManagement(t *testing.T) {
	backupDir := filepath.Join(t.TempDir(), "backups")
	env := newTestEnvWithOptions(t, func(options *web.Options) { options.BackupDir = backupDir })
	cookie := env.login(t)

	// Empty list before any restore.
	resp, body := env.do(t, "GET", "/api/backups/safety", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list empty safety backups: %d %s", resp.StatusCode, body)
	}
	if items := jsonMap(t, body)["items"].([]any); len(items) != 0 {
		t.Fatalf("expected 0 safety backups, got %d", len(items))
	}

	serverID := env.seedServer(t, "srv-history")
	nodeID := seedSSNode(t, env, cookie, serverID, "ss-node", 8388)
	resp, userBody := env.do(t, "POST", "/api/users", map[string]any{
		"username": "history-user", "node_ids": []int64{nodeID},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, userBody)
	}
	userID := int64(jsonMap(t, userBody)["id"].(float64))
	if _, err := env.db.Exec(`INSERT INTO traffic_records(user_id,node_id,server_id,u,d,created_at) VALUES(?,?,?,100,200,86401)`, userID, nodeID, serverID); err != nil {
		t.Fatal(err)
	}

	// Export without history omits traffic_records while keeping users/servers/nodes.
	resp, archive := env.do(t, "POST", "/api/backups/export", map[string]any{
		"admin_password":  testAdminPass,
		"password":        backupPassword,
		"include_history": false,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export without history: %d", resp.StatusCode)
	}
	preview := backupUpload(t, env, cookie, archive, "preview", map[string]string{"password": backupPassword}, http.StatusOK)
	counts := preview["counts"].(map[string]any)
	if counts["users"] != float64(1) || counts["traffic_records"] != float64(0) {
		t.Fatalf("unexpected counts without history: %+v", counts)
	}

	// Restore creates a safety backup; verify listing, download, symlink rejection, and deletion.
	result := restoreBackup(t, env, cookie, preview["confirmation"].(string), http.StatusOK)
	safetyName := filepath.Base(result["safety_backup"].(string))

	// Plant a symlink and an unrelated file in backupDir: neither may be listed, downloaded, or deleted.
	symlinkName := "before-restore-20260101-000000-SYMLINK.vnbak"
	if err := os.Symlink(result["safety_backup"].(string), filepath.Join(backupDir, symlinkName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "other.vnbak"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp, body = env.do(t, "GET", "/api/backups/safety", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list safety backups: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != safetyName {
		t.Fatalf("expected only %s, got %+v", safetyName, items)
	}

	for _, bad := range []string{"other.vnbak", symlinkName, "before-restore-missing.vnbak"} {
		resp, _ = env.do(t, "GET", "/api/backups/safety/"+bad, nil, cookie)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("download %s: got %d, want 404", bad, resp.StatusCode)
		}
		resp, _ = env.do(t, "DELETE", "/api/backups/safety/"+bad, nil, cookie)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("delete %s: got %d, want 404", bad, resp.StatusCode)
		}
	}

	resp, downloaded := env.do(t, "GET", "/api/backups/safety/"+safetyName, nil, cookie)
	diskBytes, err := os.ReadFile(result["safety_backup"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/octet-stream" || downloaded != string(diskBytes) {
		t.Fatalf("download safety backup mismatch: status=%d len=%d want=%d", resp.StatusCode, len(downloaded), len(diskBytes))
	}

	resp, _ = env.do(t, "DELETE", "/api/backups/safety/"+safetyName, nil, cookie)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete safety backup: got %d", resp.StatusCode)
	}
	if _, err := os.Stat(result["safety_backup"].(string)); !os.IsNotExist(err) {
		t.Fatalf("safety backup still exists after delete: %v", err)
	}
	resp, body = env.do(t, "GET", "/api/backups/safety", nil, cookie)
	if len(jsonMap(t, body)["items"].([]any)) != 0 {
		t.Fatalf("expected 0 safety backups after delete, got %s", body)
	}
}
