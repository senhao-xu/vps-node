package config_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/config"
)

const validAppKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writePanelConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "panel.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadPanelFromDefaults(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", validAppKey)

	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Listen != ":8080" {
		t.Fatalf("expected default listen :8080, got %s", cfg.Listen)
	}
	if cfg.DBPath != "data/panel.db" {
		t.Fatalf("expected default db path, got %s", cfg.DBPath)
	}
	if cfg.Retention.AggregateDays != 90 {
		t.Fatalf("unexpected retention defaults: %+v", cfg.Retention)
	}
	if cfg.Retention.MaxTrafficRecords != 5_000_000 {
		t.Fatalf("unexpected storage cap defaults: %+v", cfg.Retention)
	}
	if len(cfg.AppKey()) != 32 {
		t.Fatalf("expected 32-byte app key, got %d", len(cfg.AppKey()))
	}
}

func TestLoadPanelFromFile(t *testing.T) {
	path := writePanelConfig(t, `
listen: ":9090"
db_path: /tmp/panel.db
log_level: debug
app_key: `+validAppKey+`
retention:
  aggregate_days: 180
  max_traffic_records: 0
`)

	cfg, err := config.LoadPanel(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Listen != ":9090" || cfg.DBPath != "/tmp/panel.db" || cfg.LogLevel != "debug" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.Retention.AggregateDays != 180 {
		t.Fatalf("unexpected retention: %+v", cfg.Retention)
	}
	if cfg.Retention.MaxTrafficRecords != 0 {
		t.Fatalf("unexpected storage caps: %+v", cfg.Retention)
	}
}

func TestLoadPanelEnvOverridesFile(t *testing.T) {
	path := writePanelConfig(t, "listen: \":9090\"\napp_key: "+validAppKey+"\n")
	t.Setenv("PANEL_LISTEN", ":7070")

	cfg, err := config.LoadPanel(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Listen != ":7070" {
		t.Fatalf("expected env override :7070, got %s", cfg.Listen)
	}
}

func TestLoadPanelOptionalAdminCredentials(test *testing.T) {
	test.Setenv("PANEL_ADMIN_USER", "")
	test.Setenv("PANEL_ADMIN_PASSWORD", "")
	defaults, err := config.LoadPanel("")
	if err != nil || defaults.Admin.Password != "" {
		test.Fatalf("unexpected default admin credentials: %v", err)
	}
	path := writePanelConfig(test, "admin:\n  username: owner\n  password: file-pass\n")
	fromFile, err := config.LoadPanel(path)
	if err != nil || fromFile.Admin.Username != "owner" || fromFile.Admin.Password != "file-pass" {
		test.Fatalf("file credentials not honored: %v", err)
	}
	test.Setenv("PANEL_ADMIN_USER", "operator")
	test.Setenv("PANEL_ADMIN_PASSWORD", "env-pass")
	fromEnv, err := config.LoadPanel(path)
	if err != nil || fromEnv.Admin.Username != "operator" || fromEnv.Admin.Password != "env-pass" {
		test.Fatalf("env credentials did not override file: %v", err)
	}
}

func TestLoadPanelMissingAppKey(t *testing.T) {
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load without app_key should succeed, got: %v", err)
	}
	if len(cfg.AppKey()) != 0 {
		t.Fatalf("expected empty app key before resolution, got %d bytes", len(cfg.AppKey()))
	}
	if cfg.AppKeySource() != "" {
		t.Fatalf("expected empty app key source, got %q", cfg.AppKeySource())
	}
}

func TestLoadPanelBadAppKey(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", "not-hex")
	if _, err := config.LoadPanel(""); err == nil {
		t.Fatal("expected error for bad app_key")
	}
}

func TestLoadPanelShortAppKey(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", "aabbccdd")
	if _, err := config.LoadPanel(""); err == nil {
		t.Fatal("expected error for short app_key")
	}
}

func TestLoadPanelInvalidLogLevel(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", validAppKey)
	t.Setenv("PANEL_LOG_LEVEL", "verbose")
	if _, err := config.LoadPanel(""); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}

func TestLoadPanelTrustedProxies(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", validAppKey)

	// Default is empty.
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load default: %v", err)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Fatalf("expected empty default trusted proxies, got %v", cfg.TrustedProxies)
	}

	// File config.
	path := writePanelConfig(t, "trusted_proxies:\n  - 127.0.0.1\n  - 172.16.0.0/12\n")
	cfg, err = config.LoadPanel(path)
	if err != nil {
		t.Fatalf("load file: %v", err)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0] != "127.0.0.1" || cfg.TrustedProxies[1] != "172.16.0.0/12" {
		t.Fatalf("unexpected file trusted proxies: %v", cfg.TrustedProxies)
	}

	// Env override.
	t.Setenv("PANEL_TRUSTED_PROXIES", "10.0.0.0/8, ::1 , 192.168.1.1")
	cfg, err = config.LoadPanel(path)
	if err != nil {
		t.Fatalf("load env: %v", err)
	}
	if len(cfg.TrustedProxies) != 3 || cfg.TrustedProxies[0] != "10.0.0.0/8" || cfg.TrustedProxies[1] != "::1" || cfg.TrustedProxies[2] != "192.168.1.1" {
		t.Fatalf("unexpected env trusted proxies: %v", cfg.TrustedProxies)
	}

	// Invalid entry rejected.
	t.Setenv("PANEL_TRUSTED_PROXIES", "10.0.0.0/8,not-an-ip")
	if _, err := config.LoadPanel(""); err == nil {
		t.Fatal("expected error for invalid PANEL_TRUSTED_PROXIES entry")
	}
	t.Setenv("PANEL_TRUSTED_PROXIES", "10.0.0.0/99")
	if _, err := config.LoadPanel(""); err == nil {
		t.Fatal("expected error for invalid PANEL_TRUSTED_PROXIES CIDR")
	}
}

