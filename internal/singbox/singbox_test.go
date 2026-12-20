package singbox_test

import (
	"encoding/json"
	"errors"
	"testing"

	"vps-node/internal/singbox"
)

var testTLSSecret = map[string]any{
	"certificate": "-----BEGIN CERTIFICATE-----\nline1\nline2\n-----END CERTIFICATE-----",
	"private_key": "-----BEGIN PRIVATE KEY-----\nkey1\n-----END PRIVATE KEY-----",
}

var testAppKey = make([]byte, 32)

func init() {
	for i := range testAppKey {
		testAppKey[i] = byte(i)
	}
}

func TestDeriveSSPasswordDeterministic(t *testing.T) {
	a1, err := singbox.DeriveSSPassword(testAppKey, 7, "uuid-a", singbox.SSMethod2022Aes128Gcm)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	a2, _ := singbox.DeriveSSPassword(testAppKey, 7, "uuid-a", singbox.SSMethod2022Aes128Gcm)
	if a1 != a2 {
		t.Fatalf("same inputs must produce same password: %s != %s", a1, a2)
	}
	if len(a1) != 24 {
		t.Fatalf("aes-128 password must be base64 of 16 bytes (24 chars), got %d", len(a1))
	}

	b, _ := singbox.DeriveSSPassword(testAppKey, 8, "uuid-a", singbox.SSMethod2022Aes128Gcm)
	if b == a1 {
		t.Fatal("different node must derive different password")
	}
	c, _ := singbox.DeriveSSPassword(testAppKey, 7, "uuid-b", singbox.SSMethod2022Aes128Gcm)
	if c == a1 {
		t.Fatal("different user must derive different password")
	}

	d, _ := singbox.DeriveSSPassword(testAppKey, 7, "uuid-a", singbox.SSMethod2022Aes256Gcm)
	if len(d) != 44 {
		t.Fatalf("aes-256 password must be base64 of 32 bytes (44 chars), got %d", len(d))
	}
	if _, err := singbox.DeriveSSPassword(testAppKey, 7, "uuid-a", "aes-128-gcm"); err == nil {
		t.Fatal("legacy method must be rejected by ss-cred-v1 contract")
	}
}

func TestRenderShadowsocksInbound(t *testing.T) {
	users := []singbox.User{{ID: 1, UUID: "uuid-1"}, {ID: 2, UUID: "uuid-2"}}
	node := singbox.Node{
		ID:       11,
		Name:     "hk-ss",
		Protocol: singbox.ProtocolShadowsocks,
		Port:     8388,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm},
		Secret:   map[string]any{"password": "server-secret"},
		Users:    users,
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	inbounds := config["inbounds"].([]map[string]any)
	if len(inbounds) != 1 {
		t.Fatalf("expected 1 inbound, got %d", len(inbounds))
	}
	inbound := inbounds[0]
	if inbound["type"] != "shadowsocks" || inbound["tag"] != "shadowsocks-11" ||
		inbound["listen_port"] != 8388 || inbound["method"] != singbox.SSMethod2022Aes128Gcm {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	if inbound["password"] != "server-secret" {
		t.Fatalf("server password must come from node secret, got %v", inbound["password"])
	}
	rendered := inbound["users"].([]map[string]any)
	if len(rendered) != 2 {
		t.Fatalf("expected 2 users, got %d", len(rendered))
	}
	for i, u := range users {
		want, _ := singbox.DeriveSSPassword(testAppKey, 11, u.UUID, singbox.SSMethod2022Aes128Gcm)
		if rendered[i]["password"] != want {
			t.Fatalf("user %d password mismatch: %v != %s", u.ID, rendered[i]["password"], want)
		}
	}
}

func TestRenderShadowsocksDerivedServerPassword(t *testing.T) {
	node := singbox.Node{
		ID:       12,
		Protocol: singbox.ProtocolShadowsocks,
		Port:     8389,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes256Gcm},
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	want, _ := singbox.DeriveSSServerPassword(testAppKey, 12, singbox.SSMethod2022Aes256Gcm)
	if inbound["password"] != want {
		t.Fatalf("expected derived server password %s, got %v", want, inbound["password"])
	}
}

func TestRenderShadowsocksUnsupportedMethodFails(t *testing.T) {
	node := singbox.Node{
		ID:       13,
		Protocol: singbox.ProtocolShadowsocks,
		Port:     8390,
		Settings: map[string]any{},
	}
	if _, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil); err == nil {
		t.Fatal("expected error for missing method")
	}
}

