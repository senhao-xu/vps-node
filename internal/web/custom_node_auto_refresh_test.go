package web_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCustomNodeAutoRefreshCRUDAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	// Subscription create with auto-refresh enabled and explicit interval.
	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name":                          "sub-auto-crud",
		"source_type":                   "subscription",
		"content":                       "https://sub.example.com/feed",
		"auto_refresh_enabled":          true,
		"auto_refresh_interval_minutes": 180,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sub: %d %s", resp.StatusCode, body)
	}
	created := jsonMap(t, body)
	if created["auto_refresh_enabled"] != true || created["auto_refresh_interval_minutes"].(float64) != 180 {
		t.Fatalf("unexpected auto-refresh fields on create: %s", body)
	}
	subID := int64(created["id"].(float64))

	// Seed cache + traffic, then toggle/update auto-refresh: cache must survive.
	if err := e.repo.UpdateCustomNodeCache(context.Background(), subID, "ss://aes-128-gcm:pw@1.2.3.4:8388#n", "upload=1; download=2; total=100", time.Now().Unix()); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(subID), map[string]any{
		"auto_refresh_enabled":          false,
		"auto_refresh_interval_minutes": 720,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update auto-refresh: %d %s", resp.StatusCode, body)
	}
	updated := jsonMap(t, body)
	if updated["auto_refresh_enabled"] != false || updated["auto_refresh_interval_minutes"].(float64) != 720 {
		t.Fatalf("update fields not stored: %s", body)
	}
	if updated["has_cache"] != true || updated["traffic"] == nil {
		t.Fatalf("auto-refresh edit must not clear cache or traffic: %s", body)
	}

	// Links source ignores auto-refresh fields.
	resp, body = e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name":                          "links-ignore-auto",
		"source_type":                   "links",
		"content":                       "ss://aes-128-gcm:pw@1.2.3.4:8388#n",
		"auto_refresh_enabled":          true,
		"auto_refresh_interval_minutes": 30,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create links: %d %s", resp.StatusCode, body)
	}
	linksCreated := jsonMap(t, body)
	if linksCreated["auto_refresh_enabled"] != false || linksCreated["auto_refresh_interval_minutes"].(float64) != 360 {
		t.Fatalf("links source must ignore auto-refresh: %s", body)
	}

	// Validation bounds (min 5, max 43200).
	for _, badInterval := range []int{-1, 0, 4, 43201} {
		resp, body = e.do(t, "POST", "/api/custom-nodes", map[string]any{
			"name":                          "bad-interval",
			"source_type":                   "subscription",
			"content":                       "https://sub.example.com/bad",
			"auto_refresh_enabled":          true,
			"auto_refresh_interval_minutes": badInterval,
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("expected 422 on create for interval %d, got %d %s", badInterval, resp.StatusCode, body)
		}
		resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(subID), map[string]any{
			"auto_refresh_interval_minutes": badInterval,
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("expected 422 on update for interval %d, got %d %s", badInterval, resp.StatusCode, body)
		}
	}
}

func TestCustomNodeAutoRefreshRenderCacheTTLAlignment(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("ss://aes-128-gcm:pw@fresh.example.com:443#fresh\n"))))
	}))
	defer upstream.Close()

	// Create subscription with 60-minute auto-refresh enabled.
	resp, body := e.do(t, "POST", "/api/custom-nodes", map[string]any{
		"name":                          "sub-ttl-align",
		"source_type":                   "subscription",
		"content":                       upstream.URL,
		"auto_refresh_enabled":          true,
		"auto_refresh_interval_minutes": 60,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sub: %d %s", resp.StatusCode, body)
	}
	subID := int64(jsonMap(t, body)["id"].(float64))

	// Seed cache 10 minutes ago (> default 5m CacheTTL, but < configured 60m interval).
	tenMinutesAgo := time.Now().Add(-10 * time.Minute).Unix()
	cachedLink := "ss://aes-128-gcm:pw@cached.example.com:443#cached"
	if err := e.repo.UpdateCustomNodeCache(context.Background(), subID, cachedLink, "", tenMinutesAgo); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	// Authorize a user and pull their public subscription.
	resp, body = e.do(t, "POST", "/api/users", map[string]any{"username": "ttl-user"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, body)
	}
	u := jsonMap(t, body)
	userID := int64(u["id"].(float64))
	subURL := u["subscription_url"].(string)
	subPath := subURL[strings.Index(subURL, "/s/"):]

	resp, body = e.do(t, "PUT", "/api/users/"+formatID(userID)+"/custom-nodes", map[string]any{
		"custom_node_ids": []int64{subID},
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize: %d %s", resp.StatusCode, body)
	}

	// With auto-refresh enabled (60m), 10m-old cache is still fresh -> 0 upstream hits.
	resp, body = e.do(t, "GET", subPath+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sub get while fresh: %d %s", resp.StatusCode, body)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected cache hit within 60m auto-refresh interval, got %d upstream hits", hits.Load())
	}
	decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if !strings.Contains(string(decoded), "cached.example.com") {
		t.Fatalf("expected cached content, got %q", string(decoded))
	}

	// Disable auto-refresh -> falls back to 5m lazy fetch, so 10m-old cache now triggers fetch!
	resp, body = e.do(t, "PUT", "/api/custom-nodes/"+formatID(subID), map[string]any{
		"auto_refresh_enabled": false,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable auto-refresh: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", subPath+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sub get after disable: %d %s", resp.StatusCode, body)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected lazy fetch after disabling auto-refresh, got %d hits", hits.Load())
	}
	decoded, _ = base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if !strings.Contains(string(decoded), "fresh.example.com") {
		t.Fatalf("expected fresh content, got %q", string(decoded))
	}
}
