package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
	"vps-node/internal/secrets"
)

func TestTLSCertificateVaultCreateBindRenewSyncAndDelete(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	now := time.Now()
	certV1, keyV1 := testTLSMaterial(t, "tls.example.com", now.Add(-time.Hour), now.Add(30*24*time.Hour))
	certV2, keyV2 := testTLSMaterial(t, "tls.example.com", now.Add(-time.Hour), now.Add(90*24*time.Hour))
	expiredCert, expiredKey := testTLSMaterial(t, "old.example.com", now.Add(-48*time.Hour), now.Add(-24*time.Hour))

	// Reject mismatched key and expired cert.
	resp, _ := e.do(t, "POST", "/api/certificates", map[string]any{
		"name": "bad-pair", "certificate": certV1, "private_key": keyV2,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("mismatched pair: got %d, want 422", resp.StatusCode)
	}
	resp, _ = e.do(t, "POST", "/api/certificates", map[string]any{
		"name": "expired", "certificate": expiredCert, "private_key": expiredKey,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expired cert: got %d, want 422", resp.StatusCode)
	}

	// Create valid cert v1.
	resp, body := e.do(t, "POST", "/api/certificates", map[string]any{
		"name": "primary-tls", "certificate": certV1, "private_key": keyV1,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create cert: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "BEGIN PRIVATE KEY") || strings.Contains(body, "BEGIN CERTIFICATE") {
		t.Fatalf("certificate response must never echo PEM secrets: %s", body)
	}
	certObj := decodeJSONMap(t, body)
	certID := int64(certObj["id"].(float64))

	// Create a server and an AnyTLS node bound to certID without pasting PEM.
	resp, body = e.do(t, "POST", "/api/servers", map[string]any{"name": "tls-srv"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server: %d %s", resp.StatusCode, body)
	}
	serverID := int64(decodeJSONMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id":      serverID,
		"address":        "tls.example.com",
		"name":           "anytls-1",
		"protocol":       "anytls",
		"port":           443,
		"certificate_id": certID,
		"settings": map[string]any{
			"tls": map[string]any{"server_name": "tls.example.com"},
		},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create node with certificate_id: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(decodeJSONMap(t, body)["id"].(float64))

	// List certificates reports node_count == 1.
	resp, body = e.do(t, "GET", "/api/certificates", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list certs: %d %s", resp.StatusCode, body)
	}
	var listRes struct {
		Items []struct {
			ID        int64    `json:"id"`
			NodeCount int      `json:"node_count"`
			Domains   []string `json:"domains"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Items) != 1 || listRes.Items[0].NodeCount != 1 || len(listRes.Items[0].Domains) != 1 || listRes.Items[0].Domains[0] != "tls.example.com" {
		t.Fatalf("unexpected cert list: %+v", listRes.Items)
	}

	entryServer := e.seedServer(t, "entry")
	entry := seedSSNode(t, e, cookie, entryServer, "entry", 8443)
	seedRuleSet(t, e, cookie, "via-tls", []int64{entry}, managedExitBody(nodeID), nil)
	entryRevision := e.revision(t, entryServer)
	revBefore, err := e.repo.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}

	// Renew certificate to v2 with sync_nodes=true.
	resp, body = e.do(t, "PUT", fmt.Sprintf("/api/certificates/%d", certID), map[string]any{
		"name":        "primary-tls",
		"certificate": certV2,
		"private_key": keyV2,
		"sync_nodes":  true,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update cert: %d %s", resp.StatusCode, body)
	}
	upd := decodeJSONMap(t, body)
	if int(upd["synced_nodes"].(float64)) != 1 {
		t.Fatalf("expected synced_nodes=1, got %s", body)
	}
	revAfter, err := e.repo.GetServerRevision(ctx, serverID)
	if err != nil || revAfter <= revBefore {
		t.Fatalf("server revision must bump after cert sync: before=%d after=%d err=%v", revBefore, revAfter, err)
	}
	if got := e.revision(t, entryServer); got != entryRevision+1 {
		t.Fatalf("entry revision after exit renewal = %d, want %d", got, entryRevision+1)
	}

	// Verify node's stored encrypted secret now carries certV2.
	node, err := e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	plainSecret, err := secrets.Decrypt(e.appKey, node.SecretEnc)
	if err != nil {
		t.Fatal(err)
	}
	var secretMap map[string]string
	if err := json.Unmarshal(plainSecret, &secretMap); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(secretMap["certificate"]) != strings.TrimSpace(certV2) {
		t.Fatal("node secret was not updated to renewed certificate v2")
	}

	// A failed detach must roll back the vault deletion as well.
	if _, err := e.db.Exec(`CREATE TRIGGER fail_detach BEFORE UPDATE OF protocol_settings ON nodes
		BEGIN SELECT RAISE(ABORT,'detach failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.DeleteTLSCertificate(ctx, certID); err == nil {
		t.Fatal("expected detach error")
	}
	if _, err := e.repo.GetTLSCertificate(ctx, certID); err != nil {
		t.Fatalf("certificate lost after failed detach: %v", err)
	}
	if _, err := e.db.Exec("DROP TRIGGER fail_detach"); err != nil {
		t.Fatal(err)
	}

	// Deleting the vault cert preserves the node's encrypted cert copy.
	resp, body = e.do(t, "DELETE", fmt.Sprintf("/api/certificates/%d", certID), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete cert: %d %s", resp.StatusCode, body)
	}
	nodeAfterDel, err := e.repo.GetNode(ctx, nodeID)
	if err != nil || len(nodeAfterDel.SecretEnc) == 0 {
		t.Fatalf("deleting vault cert must preserve node secret_enc: err=%v", err)
	}
	if strings.Contains(nodeAfterDel.ProtocolSettings, `"cert_id"`) {
		t.Fatalf("deleting vault cert must detach cert_id metadata: %s", nodeAfterDel.ProtocolSettings)
	}
}

func TestBatchUserAndNodeOperations(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	g1, err := e.repo.CreateGroup(ctx, repo.GroupParams{Name: "batch-grp"})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/servers", map[string]any{"name": "batch-srv"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server: %d %s", resp.StatusCode, body)
	}
	serverID := int64(decodeJSONMap(t, body)["id"].(float64))

	createNode := func(name string, port int) int64 {
		t.Helper()
		resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
			"server_id": serverID,
			"address":   "1.2.3.4",
			"name":      name,
			"protocol":  "shadowsocks",
			"port":      port,
			"settings":  map[string]any{"cipher": "2022-blake3-aes-128-gcm"},
		}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create node %s: %d %s", name, resp.StatusCode, body)
		}
		return int64(decodeJSONMap(t, body)["id"].(float64))
	}
	n1 := createNode("bn-1", 20001)
	n2 := createNode("bn-2", 20002)

	// Batch node rate update.
	resp, body = e.do(t, "POST", "/api/nodes/batch-rate", map[string]any{
		"ids": []int64{n1, n2}, "rate": 2.5,
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch node rate: %d %s", resp.StatusCode, body)
	}
	gotN1, _ := e.repo.GetNode(ctx, n1)
	if gotN1.Rate != 2.5 {
		t.Fatalf("n1 rate = %v, want 2.5", gotN1.Rate)
	}

	// Batch node disable -> re-enable -> delete.
	resp, body = e.do(t, "POST", "/api/nodes/batch-status", map[string]any{
		"ids": []int64{n1, n2}, "status": "disabled",
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch node disable: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/nodes/batch-status", map[string]any{
		"ids": []int64{n1, n2}, "status": "active",
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch node enable: %d %s", resp.StatusCode, body)
	}

	// Create two users (one active with future expiry, one expired).
	future := time.Now().Add(10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	resp, body = e.do(t, "POST", "/api/users", map[string]any{
		"username": "bu1", "expires_at": future, "transfer_enable": 1000,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bu1: %d %s", resp.StatusCode, body)
	}
	u1 := int64(decodeJSONMap(t, body)["id"].(float64))

	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "bu2"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bu2: %d %s", resp.StatusCode, body)
	}
	u2 := int64(decodeJSONMap(t, body)["id"].(float64))
	_, _ = e.do(t, "POST", fmt.Sprintf("/api/users/%d/expire-now", u2), nil, cookie)
	_ = e.repo.AddUserUsedBytes(ctx, u1, 600, 500)

	// Batch extend by 30 days: u1 extends to ~40d; expired u2 restores to active ~30d.
	resp, body = e.do(t, "POST", "/api/users/batch-extend", map[string]any{
		"ids": []int64{u1, u2}, "days": 30,
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch extend: %d %s", resp.StatusCode, body)
	}
	gotU2, _ := e.repo.GetUser(ctx, u2)
	if gotU2.Status != repo.UserStatusActive || gotU2.ExpiresAt == nil || gotU2.ExpiresAt.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatalf("expired u2 must be restored and extended, got %+v", gotU2)
	}

	// Batch reset traffic.
	resp, body = e.do(t, "POST", "/api/users/batch-reset-traffic", map[string]any{
		"ids": []int64{u1, u2},
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch reset traffic: %d %s", resp.StatusCode, body)
	}
	gotU1, _ := e.repo.GetUser(ctx, u1)
	if gotU1.UsedBytes() != 0 || gotU1.ResetCount != 1 {
		t.Fatalf("u1 traffic must be reset, got used=%d resets=%d", gotU1.UsedBytes(), gotU1.ResetCount)
	}

	// Batch assign group, then clear group.
	resp, body = e.do(t, "POST", "/api/users/batch-group", map[string]any{
		"ids": []int64{u1, u2}, "group_id": g1,
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch assign group: %d %s", resp.StatusCode, body)
	}
	if gids, _ := e.repo.ListGroupIDsByUser(ctx, u1); len(gids) != 1 || gids[0] != g1 {
		t.Fatalf("u1 group_ids = %v, want [%d]", gids, g1)
	}
	resp, body = e.do(t, "POST", "/api/users/batch-group", map[string]any{
		"ids": []int64{u1, u2}, "group_id": nil,
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["updated"].(float64)) != 2 {
		t.Fatalf("batch clear group: %d %s", resp.StatusCode, body)
	}

	// Batch delete nodes.
	resp, body = e.do(t, "POST", "/api/nodes/batch-delete", map[string]any{
		"ids": []int64{n1, n2},
	}, cookie)
	if resp.StatusCode != http.StatusOK || int(decodeJSONMap(t, body)["deleted"].(float64)) != 2 {
		t.Fatalf("batch delete nodes: %d %s", resp.StatusCode, body)
	}
}

func TestAlertRulesSettingsValidationAndPersistence(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	// Invalid alert threshold rejected with 422.
	resp, _ := e.do(t, "PUT", "/api/settings", map[string]any{
		"alert_rules": map[string]any{
			"server_offline":           true,
			"server_traffic_threshold": 30,
			"server_expiry_days":       7,
			"cert_expiry_days":         14,
			"user_quota_exhausted":     false,
		},
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid alert_rules threshold: got %d, want 422", resp.StatusCode)
	}

	// Valid alert_rules saved and returned.
	resp, body := e.do(t, "PUT", "/api/settings", map[string]any{
		"alert_rules": map[string]any{
			"server_offline":           false,
			"server_traffic_threshold": 90,
			"server_expiry_days":       10,
			"cert_expiry_days":         21,
			"user_quota_exhausted":     true,
		},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save alert_rules: %d %s", resp.StatusCode, body)
	}
	rules := decodeJSONMap(t, body)["alert_rules"].(map[string]any)
	if rules["server_offline"] != false ||
		int(rules["server_traffic_threshold"].(float64)) != 90 ||
		int(rules["server_expiry_days"].(float64)) != 10 ||
		int(rules["cert_expiry_days"].(float64)) != 21 ||
		rules["user_quota_exhausted"] != true {
		t.Fatalf("unexpected persisted alert_rules: %+v", rules)
	}
}
