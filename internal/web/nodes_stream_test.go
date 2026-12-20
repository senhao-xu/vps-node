package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

func TestStreamNodeSettingsAndShare(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "stream")
	userID := e.seedUser(t, "stream-user")
	agentKey := e.agentKey(t, cookie, serverID)
	cert, key := testTLSMaterial(t, "node.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	tls := map[string]any{"server_name": "node.example.com"}
	ws := map[string]any{"host": "edge.example.com", "path": "/ws"}
	for i, tc := range []struct {
		protocol, network string
		settings          map[string]any
	}{
		{"trojan", "grpc", map[string]any{"tls": tls, "certificate": cert, "private_key": key, "network_settings": map[string]any{"service_name": "service"}}},
		{"vmess", "ws", map[string]any{"network_settings": ws, "tls": tls, "certificate": cert, "private_key": key}},
		{"vless", "httpupgrade", map[string]any{"tls": 1, "tls_settings": tls, "certificate": cert, "private_key": key, "network_settings": ws}},
		{"vless", "ws", map[string]any{"tls": 0, "network_settings": ws}},
		{"vless", "grpc", map[string]any{"tls": 2, "private_key": testRealityPrivateKey(t), "reality_settings": tls, "network_settings": map[string]any{"service_name": "service"}}},
		{"naive", "udp", map[string]any{"tls": tls, "certificate": cert, "private_key": key}},
		{"naive", "tcp", map[string]any{"tls": tls, "certificate": cert, "private_key": key}},
	} {
		tc.settings["network"] = tc.network
		name := tc.protocol + "-" + tc.network
		resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
			"protocol": tc.protocol, "name": name, "address": "node.example.com",
			"server_id": serverID, "port": 20443 + i, "settings": tc.settings,
		}, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("%s create: %s", name, body)
		}
		nodeID := int64(jsonMap(t, body)["id"].(float64))
		if err := e.repo.AuthorizeUserNode(t.Context(), userID, nodeID); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/api/nodes/%d", nodeID)
		resp, body = e.do(t, "GET", path, nil, cookie)
		if resp.StatusCode != 200 || strings.Contains(string(body), "PRIVATE KEY") || strings.Contains(string(body), "\"private_key\"") {
			t.Fatalf("%s secret leaked or unreadable node", name)
		}
		resp, body = e.do(t, "GET", fmt.Sprintf("%s/share?user_id=%d", path, userID), nil, cookie)
		if resp.StatusCode != 200 {
			t.Fatalf("%s share: %s", name, body)
		}
		link := jsonMap(t, body)["links"].([]any)[0].(string)
		proxy, err := subscription.ParseShareURI(link)
		if err != nil {
			t.Fatal(err)
		}
		client, err := singbox.ProxyToOutbound(proxy)
		if err != nil || client["type"] != tc.protocol {
			t.Fatalf("%s client: %v", name, err)
		}
		if tc.protocol == "naive" {
			if client["quic"] != (tc.network == "udp") || client["username"] != singbox.NameForUser(userID) {
				t.Fatalf("%s incorrect NaiveProxy credentials or network", name)
			}
			resp, body = e.do(t, "PUT", path, map[string]any{
				"settings": map[string]any{"network": "ws"},
			}, cookie)
			if resp.StatusCode != 422 {
				t.Fatal("accepted an unsupported NaiveProxy transport")
			}
			continue
		}
		transport := client["transport"].(map[string]any)
		if transport["type"] != tc.network || client["flow"] != nil {
			t.Fatalf("%s incorrect transport or flow", name)
		}
		if tc.network == "grpc" && transport["service_name"] != "service" {
			t.Fatal("lost gRPC service name")
		}
		if tc.network != "grpc" && transport["path"] != "/ws" {
			t.Fatal("lost path")
		}
		if tc.network == "httpupgrade" && transport["host"] != "edge.example.com" {
			t.Fatal("lost HTTPUpgrade host")
		}
		if tc.protocol == "vless" && tc.network == "ws" && client["tls"] != nil {
			t.Fatal("plaintext link enabled TLS")
		}
		if tc.network == "httpupgrade" || tc.protocol == "vmess" {
			resp, _ = e.do(t, "PUT", path, map[string]any{"settings": map[string]any{"private_key": key}}, cookie)
			if resp.StatusCode != 422 {
				t.Fatal("accepted unpaired key")
			}
		}
	}
	resp, body := e.doAgent(t, "GET", "/api/agent/config?version=0", nil, agentKey)
	if resp.StatusCode != 200 {
		t.Fatalf("agent configuration failed: %d", resp.StatusCode)
	}
	inbounds := jsonMap(t, body)["config"].(map[string]any)["singbox"].(map[string]any)["inbounds"].([]any)
	if len(inbounds) != 7 {
		t.Fatalf("got %d inbounds", len(inbounds))
	}
	for _, raw := range inbounds {
		inbound := raw.(map[string]any)
		user := inbound["users"].([]any)[0].(map[string]any)
		if user["name"] != singbox.NameForUser(userID) && user["username"] != singbox.NameForUser(userID) {
			t.Fatalf("%v: missing user attribution", inbound["type"])
		}
	}
}

