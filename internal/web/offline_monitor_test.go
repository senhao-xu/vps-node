package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

func TestOfflineMonitorClearsStaleDevicesWithoutWebhook(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	store := repo.New(d.DB)

	s1, err := store.CreateServer(ctx, "srv-offline", repo.ServerStatusActive)
	if err != nil {
		t.Fatal(err)
	}
	a1, err := store.CreateAgent(ctx, s1, "key-hash-off", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	n1, err := store.CreateNode(ctx, repo.NewNode{
		ServerID: s1, Address: "1.1.1.1", Name: "n1", Protocol: "vless", Port: 443, ProtocolSettings: "{}", Rate: 1, Tags: "[]",
	})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := store.CreateUser(ctx, repo.NewUser{UUID: "u-off-mon", Username: "offmon", TokenHash: "th-off-mon"})
	if err != nil {
		t.Fatal(err)
	}

	if err := store.AuthorizeUserNode(ctx, u1, n1); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if err := store.RecordHeartbeat(ctx, a1, s1, "1.0", 1, 1, 1, 10, now.Add(-5*time.Minute), "", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.IngestDeviceBatch(ctx, a1, 1, s1, []repo.NewOnlineDevice{
		{UserID: u1, NodeID: n1, IP: "198.51.100.8", Online: 1},
	}, map[int64]int{u1: 1}, now.Unix()); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := checkOfflineNotifications(ctx, store, make([]byte, 32), http.DefaultClient, logger); err != nil {
		t.Fatalf("checkOfflineNotifications: %v", err)
	}

	u, err := store.GetUser(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if u.OnlineCount != 0 {
		t.Fatalf("offline server's stale online_count must be cleared, got %d", u.OnlineCount)
	}
	if devices, err := store.ListDevicesByUser(ctx, u1); err != nil || len(devices) != 0 {
		t.Fatalf("offline server's stale online_devices must be cleared, got %+v err=%v", devices, err)
	}
}

func TestAlertMonitorFiresExpandedScenariosOncePerCycle(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	store := repo.New(d.DB)
	now := time.Now().UTC()
	store.Now = func() time.Time { return now }
	appKey := make([]byte, 32)

	var received []offlineEvent
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev offlineEvent
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received = append(received, ev)
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	// Store encoded webhook destination directly using hook.URL (bypassing public-IP guard via direct encode helper test client).
	rawDest, _ := json.Marshal(offlineDestination{Channel: "webhook", WebhookURL: hook.URL})
	// Reuse offlineDestination.encode format: "webhook:<base64(encrypt)>"
	encodedDest, err := (offlineDestination{Channel: "webhook", WebhookURL: "https://hooks.example.com/alert"}).encode(appKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDest
	// Intercept requests in client transport so we deliver to our local test hook.
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = hook.Listener.Addr().String()
			return http.DefaultTransport.RoundTrip(cloned)
		}),
	}
	rulesJSON, _ := json.Marshal(alertRules{
		ServerOffline:          true,
		ServerTrafficThreshold: 80,
		ServerExpiryDays:       7,
		CertExpiryDays:         14,
		UserQuotaExhausted:     true,
	})
	if err := store.SetSettings(ctx, map[string]string{
		settingOfflineDestination: encodedDest,
		settingAlertRules:         string(rulesJSON),
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Server with 85% monthly traffic + expiring in 3 days.
	s1, err := store.CreateServer(ctx, "hk-01", repo.ServerStatusActive)
	if err != nil {
		t.Fatal(err)
	}
	exp := now.Add(3 * 24 * time.Hour)
	if _, err := store.UpdateServerAndBump(ctx, s1, "hk-01", repo.ServerStatusActive, repo.ServerInventory{
		TrafficLimitBytes: 1000,
		TrafficResetDay:   1,
		TrafficAccounting: "sum",
		ExpiresAt:         &exp,
	}); err != nil {
		t.Fatal(err)
	}
	todayUTC := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Unix()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO server_traffic_daily (server_id, day, u, d) VALUES (?, ?, 450, 400)`, s1, todayUTC); err != nil {
		t.Fatal(err)
	}

	// 2. TLS certificate expiring in 5 days.
	if _, err := store.CreateTLSCertificate(ctx, repo.NewTLSCertificate{
		Name:      "wildcard.example.com",
		Domains:   []string{"*.example.com"},
		Issuer:    "Test CA",
		NotBefore: now.Add(-30 * 24 * time.Hour),
		NotAfter:  now.Add(5 * 24 * time.Hour),
		CertEnc:   []byte("c"),
		KeyEnc:    []byte("k"),
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Active user with exhausted quota.
	u1, err := store.CreateUser(ctx, repo.NewUser{
		UUID: "u-quota-1", Username: "quotauser", TokenHash: "th-q1", TransferEnable: 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddUserUsedBytes(ctx, u1, 300, 250); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := checkOfflineNotifications(ctx, store, appKey, client, logger); err != nil {
		t.Fatalf("first check: %v", err)
	}
	seenEvents := map[string]int{}
	for _, ev := range received {
		seenEvents[ev.Event]++
	}
	for _, want := range []string{"server_traffic_warning", "server_expiring", "cert_expiring", "user_quota_exhausted"} {
		if seenEvents[want] != 1 {
			t.Fatalf("expected event %q once, got counts=%+v", want, seenEvents)
		}
	}

	// Second pass must be completely deduplicated.
	received = nil
	if err := checkOfflineNotifications(ctx, store, appKey, client, logger); err != nil {
		t.Fatalf("second check: %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("expected 0 duplicate alerts on second pass, got %+v", received)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
