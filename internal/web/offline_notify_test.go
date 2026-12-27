package web_test

import (
	"net/http"
	"testing"
)

func TestOfflineNotificationSettingsLifecycleAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	// Default channel is "off" and testing before configuring fails with 422.
	resp, body := e.do(t, "GET", "/api/settings", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get settings: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["offline_notification_channel"]; got != "off" {
		t.Fatalf("default offline_notification_channel = %v, want off", got)
	}
	resp, body = e.do(t, "POST", "/api/settings/offline-notification/test", nil, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("test when off: expected 422 validation, got %d %s", resp.StatusCode, body)
	}

	// Reject invalid destinations (non-HTTPS, private IP, malformed Telegram token, unknown channel).
	badInputs := []map[string]any{
		{"channel": "webhook", "webhook_url": "http://hooks.example.com/alert"},
		{"channel": "webhook", "webhook_url": "https://127.0.0.1/alert"},
		{"channel": "webhook", "webhook_url": "https://10.0.0.1/alert"},
		{"channel": "telegram", "bot_token": "invalid-token", "chat_id": "12345"},
		{"channel": "telegram", "bot_token": "123456:ABC-DEF", "chat_id": ""},
		{"channel": "sms"},
	}
	for _, input := range badInputs {
		resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"offline_notification": input}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("bad input %+v: expected 422 validation, got %d %s", input, resp.StatusCode, body)
		}
	}

	// Save Telegram notification; secrets must never be echoed in GET /api/settings.
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"offline_notification": map[string]any{
			"channel":   "telegram",
			"bot_token": "123456789:AAH_testToken-01",
			"chat_id":   "-1001234567890",
		},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save telegram: %d %s", resp.StatusCode, body)
	}
	if got := jsonMap(t, body)["offline_notification_channel"]; got != "telegram" {
		t.Fatalf("saved channel = %v, want telegram", got)
	}
	if _, leaked := jsonMap(t, body)["offline_notification"]; leaked {
		t.Fatalf("response must not echo offline_notification secrets: %s", body)
	}

	// Partial update omitting offline_notification must preserve the saved channel.
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"server_offline_after_seconds": 90}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("partial update: %d %s", resp.StatusCode, body)
	}
	s := jsonMap(t, body)
	if s["offline_notification_channel"] != "telegram" || s["server_offline_after_seconds"].(float64) != 90 {
		t.Fatalf("partial update altered offline notification: %s", body)
	}

	// Switch to webhook, then disable.
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"offline_notification": map[string]any{
			"channel":     "webhook",
			"webhook_url": "https://hooks.example.com/vps-node",
		},
	}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["offline_notification_channel"] != "webhook" {
		t.Fatalf("save webhook: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"offline_notification": map[string]any{"channel": "off"},
	}, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["offline_notification_channel"] != "off" {
		t.Fatalf("disable notification: %d %s", resp.StatusCode, body)
	}
}
