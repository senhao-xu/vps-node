package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"time"

	"vps-node/internal/backup"
	"vps-node/internal/repo"
)

func RunOfflineNotifications(ctx context.Context, store *repo.Repo, key []byte, logger *slog.Logger) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := checkOfflineNotifications(ctx, store, key, notificationClient, logger); err != nil && ctx.Err() == nil {
				logger.Warn("offline notification check failed", "error", err)
			}
		}
	}
}

// Only successful offline deliveries need a recovery. Persist them so a
// normal panel restart does not repeat every active alert.
type deliveredAlerts struct {
	Generation string         `json:"generation"`
	Offline    map[int64]bool `json:"offline"`
}

func checkOfflineNotifications(ctx context.Context, store *repo.Repo, key []byte, client *http.Client, logger *slog.Logger) error {
	if !store.Maintenance.TryRLock() {
		return nil
	}
	settings, err := store.ListSettings(ctx)
	if err != nil {
		store.Maintenance.RUnlock()
		return err
	}
	threshold := time.Duration(settingInt(settings, settingServerOfflineAfter, 60, 1)) * time.Second
	now := store.CurrentTime()
	deviceGrace := max(threshold, 3*time.Minute)
	if deleted, cleanErr := store.ClearOfflineServerDevices(ctx, now.Add(-threshold), now.Add(-deviceGrace)); cleanErr != nil {
		logger.Warn("clear offline server devices failed", "error", cleanErr)
	} else if deleted > 0 {
		logger.Info("cleared stale online devices from offline servers", "deleted", deleted)
	}
	value := settings[settingOfflineDestination]
	if value == "" {
		store.Maintenance.RUnlock()
		return nil
	}
	servers, err := store.ListServers(ctx)
	store.Maintenance.RUnlock()
	if err != nil {
		return err
	}
	destination, err := decodeOfflineDestination(value, key)
	if err != nil {
		return err
	}
	var previous deliveredAlerts
	if saved := settings[settingOfflineDelivered]; saved != "" {
		if err := json.Unmarshal([]byte(saved), &previous); err != nil {
			return err
		}
	}
	generation := settings[backup.ConfigGenerationSetting]
	if previous.Generation != generation {
		previous.Offline = nil
	}
	next := deliveredAlerts{Generation: generation, Offline: make(map[int64]bool)}
	for _, server := range servers {
		if !server.OfflineNotify || server.Status == repo.ServerStatusDisabled || server.LastSeenAt == nil {
			continue
		}
		offline := effectiveServerStatus(server, threshold, now) == repo.ServerStatusOffline
		delivered := previous.Offline[server.ID]
		if offline != delivered {
			event := offlineEvent{ServerID: server.ID, ServerName: server.Name, LastSeenAt: server.LastSeenAt}
			if offline {
				event.Event = "offline"
				event.Text = fmt.Sprintf("服务器 %s 已离线，最后心跳 %s", server.Name, server.LastSeenAt.UTC().Format(time.RFC3339))
			} else {
				event.Event = "recovered"
				event.Text = fmt.Sprintf("服务器 %s 已恢复在线", server.Name)
			}
			if err := destination.send(ctx, client, event); err != nil {
				logger.Warn("server notification failed", "server_id", server.ID, "event", event.Event, "error", err)
			} else {
				delivered = offline
			}
		}
		if delivered {
			next.Offline[server.ID] = true
		}
	}
	if maps.Equal(previous.Offline, next.Offline) {
		return nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if !store.Maintenance.TryRLock() {
		return nil
	}
	defer store.Maintenance.RUnlock()
	// The destination can be replaced while a delivery is in flight.
	_, err = store.DB.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at)
		SELECT ?, ?, unixepoch()
		WHERE EXISTS(SELECT 1 FROM settings WHERE key=? AND value=?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		settingOfflineDelivered, string(raw), settingOfflineDestination, value)
	return err
}
