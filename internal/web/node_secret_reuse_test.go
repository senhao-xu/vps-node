package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"vps-node/internal/repo"
	"vps-node/internal/secrets"
)

func TestNodeMetadataUpdateReusesUnchangedSecretCiphertext(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()
	serverID := e.seedServer(t, "secret-reuse")

	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "ss.example.com", "name": "ss-1", "protocol": "shadowsocks", "port": 8388,
		"settings": map[string]any{"cipher": "2022-blake3-aes-128-gcm", "password": "original-secret"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	// Store a non-canonical (whitespace) secret JSON so reuse must compare the
	// normalized plaintext, not the raw ciphertext or serialized bytes.
	customSecret, err := secrets.Encrypt(e.appKey, []byte(` { "password" : "original-secret" } `))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET secret_enc = ? WHERE id = ?`, customSecret, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO node_health(node_id,interval_minutes,auto_hide,notify,due,streak,down) VALUES(?,?,?,?,?,?,?)`, nodeID, 1, 1, 1, 1, -3, 1); err != nil {
		t.Fatal(err)
	}

	userID := e.seedUser(t, "secret-reuse-user")
	if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatal(err)
	}
	if nodes, err := e.repo.ListSubscriptionNodes(ctx, userID); err != nil || len(nodes) != 0 {
		t.Fatalf("auto-hidden unhealthy node must be absent from subscription: %v %v", nodes, err)
	}

	path := fmt.Sprintf("/api/nodes/%d", nodeID)
	resp, body = e.do(t, "PUT", path, map[string]any{"name": "renamed"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename node: %d %s", resp.StatusCode, body)
	}
	after, err := e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after.SecretEnc, customSecret) {
		t.Fatal("metadata-only update must reuse the persisted secret ciphertext")
	}
	var down int
	if err := e.db.QueryRow(`SELECT down FROM node_health WHERE node_id = ?`, nodeID).Scan(&down); err != nil {
		t.Fatal(err)
	}
	if down != 1 {
		t.Fatalf("metadata-only update reset node health to down=%d, want 1", down)
	}
	if nodes, err := e.repo.ListSubscriptionNodes(ctx, userID); err != nil || len(nodes) != 0 {
		t.Fatalf("renamed auto-hidden node must stay hidden from subscription: %v %v", nodes, err)
	}

	// Resending identical secret plaintext through settings must also reuse it.
	resp, body = e.do(t, "PUT", path, map[string]any{"settings": map[string]any{
		"cipher": "2022-blake3-aes-128-gcm", "password": "original-secret",
	}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-secret settings update: %d %s", resp.StatusCode, body)
	}
	after, err = e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after.SecretEnc, customSecret) {
		t.Fatal("unchanged secret plaintext must reuse the persisted ciphertext")
	}
	if err := e.db.QueryRow(`SELECT down FROM node_health WHERE node_id = ?`, nodeID).Scan(&down); err != nil {
		t.Fatal(err)
	}
	if down != 1 {
		t.Fatalf("unchanged-settings update reset node health to down=%d, want 1", down)
	}

	// A real secret change must still be encrypted afresh.
	resp, body = e.do(t, "PUT", path, map[string]any{"settings": map[string]any{
		"cipher": "2022-blake3-aes-128-gcm", "password": "rotated-secret",
	}}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotated-secret settings update: %d %s", resp.StatusCode, body)
	}
	after, err = e.repo.GetNode(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(after.SecretEnc, customSecret) {
		t.Fatal("changed secret plaintext must be re-encrypted")
	}
	plain, err := secrets.Decrypt(e.appKey, after.SecretEnc)
	if err != nil {
		t.Fatal(err)
	}
	var storedSecret map[string]any
	if err := json.Unmarshal(plain, &storedSecret); err != nil {
		t.Fatal(err)
	}
	if storedSecret["password"] != "rotated-secret" {
		t.Fatalf("stored secret = %v, want rotated password", storedSecret)
	}
	var nodeStatus string
	if err := e.db.QueryRow(`SELECT status FROM nodes WHERE id = ?`, nodeID).Scan(&nodeStatus); err != nil || nodeStatus != repo.NodeStatusActive {
		t.Fatalf("node status = %q err=%v", nodeStatus, err)
	}
}
