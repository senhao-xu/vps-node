package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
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
