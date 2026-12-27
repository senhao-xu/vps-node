package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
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
	Generation string          `json:"generation"`
	Offline    map[int64]bool  `json:"offline"`
	Sent       map[string]bool `json:"sent,omitempty"`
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
	rules := parseAlertRules(settings[settingAlertRules])
	servers, err := store.ListServers(ctx)
	if err != nil {
		store.Maintenance.RUnlock()
		return err
	}
	var certs []repo.TLSCertificate
	if rules.CertExpiryDays > 0 {
		certs, err = store.ListTLSCertificates(ctx)
		if err != nil {
			store.Maintenance.RUnlock()
			return err
		}
	}
	var users []repo.User
	if rules.UserQuotaExhausted {
		users, err = store.ListUsersAll(ctx)
		if err != nil {
			store.Maintenance.RUnlock()
			return err
		}
	}
	type serverTrafficSnapshot struct {
		server     repo.Server
		cycleStart time.Time
		used       int64
	}
	var trafficSnaps []serverTrafficSnapshot
	failedUsageServers := map[int64]bool{}
	if rules.ServerTrafficThreshold > 0 {
		for _, srv := range servers {
			if srv.Status == repo.ServerStatusDisabled || srv.TrafficLimitBytes <= 0 {
				continue
			}
			_, _, used, usageErr := store.ServerMonthlyUsage(ctx, srv, now)
			if usageErr != nil {
				logger.Warn("load server monthly usage for alert failed", "server_id", srv.ID, "error", usageErr)
				failedUsageServers[srv.ID] = true
				continue
			}
			trafficSnaps = append(trafficSnaps, serverTrafficSnapshot{
				server:     srv,
				cycleStart: repo.ServerCycleStart(now, srv.TrafficResetDay),
				used:       used,
			})
		}
	}
	health, err := healthAlerts(ctx, store)
	if err != nil {
		store.Maintenance.RUnlock()
		return err
	}
	var bursts []offlineEvent
	if rules.SubscriptionBurst {
		bursts, err = subscriptionAlerts(ctx, store, now)
		if err != nil {
			store.Maintenance.RUnlock()
			return err
		}
	}
	store.Maintenance.RUnlock()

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
		previous.Sent = nil
	}
	if previous.Offline == nil {
		previous.Offline = map[int64]bool{}
	}
	if previous.Sent == nil {
		previous.Sent = map[string]bool{}
	}
	next := deliveredAlerts{
		Generation: generation,
		Offline:    make(map[int64]bool),
		Sent:       make(map[string]bool),
	}

	if rules.ServerOffline {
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
	}

	sendOnce := func(dedupKey string, event offlineEvent) {
		if previous.Sent[dedupKey] {
			next.Sent[dedupKey] = true
			return
		}
		if err := destination.send(ctx, client, event); err != nil {
			logger.Warn("alert notification failed", "event", event.Event, "key", dedupKey, "error", err)
			return
		}
		next.Sent[dedupKey] = true
	}

	for _, event := range bursts {
		sendOnce(fmt.Sprintf("subscription_burst:%d", event.ResourceID), event)
	}
	for _, event := range health {
		key := fmt.Sprintf("node_down:%d", event.ResourceID)
		if event.Event == "node_down" {
			sendOnce(key, event)
		} else if previous.Sent[key] {
			if err := destination.send(ctx, client, event); err != nil {
				logger.Warn("node recovery notification failed", "node_id", event.ResourceID, "error", err)
				next.Sent[key] = true
			}
		}
	}

	// Server monthly traffic quota threshold & exhaustion alerts.
	if rules.ServerTrafficThreshold > 0 {
		// Preserve persisted dedup keys for any server whose monthly usage
		// query failed transiently so the next tick does not re-spam alerts.
		for id := range failedUsageServers {
			warnPrefix := fmt.Sprintf("server_traffic_warning:%d:", id)
			exhaustPrefix := fmt.Sprintf("server_traffic_exhausted:%d:", id)
			for key := range previous.Sent {
				if strings.HasPrefix(key, warnPrefix) || strings.HasPrefix(key, exhaustPrefix) {
					next.Sent[key] = true
				}
			}
		}
		for _, snap := range trafficSnaps {
			pct := float64(snap.used) * 100 / float64(snap.server.TrafficLimitBytes)
			if pct < float64(rules.ServerTrafficThreshold) {
				continue
			}
			if pct >= 100 {
				key := fmt.Sprintf("server_traffic_exhausted:%d:%d", snap.server.ID, snap.cycleStart.Unix())
				sendOnce(key, offlineEvent{
					Event:      "server_traffic_exhausted",
					ServerID:   snap.server.ID,
					ServerName: snap.server.Name,
					Text:       fmt.Sprintf("服务器 %s 本周期流量已达上限（%.1f%%）", snap.server.Name, pct),
				})
			} else {
				key := fmt.Sprintf("server_traffic_warning:%d:%d:%d", snap.server.ID, snap.cycleStart.Unix(), rules.ServerTrafficThreshold)
				sendOnce(key, offlineEvent{
					Event:      "server_traffic_warning",
					ServerID:   snap.server.ID,
					ServerName: snap.server.Name,
					Text:       fmt.Sprintf("服务器 %s 本周期流量已达 %.1f%%（阈值 %d%%）", snap.server.Name, pct, rules.ServerTrafficThreshold),
				})
			}
		}
	}

	// Server billing expiry reminders.
	if rules.ServerExpiryDays > 0 {
		horizon := now.Add(time.Duration(rules.ServerExpiryDays) * 24 * time.Hour)
		for _, server := range servers {
			if server.Status == repo.ServerStatusDisabled || server.ExpiresAt == nil || server.ExpiresAt.After(horizon) {
				continue
			}
			dedupKey := fmt.Sprintf("server_expiring:%d:%d", server.ID, server.ExpiresAt.Unix())
			daysLeft := int(server.ExpiresAt.Sub(now).Hours() / 24)
			var text string
			if !server.ExpiresAt.After(now) {
				text = fmt.Sprintf("服务器 %s 已到期（到期日 %s），请及时续费", server.Name, server.ExpiresAt.UTC().Format("2006-01-02"))
			} else {
				text = fmt.Sprintf("服务器 %s 将于 %s 到期（约剩 %d 天），请注意续费", server.Name, server.ExpiresAt.UTC().Format("2006-01-02"), max(daysLeft, 1))
			}
			sendOnce(dedupKey, offlineEvent{
				Event:      "server_expiring",
				ServerID:   server.ID,
				ServerName: server.Name,
				Text:       text,
			})
		}
	}

	// TLS certificate expiry reminders.
	if rules.CertExpiryDays > 0 {
		horizon := now.Add(time.Duration(rules.CertExpiryDays) * 24 * time.Hour)
		for _, cert := range certs {
			if cert.NotAfter.After(horizon) {
				continue
			}
			dedupKey := fmt.Sprintf("cert_expiring:%d:%d", cert.ID, cert.NotAfter.Unix())
			daysLeft := int(cert.NotAfter.Sub(now).Hours() / 24)
			var text string
			if !cert.NotAfter.After(now) {
				text = fmt.Sprintf("TLS 证书「%s」已过期（%s），请尽快更新并同步节点", cert.Name, cert.NotAfter.UTC().Format("2006-01-02"))
			} else {
				text = fmt.Sprintf("TLS 证书「%s」将于 %s 过期（约剩 %d 天），请尽快更新", cert.Name, cert.NotAfter.UTC().Format("2006-01-02"), max(daysLeft, 1))
			}
			sendOnce(dedupKey, offlineEvent{
				Event:      "cert_expiring",
				ResourceID: cert.ID,
				Resource:   cert.Name,
				Text:       text,
			})
		}
	}

	// User quota exhaustion alerts.
	if rules.UserQuotaExhausted {
		for _, u := range users {
			if u.EffectiveStatus(now) != repo.UserStatusActive || u.TransferEnable <= 0 || u.UsedBytes() < u.TransferEnable {
				continue
			}
			dedupKey := fmt.Sprintf("user_quota:%d:%d:%d", u.ID, u.ResetCount, u.TransferEnable)
			sendOnce(dedupKey, offlineEvent{
				Event:      "user_quota_exhausted",
				ResourceID: u.ID,
				Resource:   u.Username,
				Text:       fmt.Sprintf("用户 %s 流量配额已耗尽，节点访问已暂停", u.Username),
			})
		}
	}

	if maps.Equal(previous.Offline, next.Offline) && maps.Equal(previous.Sent, next.Sent) {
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

func healthAlerts(ctx context.Context, store *repo.Repo) ([]offlineEvent, error) {
	rows, err := store.DB.QueryContext(ctx, `SELECT n.id,n.name,n.server_id,h.down,h.error FROM node_health h JOIN nodes n ON n.id=h.node_id
 JOIN servers s ON s.id=n.server_id WHERE h.notify=1 AND h.checked_at>0 AND n.status='active' AND s.status='active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var alerts []offlineEvent
	for rows.Next() {
		var e offlineEvent
		var down bool
		var reason string
		if err := rows.Scan(&e.ResourceID, &e.Resource, &e.ServerID, &down, &reason); err != nil {
			return nil, err
		}
		if down {
			e.Event = "node_down"
			e.Text = fmt.Sprintf("节点「%s」健康检查异常 %s", e.Resource, reason)
		} else {
			e.Event = "node_recovered"
			e.Text = fmt.Sprintf("节点「%s」健康检查已恢复正常", e.Resource)
		}
		alerts = append(alerts, e)
	}
	return alerts, rows.Err()
}

func subscriptionAlerts(ctx context.Context, store *repo.Repo, now time.Time) ([]offlineEvent, error) {
	rows, err := store.DB.QueryContext(ctx, `SELECT a.user_id,u.username,count(*) FROM subscription_access a
 JOIN users u ON u.id=a.user_id WHERE a.at>=? GROUP BY a.user_id HAVING count(*)>=?`, now.Unix()-60, accessBurst)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var alerts []offlineEvent
	for rows.Next() {
		e := offlineEvent{Event: "subscription_burst"}
		var count int
		if err := rows.Scan(&e.ResourceID, &e.Resource, &count); err != nil {
			return nil, err
		}
		e.Text = fmt.Sprintf("用户「%s」最近一分钟请求订阅 %d 次", e.Resource, count)
		alerts = append(alerts, e)
	}
	return alerts, rows.Err()
}
