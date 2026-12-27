package web_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/repo"
)

func subscriptionURL(t *testing.T, body string) string {
	t.Helper()
	return jsonMap(t, body)["url"].(string)
}

func TestSubscriptionAdminLifecycleAndPublicFiltering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	historical := e.seedUser(t, "historical")
	resp, body := e.do(t, "GET", "/api/users/"+formatID(historical)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["configured"] != false {
		t.Fatalf("historical GET: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/users/"+formatID(historical)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	old := subscriptionURL(t, body)
	resp, body = e.do(t, "POST", "/api/users/"+formatID(historical)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusConflict || errorCode(t, body) != "conflict" {
		t.Fatalf("duplicate: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/users/"+formatID(historical)+"/subscription/rotate", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate: %d %s", resp.StatusCode, body)
	}
	newURL := subscriptionURL(t, body)
	if old == newURL {
		t.Fatal("rotation did not change URL")
	}
	resp, _ = e.do(t, "GET", extractPath(old), nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("old URL status: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "GET", extractPath(newURL), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new URL status: %d url=%s path=%s", resp.StatusCode, newURL, extractPath(newURL))
	}
	token := strings.TrimPrefix(extractPath(newURL), "/s/")
	if len(token) != 22 {
		t.Fatalf("expected 22-char subscription token, got %d (%q)", len(token), token)
	}
}

func TestSubscriptionEligibilityAndNodeFiltering(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	server := e.seedServer(t, "sub")
	disabledServer := e.seedServer(t, "disabled-sub")
	node, err := e.repo.CreateNode(context.Background(), repo.NewNode{ServerID: server, Address: "sub.example.com", Name: "active", Protocol: repo.ProtocolShadowsocks, Port: 443, ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`})
	if err != nil {
		t.Fatal(err)
	}
	disabledServerNode, err := e.repo.CreateNode(context.Background(), repo.NewNode{ServerID: disabledServer, Address: "disabled-sub.example.com", Name: "disabled-server-node", Protocol: repo.ProtocolShadowsocks, Port: 445, ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.SetServerStatus(context.Background(), disabledServer, repo.ServerStatusDisabled); err != nil {
		t.Fatal(err)
	}
	disabledNode, err := e.repo.CreateNode(context.Background(), repo.NewNode{ServerID: server, Address: "disabled.example.com", Name: "disabled", Protocol: repo.ProtocolShadowsocks, Port: 444, ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.SetNodeStatus(context.Background(), disabledNode, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}
	user := e.seedUser(t, "eligible")
	if err := e.repo.AuthorizeUserNode(context.Background(), user, node); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.AuthorizeUserNode(context.Background(), user, disabledServerNode); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	link := subscriptionURL(t, body)
	u, _ := url.Parse(link)
	token := strings.TrimPrefix(u.Path, "/s/")
	if _, err := e.repo.ResolveSubscription(context.Background(), adminauth.HashToken(token)); err != nil {
		t.Fatalf("direct resolve: %v token=%s", err, token)
	}
	resp, body = e.do(t, "GET", extractPath(link), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("eligible: %d %s url=%s path=%s", resp.StatusCode, body, link, extractPath(link))
	}
	if got := resp.Header.Get("Subscription-Userinfo"); got != "upload=0; download=0; total=1000" {
		t.Fatalf("subscription userinfo header: %q", got)
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("general subscription is not base64: %v", err)
	}
	if strings.Contains(string(decoded), "disabled") || strings.Contains(string(decoded), "disabled-server-node") {
		t.Fatalf("disabled node or server rendered: %s", decoded)
	}
	for _, mutate := range []func(){func() { _ = e.repo.SetUserStatus(context.Background(), user, repo.UserStatusDisabled) }, func() {
		_ = e.repo.SetUserStatus(context.Background(), user, repo.UserStatusActive)
		_ = e.repo.AddUserUsedBytes(context.Background(), user, 1000, 0)
	}} {
		mutate()
		resp, _ = e.do(t, "GET", extractPath(link), nil, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("ineligible status: %d", resp.StatusCode)
		}
	}
}

func TestSubscriptionTimeEligibilityAndInvalidToken(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	resp, body := e.do(t, "GET", "/s/not-a-token", nil, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("invalid token: %d %s", resp.StatusCode, body)
	}
	// HEAD on an invalid subscription token must return JSON 404 (not plain 404
	// that SPA fallback would rewrite to 200 HTML).
	resp, body = e.do(t, "HEAD", "/s/not-a-token", nil, nil)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") || body != "" {
		t.Fatalf("HEAD invalid token: status=%d ct=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	// HEAD on a valid subscription token must return 200 with headers and empty body.
	validUser := e.seedUser(t, "head-ok")
	resp, body = e.do(t, "POST", "/api/users/"+formatID(validUser)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create sub: %d %s", resp.StatusCode, body)
	}
	validPath := extractPath(subscriptionURL(t, body))
	resp, body = e.do(t, "HEAD", validPath, nil, nil)
	if resp.StatusCode != http.StatusOK || body != "" {
		t.Fatalf("HEAD valid token: status=%d body=%q", resp.StatusCode, body)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" || resp.Header.Get("Subscription-Userinfo") == "" {
		t.Fatalf("HEAD valid token missing headers: etag=%q userinfo=%q", etag, resp.Header.Get("Subscription-Userinfo"))
	}
	req, err := http.NewRequest(http.MethodHead, e.ts.URL+validPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", etag)
	headResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusNotModified {
		t.Fatalf("HEAD with matching ETag: expected 304, got %d", headResp.StatusCode)
	}
	for name, times := range map[string]map[string]string{
		"future":  {"started_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)},
		"expired": {"expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
	} {
		payload := map[string]any{"username": name}
		for k, v := range times {
			payload[k] = v
		}
		resp, body = e.do(t, "POST", "/api/users", payload, cookie)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, resp.StatusCode, body)
		}
		link := jsonMap(t, body)["subscription_url"].(string)
		resp, body = e.do(t, "GET", extractPath(link), nil, nil)
		if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "forbidden" {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
}

func TestSubscriptionSettingsPathOriginsAndValidation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	valid := map[string]any{"subscribe_urls": "https://one.example, http://two.example/", "subscribe_path": "feed"}
	resp, body := e.do(t, "PUT", "/api/settings", valid, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid settings: %d %s", resp.StatusCode, body)
	}
	user := e.seedUser(t, "path-user")
	resp, body = e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK || !strings.Contains(subscriptionURL(t, body), "/feed/") {
		t.Fatalf("URL path: %d %s", resp.StatusCode, body)
	}
	link := subscriptionURL(t, body)
	resp, _ = e.do(t, "GET", extractPath(link), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("custom path unavailable: %d", resp.StatusCode)
	}
	oldPath := "/s/" + strings.TrimPrefix(extractPath(link), "/feed/")
	resp, _ = e.do(t, "GET", oldPath, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("old path still active: %d", resp.StatusCode)
	}
	for _, urls := range []string{"ftp://x", "https://user:pass@x", "https://x/path", "https://x?q=1", "https://x#f"} {
		resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"subscribe_urls": urls}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid origin %q: %d %s", urls, resp.StatusCode, body)
		}
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"subscribe_path": "bad/path"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid path: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"clash_meta_template": "not: [yaml"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid template: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"clash_meta_template": "proxy-groups:\n  - {name: x, type: select, proxies: [__ALL_PROXIES__]}\nproxies: []"}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("template with ignored proxies: %d %s", resp.StatusCode, body)
	}
}

func TestSubscriptionNameHeaders(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	user := e.seedUser(t, "name-user")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	link := extractPath(subscriptionURL(t, body))
	resp, _ = e.do(t, "GET", link, nil, nil)
	if resp.Header.Get("Profile-Title") != "" || resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("name headers without configured name: %v", resp.Header)
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"subscribe_name": " 我的节点 "}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set name: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", link, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	wantTitle := "base64:" + base64.StdEncoding.EncodeToString([]byte("我的节点"))
	if got := resp.Header.Get("Profile-Title"); got != wantTitle {
		t.Fatalf("profile title: %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); !strings.Contains(got, "attachment") || !strings.Contains(got, "%E6%88%91") {
		t.Fatalf("content disposition: %q", got)
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"subscribe_name": "bad\nname"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid name: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"subscribe_name": ""}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear name: %d %s", resp.StatusCode, body)
	}
	resp, _ = e.do(t, "GET", link, nil, nil)
	if resp.Header.Get("Profile-Title") != "" {
		t.Fatalf("name header after clear: %v", resp.Header)
	}
}

func TestSubscriptionNegotiationAndLogging(t *testing.T) {
	e, logs := newTestEnvWithLogger(t)
	cookie := e.login(t)
	user := e.seedUser(t, "log-user")
	resp, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	url := subscriptionURL(t, body)
	tokenPath := extractPath(url)
	resp, body = e.doWithHeader(t, "GET", tokenPath, nil, "User-Agent", "Mihomo/1")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/yaml; charset=utf-8" {
		t.Fatalf("UA negotiation: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", tokenPath+"?flag=general", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	if _, err := base64.StdEncoding.DecodeString(body); err != nil {
		t.Fatalf("general output is not base64: %v", err)
	}
	if strings.Contains(logs.String(), strings.TrimPrefix(tokenPath, "/s/")) || !strings.Contains(logs.String(), "/s/:token") {
		t.Fatalf("token logging: %s", logs.String())
	}
}

func TestSubscriptionIPv6EntryRendering(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	cookie := e.login(t)
	ctx := context.Background()
	server := e.seedServer(t, "ipv6")
	node, err := e.repo.CreateNode(ctx, repo.NewNode{
		ServerID: server, Address: "hk01.example.com", IPv6Enabled: true, IPv6Address: "2001:db8::1",
		Name: "hk-ss", Protocol: repo.ProtocolShadowsocks, Port: 443,
		ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	user := e.seedUser(t, "ipv6-user")
	if err := e.repo.AuthorizeUserNode(ctx, user, node); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	link := extractPath(subscriptionURL(t, body))

	render := func() string {
		t.Helper()
		resp, body := e.do(t, "GET", link+"?flag=general", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("subscription: %d %s", resp.StatusCode, body)
		}
		decoded, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			t.Fatalf("decode subscription: %v", err)
		}
		return string(decoded)
	}

	text := render()
	if !strings.Contains(text, "hk01.example.com:443") || !strings.Contains(text, "[2001:db8::1]:443") || !strings.Contains(text, "hk-ss-v6") {
		t.Fatalf("expected a primary and an IPv6 entry, got %q", text)
	}

	if err := e.repo.UpdateNodeAndBump(ctx, node, server, "hk01.example.com", "hk-ss", "shadowsocks", "2001:db8::1", false, 443, `{"cipher":"2022-blake3-aes-128-gcm"}`, nil, 1, "[]", nil); err != nil {
		t.Fatal(err)
	}
	clock.advance(subscriptionCacheTestTTL)
	if text := render(); strings.Contains(text, "[2001:db8::1]:443") {
		t.Fatalf("disabled IPv6 must not add an entry, got %q", text)
	}
}

func TestSubscriptionSingBoxFormatNegotiationAndTemplate(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	server := e.seedServer(t, "sb-srv")
	certPEM, keyPEM := testTLSMaterial(t, "naive.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	resp, body := e.do(t, "POST", "/api/nodes", map[string]any{
		"server_id": server,
		"address":   "naive.example.com",
		"name":      "Naive-Node",
		"protocol":  "naive",
		"port":      443,
		"settings": map[string]any{
			"network":     "tcp",
			"tls":         map[string]any{"server_name": "naive.example.com"},
			"certificate": certPEM,
			"private_key": keyPEM,
		},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create naive node: %d %s", resp.StatusCode, body)
	}
	nodeID := int64(jsonMap(t, body)["id"].(float64))

	user := e.seedUser(t, "sb-user")
	if err := e.repo.AuthorizeUserNode(ctx, user, nodeID); err != nil {
		t.Fatal(err)
	}
	resp, body = e.do(t, "POST", "/api/users/"+formatID(user)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(body)
	}
	link := extractPath(subscriptionURL(t, body))

	// Explicit flag=sing-box returns JSON containing the NaiveProxy outbound.
	resp, body = e.do(t, "GET", link+"?flag=sing-box", nil, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("sing-box subscription: status=%d ct=%q body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if !strings.Contains(body, `"Naive-Node"`) || !strings.Contains(body, `"type": "naive"`) {
		t.Fatalf("expected NaiveProxy node in sing-box JSON: %s", body)
	}

	// UA negotiation for official sing-box clients (SFA/SFI/SFM/sing-box).
	for _, ua := range []string{"SFA/1.12.0 (sing-box 1.12.0)", "SFI/1.12.0", "SFM/1.12.0", "sing-box/1.12.0"} {
		resp, body = e.doWithHeader(t, "GET", link, nil, "User-Agent", ua)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("UA %q: expected sing-box json, got status=%d ct=%q", ua, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}

	// Safari UA must NOT falsely match SFA and must still get general base64 links.
	resp, body = e.doWithHeader(t, "GET", link, nil, "User-Agent", "Mozilla/5.0 Safari/605.1.15")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("Safari UA: expected general text/plain, got status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// Custom sing_box_template validation and live update via PUT /api/settings.
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"sing_box_template": `{"outbounds":[{"type":"direct","tag":"direct"}],"experimental":{"clash_api":{"external_controller":"0.0.0.0:9090"}}}`,
	}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("forbidden clash_api template must fail 422, got %d %s", resp.StatusCode, body)
	}

	customTmpl := `{"outbounds":[{"type":"selector","tag":"CustomSelect","outbounds":["__NAIVE_PROXIES__","direct"]},{"type":"direct","tag":"direct"}]}`
	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"sing_box_template": customTmpl,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save custom sing_box_template: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", link+"?flag=sing-box", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"CustomSelect"`) || !strings.Contains(body, `"Naive-Node"`) {
		t.Fatalf("custom sing_box_template not applied: status=%d body=%s", resp.StatusCode, body)
	}
}

func formatID(id int64) string { return strconv.FormatInt(id, 10) }

func extractPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.RequestURI()
}