func TestRenderVLESSReality(t *testing.T) {
	node := singbox.Node{
		ID:       21,
		Protocol: singbox.ProtocolVLESS,
		Port:     443,
		Settings: map[string]any{"reality_settings": map[string]any{"server_name": "example.com", "short_id": "abcd1234"}},
		Secret:   map[string]any{"private_key": "privkey-xyz"},
		Users: []singbox.User{
			{ID: 1, UUID: "uuid-1"},
			{ID: 2, UUID: "uuid-2"},
		},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "vless" || inbound["listen_port"] != 443 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	if users[0]["name"] != "u-1" || users[0]["uuid"] != "uuid-1" || users[0]["flow"] != "xtls-rprx-vision" {
		t.Fatalf("vless users must carry u-<id> name for traffic attribution, got %+v", users[0])
	}
	tlsMap := inbound["tls"].(map[string]any)
	if tlsMap["enabled"] != true || tlsMap["server_name"] != "example.com" {
		t.Fatalf("unexpected tls: %+v", tlsMap)
	}
	reality := tlsMap["reality"].(map[string]any)
	if reality["private_key"] != "privkey-xyz" {
		t.Fatalf("reality private_key must be the decrypted secret, got %v", reality["private_key"])
	}
	shortIDs := reality["short_id"].([]string)
	if len(shortIDs) != 1 || shortIDs[0] != "abcd1234" {
		t.Fatalf("unexpected short_id: %v", shortIDs)
	}
	handshake := reality["handshake"].(map[string]any)
	if handshake["server"] != "example.com" {
		t.Fatalf("unexpected handshake: %+v", handshake)
	}
}

func TestRenderHysteria2Obfs(t *testing.T) {
	node := singbox.Node{
		ID:       32,
		Protocol: singbox.ProtocolHysteria2,
		Port:     8443,
		Settings: map[string]any{
			"tls":          map[string]any{"server_name": "hy2.example.com"},
			"obfs":         map[string]any{"open": true, "type": "salamander", "password": "obfs-secret"},
			"hop_interval": "30000-40000",
		},
		Secret: testTLSSecret,
		Users:  []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	obfs, ok := inbound["obfs"].(map[string]any)
	if !ok || obfs["type"] != "salamander" || obfs["password"] != "obfs-secret" {
		t.Fatalf("expected salamander obfs, got %+v", inbound["obfs"])
	}
	for _, key := range []string{"hop_ports", "mport", "ports"} {
		if _, has := inbound[key]; has {
			t.Fatalf("hop_ports must not leak into the server inbound: %+v", inbound)
		}
	}

	// Without obfs_password the inbound must not carry the obfs key.
	node.Settings = map[string]any{"tls": map[string]any{"server_name": "hy2.example.com"}}
	config, err = singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, has := config["inbounds"].([]map[string]any)[0]["obfs"]; has {
		t.Fatal("obfs must be omitted when obfs_password is empty")
	}
}

func TestRenderNaiveExitAlwaysEnablesUDPOverTCP(t *testing.T) {
	entry := singbox.Node{ID: 1, Protocol: singbox.ProtocolShadowsocks, Port: 10001,
		Settings: map[string]any{"cipher": singbox.SSMethod2022Aes128Gcm}}
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			exit := singbox.Node{ID: 2, Protocol: singbox.ProtocolNaive, Port: 443,
				Settings: map[string]any{"network": network, "tls": map[string]any{"server_name": "naive.example.com"}},
				Secret:   testTLSSecret}
			config, err := singbox.Render(testAppKey, []singbox.Node{entry},
				[]singbox.ExitOutbound{managedExit(3, exit, "naive.example.com")}, nil,
				[]singbox.RuleSetRender{rulesetDefault(1, []int64{1}, singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: 2})})
			if err != nil {
				t.Fatal(err)
			}
			chain := config["outbounds"].([]map[string]any)[1]
			if chain["type"] != "naive" || chain["quic"] != (network == "udp") {
				t.Fatalf("unexpected Naive outbound: %+v", chain)
			}
			uot, ok := chain["udp_over_tcp"].(map[string]any)
			if !ok || uot["enabled"] != true {
				t.Fatalf("Naive %s exit must enable UDP over TCP: %+v", network, chain)
			}
		})
	}
}