func TestLoadPanelAppKeySources(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", validAppKey)
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AppKeySource() != "env" {
		t.Fatalf("expected env source, got %q", cfg.AppKeySource())
	}
}

func TestLoadPanelAppKeyFromFile(t *testing.T) {
	path := writePanelConfig(t, "app_key: "+validAppKey+"\n")
	cfg, err := config.LoadPanel(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AppKeySource() != "file" {
		t.Fatalf("expected file source, got %q", cfg.AppKeySource())
	}
}

func TestResolveAppKeyGeneratesAndPersists(t *testing.T) {
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var persisted string
	err = cfg.ResolveAppKey(context.Background(),
		func(context.Context) (string, error) { return "", nil },
		func(_ context.Context, value string) error { persisted = value; return nil },
	)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.AppKeySource() != "auto" {
		t.Fatalf("expected auto source, got %q", cfg.AppKeySource())
	}
	if len(cfg.AppKey()) != 32 {
		t.Fatalf("expected 32-byte key, got %d", len(cfg.AppKey()))
	}
	decoded, err := hex.DecodeString(persisted)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("persisted value not valid 32-byte hex: %v", err)
	}
	if !bytes.Equal(decoded, cfg.AppKey()) {
		t.Fatal("persisted key does not match resolved key")
	}
}

func TestResolveAppKeyUsesPersisted(t *testing.T) {
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	setCalled := false
	err = cfg.ResolveAppKey(context.Background(),
		func(context.Context) (string, error) { return validAppKey, nil },
		func(context.Context, string) error { setCalled = true; return nil },
	)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.AppKeySource() != "database" {
		t.Fatalf("expected database source, got %q", cfg.AppKeySource())
	}
	if setCalled {
		t.Fatal("set must not be called when a persisted key exists")
	}
	want, _ := hex.DecodeString(validAppKey)
	if !bytes.Equal(want, cfg.AppKey()) {
		t.Fatal("resolved key does not match persisted key")
	}
}

func TestResolveAppKeySkipsWhenConfigured(t *testing.T) {
	t.Setenv("PANEL_APP_KEY", validAppKey)
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	called := false
	err = cfg.ResolveAppKey(context.Background(),
		func(context.Context) (string, error) { called = true; return "", nil },
		func(context.Context, string) error { called = true; return nil },
	)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if called {
		t.Fatal("get/set must not be called when key comes from env")
	}
	if cfg.AppKeySource() != "env" {
		t.Fatalf("expected env source, got %q", cfg.AppKeySource())
	}
}

