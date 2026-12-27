package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/secrets"
	"vps-node/internal/subscription"
)

// Local settings stay with the destination panel across business restores.
const (
	settingOfflineDestination = "local.offline_destination"
	settingOfflineDelivered   = "local.offline_delivered"
	settingAlertRules         = "alert.rules"
)

type alertRules struct {
	SubscriptionBurst      bool `json:"subscription_burst"`
	ServerOffline          bool `json:"server_offline"`
	ServerTrafficThreshold int  `json:"server_traffic_threshold"`
	ServerExpiryDays       int  `json:"server_expiry_days"`
	CertExpiryDays         int  `json:"cert_expiry_days"`
	UserQuotaExhausted     bool `json:"user_quota_exhausted"`
}

func defaultAlertRules() alertRules {
	return alertRules{
		ServerOffline:          true,
		ServerTrafficThreshold: 80,
		ServerExpiryDays:       7,
		CertExpiryDays:         14,
		UserQuotaExhausted:     false,
	}
}

func parseAlertRules(raw string) alertRules {
	rules := defaultAlertRules()
	if strings.TrimSpace(raw) == "" {
		return rules
	}
	_ = json.Unmarshal([]byte(raw), &rules)
	return rules
}

func (r alertRules) validate() error {
	if r.ServerTrafficThreshold != 0 && (r.ServerTrafficThreshold < 50 || r.ServerTrafficThreshold > 100) {
		return errValidation("服务器月流量告警阈值须为 0（关闭）或 50–100 之间的整数")
	}
	if r.ServerExpiryDays < 0 || r.ServerExpiryDays > 90 {
		return errValidation("服务器续费提醒天数须为 0–90 之间的整数")
	}
	if r.CertExpiryDays < 0 || r.CertExpiryDays > 90 {
		return errValidation("证书到期提醒天数须为 0–90 之间的整数")
	}
	return nil
}

type offlineDestination struct {
	Channel    string `json:"channel"`
	WebhookURL string `json:"webhook_url,omitempty"`
	BotToken   string `json:"bot_token,omitempty"`
	ChatID     string `json:"chat_id,omitempty"`
}

var botTokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func (d offlineDestination) encode(key []byte) (string, error) {
	switch d.Channel {
	case "off":
		return "", nil
	case "webhook":
		d.BotToken, d.ChatID = "", ""
		d.WebhookURL = strings.TrimSpace(d.WebhookURL)
		u, err := url.Parse(d.WebhookURL)
		if err != nil || len(d.WebhookURL) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", errValidation("请填写有效的公网 HTTPS Webhook 地址")
		}
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && subscription.IsPrivateOrSpecialIP(ip) {
			return "", errValidation("Webhook 需要使用公网地址")
		}
	case "telegram":
		d.WebhookURL = ""
		d.BotToken = strings.TrimSpace(d.BotToken)
		d.ChatID = strings.TrimSpace(d.ChatID)
		if len(d.BotToken) > 256 || !botTokenPattern.MatchString(d.BotToken) || d.ChatID == "" || len(d.ChatID) > 128 {
			return "", errValidation("请填写有效的 Telegram Bot Token 和 Chat ID")
		}
	default:
		return "", errValidation("请选择离线通知渠道")
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	ciphertext, err := secrets.Encrypt(key, raw)
	if err != nil {
		return "", err
	}
	return d.Channel + ":" + base64.StdEncoding.EncodeToString(ciphertext), nil
}

func offlineChannel(value string) string {
	channel, _, ok := strings.Cut(value, ":")
	if !ok {
		return "off"
	}
	return channel
}

func decodeOfflineDestination(value string, key []byte) (offlineDestination, error) {
	var d offlineDestination
	_, encoded, _ := strings.Cut(value, ":")
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return d, err
	}
	raw, err := secrets.Decrypt(key, ciphertext)
	if err != nil {
		return d, err
	}
	err = json.Unmarshal(raw, &d)
	return d, err
}

type offlineEvent struct {
	Event      string     `json:"event"`
	ServerID   int64      `json:"server_id,omitempty"`
	ServerName string     `json:"server_name,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	ResourceID int64      `json:"resource_id,omitempty"`
	Resource   string     `json:"resource,omitempty"`
	Text       string     `json:"text"`
}

// Check actual dial addresses as well as URL literals. Never forward a
// notification (or a bot token) to a redirect target.
func checkNotificationAddress(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || subscription.IsPrivateOrSpecialIP(addr.Addr()) {
		return errors.New("non-public notification address")
	}
	return nil
}

var notificationClient = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{DialContext: (&net.Dialer{Control: checkNotificationAddress}).DialContext},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (d offlineDestination) send(ctx context.Context, client *http.Client, event offlineEvent) error {
	endpoint := d.WebhookURL
	var payload any = event
	if d.Channel == "telegram" {
		endpoint = "https://api.telegram.org/bot" + d.BotToken + "/sendMessage"
		payload = map[string]string{"chat_id": d.ChatID, "text": event.Text}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid notification endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// HTTP errors may include the endpoint and its credentials.
		return errors.New("notification request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notification HTTP status %d", resp.StatusCode)
	}
	if d.Channel == "telegram" {
		var result struct {
			OK bool `json:"ok"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result) != nil || !result.OK {
			return errors.New("telegram did not confirm delivery")
		}
	}
	return nil
}

func (h *Handler) handleOfflineTest(w http.ResponseWriter, r *http.Request) {
	value, err := h.repo.GetSettingOr(r.Context(), settingOfflineDestination, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	if value == "" {
		writeErr(w, errValidation("请先保存通知渠道"))
		return
	}
	d, err := decodeOfflineDestination(value, h.appKey)
	if err != nil {
		writeErr(w, errInternal("通知配置读取失败，请重新保存"))
		return
	}
	if err := d.send(r.Context(), notificationClient, offlineEvent{Event: "test", Text: "vps-node 离线通知测试"}); err != nil {
		writeErr(w, errUnavailable("发送失败，请检查网络和已保存的通知配置"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