func TestVLESSEditSwitchesSecurityAndTransport(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "switch")
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{"server_id": serverID, "address": "host.example", "name": "legacy", "protocol": "vless", "port": 8080,
		"settings": map[string]any{
			"private_key":      testRealityPrivateKey(t),
			"reality_settings": map[string]any{"server_name": "old.example"},
			"network_settings": map[string]any{"reserved": true},
		}}, cookie)
	if resp.StatusCode != 201 {
		t.Fatal(string(body))
	}
	id := int64(jsonMap(t, body)["id"].(float64))
	update := func(settings map[string]any, status int) {
		t.Helper()
		resp, body := e.do(t, "PUT", fmt.Sprintf("/api/nodes/%d", id), map[string]any{"settings": settings}, cookie)
		if resp.StatusCode != status {
			t.Fatalf("got %d, expected %d: %s", resp.StatusCode, status, body)
		}
	}
	update(map[string]any{"network": "tcp"}, 200)
	legacy, err := e.repo.GetNode(t.Context(), id)
	if err != nil || !strings.Contains(legacy.ProtocolSettings, "reserved") {
		t.Fatal("lost reserved settings on legacy TCP edit")
	}
	update(map[string]any{"tls": 1}, 422)
	update(map[string]any{"network": "ws", "flow": "xtls-rprx-vision"}, 422)
	update(map[string]any{"network": "grpc"}, 422)
	update(map[string]any{"network": "ws", "network_settings": map[string]any{"path": "bad"}}, 422)
	cert, key := testTLSMaterial(t, "new.example", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	update(map[string]any{
		"tls": 1, "tls_settings": map[string]any{"server_name": "new.example"},
		"certificate": cert, "private_key": key,
		"network": "grpc", "network_settings": map[string]any{"service_name": "service"},
	}, 200)
	n, err := e.repo.GetNode(t.Context(), id)
	if err != nil || n.SNI != "new.example" || strings.Contains(n.ProtocolSettings, "reality_settings") {
		t.Fatal("stale Reality settings")
	}
	update(map[string]any{"tls": 0, "network": "tcp"}, 200)
	n, err = e.repo.GetNode(t.Context(), id)
	if err != nil || n.SNI != "" || len(n.SecretEnc) > 0 || strings.Contains(n.ProtocolSettings, "network_settings") {
		t.Fatal("stale encrypted or transport settings")
	}
	update(map[string]any{"tls": 2}, 422)

	// A Reality node must never accumulate a certificate-TLS block, even when
	// the request does not touch the security mode (legacy rows have no `tls`).
	update(map[string]any{"tls_settings": map[string]any{"server_name": "stale.example"}}, 422)
}

func TestVMessDisableTLSRemovesStoredKey(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "vmess")
	cert, key := testTLSMaterial(t, "vmess.example", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": serverID, "address": "vmess.example", "name": "vmess", "protocol": "vmess", "port": 8443,
		"settings": map[string]any{
			"tls":         map[string]any{"server_name": "vmess.example"},
			"certificate": cert, "private_key": key,
		},
	}, cookie)
	if resp.StatusCode != 201 {
		t.Fatal(string(body))
	}
	id := int64(jsonMap(t, body)["id"].(float64))
	path := fmt.Sprintf("/api/nodes/%d", id)
	resp, body = e.do(t, "PUT", path, map[string]any{
		"settings": map[string]any{"tls": map[string]any{"server_name": ""}},
	}, cookie)
	if resp.StatusCode != 200 {
		t.Fatal(string(body))
	}
	node, err := e.repo.GetNode(t.Context(), id)
	if err != nil || node.SNI != "" || len(node.SecretEnc) > 0 || strings.Contains(node.ProtocolSettings, "tls") {
		t.Fatal("VMess retained TLS configuration after disabling TLS")
	}
}
