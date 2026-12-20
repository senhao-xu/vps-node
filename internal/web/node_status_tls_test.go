package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vps-node/internal/secrets"
)

// A node whose stored certificate has expired must still be disabled or
// renamed: metadata-only updates reuse the persisted settings and secrets and
// skip TLS material validation.
func TestNodeMetadataUpdateSkipsExpiredTLSValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "expired-tls")
	cert, key := testTLSMaterial(t, "expired.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	tls := map[string]any{"server_name": "expired.example.com"}
	expiredCert, expiredKey := testTLSMaterial(t, "expired.example.com", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))

	for i, tc := range []struct {
		protocol string
		settings map[string]any
	}{
		{"vless", map[string]any{"tls": 1, "tls_settings": tls, "certificate": cert, "private_key": key}},
		{"trojan", map[string]any{"tls": tls, "certificate": cert, "private_key": key}},
		{"vmess", map[string]any{"tls": tls, "certificate": cert, "private_key": key}},
		{"naive", map[string]any{"tls": tls, "certificate": cert, "private_key": key}},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
				"server_id": serverID, "address": "node.example.com", "name": tc.protocol + "-tls",
				"protocol": tc.protocol, "port": 31000 + i, "settings": tc.settings,
			}, cookie)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("create %s node: %d %s", tc.protocol, resp.StatusCode, body)
			}
			nodeID := int64(jsonMap(t, body)["id"].(float64))

			// Simulate certificate expiry in the repository, bypassing API validation.
			stored, err := e.repo.GetNode(context.Background(), nodeID)
			if err != nil {
				t.Fatal(err)
			}
			secretJSON, err := json.Marshal(map[string]any{"certificate": expiredCert, "private_key": expiredKey})
			if err != nil {
				t.Fatal(err)
			}
			secretEnc, err := secrets.Encrypt(e.appKey, secretJSON)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.repo.UpdateNodeAndBump(context.Background(), nodeID, stored.ServerID, stored.Address, stored.Name,
				stored.Protocol, stored.IPv6Address, stored.IPv6Enabled, stored.Port, stored.ProtocolSettings, secretEnc,
				stored.Rate, stored.Tags, nil); err != nil {
				t.Fatal(err)
			}

			path := fmt.Sprintf("/api/nodes/%d", nodeID)
			resp, body = e.do(t, "PUT", path, map[string]any{"status": "disabled"}, cookie)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: disabling a node with an expired certificate failed: %d %s", tc.protocol, resp.StatusCode, body)
			}
			if jsonMap(t, body)["status"] != "disabled" {
				t.Fatalf("%s: node not disabled: %s", tc.protocol, body)
			}
			after, err := e.repo.GetNode(context.Background(), nodeID)
			if err != nil || after.Status != "disabled" {
				t.Fatalf("%s: stored status = %q, %v", tc.protocol, after.Status, err)
			}
			if after.ProtocolSettings != stored.ProtocolSettings {
				t.Fatalf("%s: metadata update changed settings: %s", tc.protocol, after.ProtocolSettings)
			}
			decrypted, err := secrets.Decrypt(e.appKey, after.SecretEnc)
			if err != nil {
				t.Fatal(err)
			}
			var storedSecret map[string]any
			if err := json.Unmarshal(decrypted, &storedSecret); err != nil {
				t.Fatal(err)
			}
			if storedSecret["certificate"] != expiredCert || storedSecret["private_key"] != expiredKey {
				t.Fatalf("%s: metadata update must keep the expired TLS material for later repair: %s", tc.protocol, decrypted)
			}

			resp, body = e.do(t, "PUT", path, map[string]any{"name": "renamed"}, cookie)
			if resp.StatusCode != http.StatusOK || jsonMap(t, body)["name"] != "renamed" {
				t.Fatalf("%s: renaming a node with an expired certificate failed: %d %s", tc.protocol, resp.StatusCode, body)
			}

			resp, body = e.do(t, "PUT", path, map[string]any{"settings": map[string]any{}}, cookie)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("%s: explicit settings must still validate the expired certificate: %d %s", tc.protocol, resp.StatusCode, body)
			}
		})
	}
}