func TestResolveAppKeyRejectsBadPersisted(t *testing.T) {
	cfg, err := config.LoadPanel("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	err = cfg.ResolveAppKey(context.Background(),
		func(context.Context) (string, error) { return "not-hex", nil },
		func(context.Context, string) error { return nil },
	)
	if err == nil {
		t.Fatal("expected error for invalid persisted key")
	}
}

func writeAgentConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadAgentFromFile(t *testing.T) {
	path := writeAgentConfig(t, `
panel_url: https://panel.example.com
agent_key: secret-key
server_id: 3
log_level: warn
heartbeat_interval: 15
sync_interval: 45
traffic_interval: 120
`)

	cfg, err := config.LoadAgent(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.PanelURL != "https://panel.example.com" || cfg.AgentKey != "secret-key" || cfg.ServerID != 3 || cfg.LogLevel != "warn" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.HeartbeatInterval.Seconds() != 15 || cfg.SyncInterval.Seconds() != 45 || cfg.TrafficInterval.Seconds() != 120 {
		t.Fatalf("unexpected intervals: %+v", cfg)
	}
}

func TestLoadAgentDefaults(t *testing.T) {
	path := writeAgentConfig(t, "panel_url: https://p.example.com\nagent_key: k\nserver_id: 1\n")

	cfg, err := config.LoadAgent(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HeartbeatInterval.Seconds() != 30 || cfg.SyncInterval.Seconds() != 30 || cfg.TrafficInterval.Seconds() != 60 {
		t.Fatalf("unexpected interval defaults: %+v", cfg)
	}
}

func TestLoadAgentEnvOverrides(t *testing.T) {
	path := writeAgentConfig(t, "panel_url: https://p.example.com\nagent_key: k\nserver_id: 1\n")
	t.Setenv("AGENT_SERVER_ID", "9")
	t.Setenv("AGENT_KEY", "env-key")

	cfg, err := config.LoadAgent(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.ServerID != 9 || cfg.AgentKey != "env-key" {
		t.Fatalf("unexpected env override: %+v", cfg)
	}
}

func TestLoadAgentMissingFields(t *testing.T) {
	if _, err := config.LoadAgent(""); err == nil {
		t.Fatal("expected error for missing agent config file")
	}

	path := writeAgentConfig(t, "panel_url: https://p.example.com\nagent_key: k\nserver_id: 0\n")
	if _, err := config.LoadAgent(path); err == nil {
		t.Fatal("expected error for zero server_id")
	}

	path = writeAgentConfig(t, "panel_url: https://p.example.com\nserver_id: 1\n")
	if _, err := config.LoadAgent(path); err == nil {
		t.Fatal("expected error for missing agent_key")
	}
}

func TestLoadAgentIntervalEnvOverrides(t *testing.T) {
	path := writeAgentConfig(t, "panel_url: https://p.example.com\nagent_key: k\nserver_id: 1\n")
	t.Setenv("AGENT_HEARTBEAT_INTERVAL", "45")
	t.Setenv("AGENT_SYNC_INTERVAL", "40")
	t.Setenv("AGENT_TRAFFIC_INTERVAL", "90")

	cfg, err := config.LoadAgent(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HeartbeatInterval != 45*time.Second || cfg.SyncInterval != 40*time.Second || cfg.TrafficInterval != 90*time.Second {
		t.Fatalf("unexpected intervals: %+v", cfg)
	}
}

func TestLoadAgentRejectsInvalidIntervalEnv(t *testing.T) {
	path := writeAgentConfig(t, "panel_url: https://p.example.com\nagent_key: k\nserver_id: 1\n")
	for _, env := range []string{"AGENT_HEARTBEAT_INTERVAL", "AGENT_SYNC_INTERVAL", "AGENT_TRAFFIC_INTERVAL"} {
		for _, value := range []string{"abc", "0", "-5"} {
			t.Setenv(env, value)
			if _, err := config.LoadAgent(path); err == nil {
				t.Fatalf("%s=%q must fail config load", env, value)
			}
		}
		t.Setenv(env, "")
	}
}