func TestRenderVLESSMissingMaterialFails(t *testing.T) {
	noKey := singbox.Node{ID: 1, Protocol: singbox.ProtocolVLESS, Port: 443,
		Settings: map[string]any{"reality_settings": map[string]any{"server_name": "a.com"}}}
	if _, err := singbox.Render(testAppKey, []singbox.Node{noKey}, nil, nil, nil); err == nil {
		t.Fatal("expected error for missing private_key")
	}
	noNames := singbox.Node{ID: 1, Protocol: singbox.ProtocolVLESS, Port: 443,
		Secret: map[string]any{"private_key": "k"}}
	if _, err := singbox.Render(testAppKey, []singbox.Node{noNames}, nil, nil, nil); err == nil {
		t.Fatal("expected error for missing server_names")
	}
}

func TestRenderHysteria2(t *testing.T) {
	node := singbox.Node{
		ID:       31,
		Protocol: singbox.ProtocolHysteria2,
		Port:     8443,
		Settings: map[string]any{
			"tls":       map[string]any{"server_name": "hy2.example.com"},
			"bandwidth": map[string]any{"up": float64(100), "down": float64(200)},
		},
		Secret: testTLSSecret,
		Users:  []singbox.User{{ID: 1, UUID: "uuid-1"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "hysteria2" || inbound["listen_port"] != 8443 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	if inbound["up_mbps"] != int64(100) || inbound["down_mbps"] != int64(200) {
		t.Fatalf("unexpected bandwidth: %+v", inbound)
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 1 || users[0]["name"] != "u-1" || users[0]["password"] != "uuid-1" {
		t.Fatalf("hysteria2 users must use uuid as password with u-<id> name, got %+v", users)
	}
	tlsMap := inbound["tls"].(map[string]any)
	if tlsMap["enabled"] != true {
		t.Fatalf("hysteria2 tls must be enabled, got %+v", tlsMap)
	}
}

func TestRenderAnyTLS(t *testing.T) {
	node := singbox.Node{
		ID:       51,
		Name:     "hk-anytls",
		Protocol: singbox.ProtocolAnyTLS,
		Port:     9443,
		Settings: map[string]any{"tls": map[string]any{"server_name": "anytls.example.com"}},
		Secret: map[string]any{
			"certificate": "-----BEGIN CERTIFICATE-----\nline1\nline2\n-----END CERTIFICATE-----",
			"private_key": "-----BEGIN PRIVATE KEY-----\nkey1\n-----END PRIVATE KEY-----",
		},
		Users: []singbox.User{{ID: 7, UUID: "uuid-7"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "anytls" || inbound["tag"] != "anytls-51" || inbound["listen_port"] != 9443 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 1 || users[0]["name"] != "u-7" || users[0]["password"] != "uuid-7" {
		t.Fatalf("anytls users must use uuid as password with u-<id> name, got %+v", users)
	}
	tlsMap := inbound["tls"].(map[string]any)
	if tlsMap["enabled"] != true || tlsMap["server_name"] != "anytls.example.com" {
		t.Fatalf("unexpected tls: %+v", tlsMap)
	}
	certLines := tlsMap["certificate"].([]string)
	if len(certLines) != 4 || certLines[1] != "line1" {
		t.Fatalf("certificate must be split into lines, got %v", certLines)
	}
	keyLines := tlsMap["key"].([]string)
	if len(keyLines) != 3 || keyLines[1] != "key1" {
		t.Fatalf("private key must be split into lines, got %v", keyLines)
	}
	for _, absent := range []string{"up_mbps", "down_mbps", "obfs"} {
		if _, has := inbound[absent]; has {
			t.Fatalf("anytls inbound must not contain %q: %+v", absent, inbound)
		}
	}
	if _, has := inbound["padding_scheme"]; has {
		t.Fatalf("anytls inbound without padding_scheme must omit the field: %+v", inbound)
	}
}

func TestRenderAnyTLSPaddingScheme(t *testing.T) {
	node := singbox.Node{
		ID:       52,
		Protocol: singbox.ProtocolAnyTLS,
		Port:     9444,
		Settings: map[string]any{
			"tls":            map[string]any{"server_name": "anytls.example.com"},
			"padding_scheme": []any{"request:1-10", "response:100-200"},
		},
		Secret: testTLSSecret,
		Users:  []singbox.User{{ID: 7, UUID: "uuid-7"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render list scheme: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	scheme, ok := inbound["padding_scheme"].([]any)
	if !ok || len(scheme) != 2 || scheme[0] != "request:1-10" {
		t.Fatalf("padding_scheme must be rendered verbatim, got %v", inbound["padding_scheme"])
	}

	node.Settings["padding_scheme"] = "request:1-10"
	config, err = singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render string scheme: %v", err)
	}
	if got := config["inbounds"].([]map[string]any)[0]["padding_scheme"]; got != "request:1-10" {
		t.Fatalf("string padding_scheme must be rendered verbatim, got %v", got)
	}

	for _, empty := range []any{"", []any{}, nil, 42} {
		node.Settings["padding_scheme"] = empty
		config, err = singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
		if err != nil {
			t.Fatalf("render empty scheme %v: %v", empty, err)
		}
		if _, has := config["inbounds"].([]map[string]any)[0]["padding_scheme"]; has {
			t.Fatalf("empty/invalid padding_scheme %v must be omitted", empty)
		}
	}
}

func TestRenderSOCKS(t *testing.T) {
	node := singbox.Node{
		ID:       61,
		Name:     "hk-socks",
		Protocol: singbox.ProtocolSocks,
		Port:     1080,
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}, {ID: 2, UUID: "uuid-2"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "socks" || inbound["tag"] != "socks-61" ||
		inbound["listen"] != "::" || inbound["listen_port"] != 1080 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	if users[0]["username"] != "u-1" || users[0]["password"] != "uuid-1" ||
		users[1]["username"] != "u-2" || users[1]["password"] != "uuid-2" {
		t.Fatalf("socks users must use u-<id> usernames and uuids as passwords, got %+v", users)
	}
	for _, absent := range []string{"method", "tls", "password"} {
		if _, has := inbound[absent]; has {
			t.Fatalf("socks inbound must not contain %q: %+v", absent, inbound)
		}
	}
}

func TestRenderHTTPPlain(t *testing.T) {
	node := singbox.Node{
		ID:       71,
		Name:     "hk-http",
		Protocol: singbox.ProtocolHTTP,
		Port:     8080,
		Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}, {ID: 2, UUID: "uuid-2"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "http" || inbound["tag"] != "http-71" ||
		inbound["listen"] != "::" || inbound["listen_port"] != 8080 {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	users := inbound["users"].([]map[string]any)
	if len(users) != 2 || users[0]["username"] != "u-1" || users[0]["password"] != "uuid-1" ||
		users[1]["username"] != "u-2" || users[1]["password"] != "uuid-2" {
		t.Fatalf("http users must use u-<id> usernames and uuids as passwords, got %+v", users)
	}
	if _, has := inbound["tls"]; has {
		t.Fatalf("a plaintext http proxy must not carry a tls block: %+v", inbound)
	}
}

func TestRenderHTTPTLS(t *testing.T) {
	node := singbox.Node{
		ID:       72,
		Protocol: singbox.ProtocolHTTP,
		Port:     8443,
		Settings: map[string]any{"tls": map[string]any{"server_name": "http.example.com"}},
		Secret: map[string]any{
			"certificate": "-----BEGIN CERTIFICATE-----\nline1\nline2\n-----END CERTIFICATE-----",
			"private_key": "-----BEGIN PRIVATE KEY-----\nkey1\n-----END PRIVATE KEY-----",
		},
		Users: []singbox.User{{ID: 7, UUID: "uuid-7"}},
	}
	config, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	inbound := config["inbounds"].([]map[string]any)[0]
	if inbound["type"] != "http" || inbound["tag"] != "http-72" {
		t.Fatalf("unexpected inbound: %+v", inbound)
	}
	tlsMap, ok := inbound["tls"].(map[string]any)
	if !ok || tlsMap["enabled"] != true || tlsMap["server_name"] != "http.example.com" {
		t.Fatalf("unexpected tls block: %+v", inbound["tls"])
	}
	certLines, ok := tlsMap["certificate"].([]string)
	if !ok || len(certLines) != 4 || certLines[1] != "line1" {
		t.Fatalf("certificate must be split into lines, got %v", tlsMap["certificate"])
	}
	keyLines, ok := tlsMap["key"].([]string)
	if !ok || len(keyLines) != 3 || keyLines[1] != "key1" {
		t.Fatalf("private key must be split into lines, got %v", tlsMap["key"])
	}
	// allow_insecure is a client-side-only setting and must not enter the inbound.
	if _, has := tlsMap["allow_insecure"]; has {
		t.Fatalf("allow_insecure must never enter the server inbound: %+v", tlsMap)
	}
}

func TestRenderMultipleNodesShape(t *testing.T) {
	nodes := []singbox.Node{
		{ID: 41, Protocol: singbox.ProtocolHysteria2, Port: 10001,
			Settings: map[string]any{"tls": map[string]any{"server_name": "hy2.example.com"}},
			Secret:   testTLSSecret,
			Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}}},
		{ID: 42, Protocol: singbox.ProtocolShadowsocks, Port: 10002,
			Settings: map[string]any{"cipher": singbox.SSMethod2022Aes256Gcm},
			Users:    []singbox.User{{ID: 2, UUID: "uuid-2"}}},
	}
	config, err := singbox.Render(testAppKey, nodes, nil, nil, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if singbox.ContractVersion == "" {
		t.Fatal("renderer contract version must be set")
	}
	inbounds := config["inbounds"].([]map[string]any)
	if len(inbounds) != 2 {
		t.Fatalf("expected 2 inbounds, got %d", len(inbounds))
	}
	if inbounds[0]["users"].([]map[string]any)[0]["password"] != "uuid-1" {
		t.Fatal("cross-node user leakage in inbounds")
	}
	if _, has := config["experimental"]; has {
		t.Fatalf("clash_api experiment must not be rendered: %+v", config["experimental"])
	}
	if config["route"].(map[string]any)["final"] != "direct" {
		t.Fatalf("unexpected route: %+v", config["route"])
	}

	if _, err := singbox.Render(testAppKey, []singbox.Node{{ID: 1, Protocol: "unknown", Port: 1}}, nil, nil, nil); err == nil {
		t.Fatal("unknown protocol must fail")
	}

	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round map[string]any
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatalf("config must be JSON serializable: %v", err)
	}
}

func TestRenderHysteria2AndAnyTLSRequireCompleteTLS(t *testing.T) {
	for _, proto := range []string{singbox.ProtocolHysteria2, singbox.ProtocolAnyTLS} {
		cases := []struct {
			name     string
			settings map[string]any
			secret   map[string]any
		}{
			{"missing all", nil, nil},
			{"missing server_name", nil, testTLSSecret},
			{"missing certificate", map[string]any{"tls": map[string]any{"server_name": "a.example.com"}}, map[string]any{"private_key": "k"}},
			{"missing private_key", map[string]any{"tls": map[string]any{"server_name": "a.example.com"}}, map[string]any{"certificate": "c"}},
		}
		for _, tc := range cases {
			t.Run(proto+"/"+tc.name, func(t *testing.T) {
				node := singbox.Node{
					ID: 99, Protocol: proto, Port: 8443,
					Settings: tc.settings,
					Secret:   tc.secret,
					Users:    []singbox.User{{ID: 1, UUID: "uuid-1"}},
				}
				_, err := singbox.Render(testAppKey, []singbox.Node{node}, nil, nil, nil)
				if !errors.Is(err, singbox.ErrUnrenderable) {
					t.Fatalf("%s %s must fail with ErrUnrenderable, got %v", proto, tc.name, err)
				}
			})
		}
	}
}
