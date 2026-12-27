package web_test

import (
	"net/http"
	"testing"

	"vps-node/internal/adminauth"
)

func sessionCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == adminauth.CookieName {
			return c
		}
	}
	t.Fatalf("response missing %s cookie", adminauth.CookieName)
	return nil
}

func TestLoginSuccessAndCookieFlags(t *testing.T) {
	e := newTestEnv(t)

	resp, body := e.do(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": testAdminPass}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status %d body %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	admin, ok := m["admin"].(map[string]any)
	if !ok || admin["username"] != testAdminUser {
		t.Fatalf("unexpected login payload: %s", body)
	}
	if id, ok := admin["id"].(float64); !ok || id < 1 {
		t.Fatalf("expected admin id, got %s", body)
	}

	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == adminauth.CookieName {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("missing session cookie")
	}
	if !cookie.HttpOnly {
		t.Fatal("session cookie must be HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie must be SameSite=Lax, got %v", cookie.SameSite)
	}
	if cookie.Secure {
		t.Fatal("session cookie must not be Secure when TLS is not configured")
	}
	if cookie.MaxAge != 3600 {
		t.Fatalf("session cookie must persist for the 1h session TTL, got Max-Age %d", cookie.MaxAge)
	}

	resp, body = e.do(t, "GET", "/api/admin/me", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status %d body %s", resp.StatusCode, body)
	}
	renewed := sessionCookie(t, resp)
	if renewed.Value != cookie.Value || renewed.MaxAge != cookie.MaxAge {
		t.Fatalf("authenticated responses must re-issue the sliding session cookie, got %v", renewed)
	}
	me := jsonMap(t, body)
	if got := me["admin"].(map[string]any)["username"]; got != testAdminUser {
		t.Fatalf("unexpected me payload: %s", body)
	}
}

func TestLoginSecureCookieWhenConfigured(t *testing.T) {
	e := newTestEnvWith(t, true)
	resp, _ := e.do(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": testAdminPass}, nil)
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == adminauth.CookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.Secure {
		t.Fatal("session cookie must be Secure when TLS is configured")
	}
}

func TestLoginFailure(t *testing.T) {
	e := newTestEnv(t)

	resp, body := e.do(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": "wrong-password"}, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("expected 401 unauthorized, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/admin/login",
		map[string]string{"username": "no-such-user", "password": testAdminPass}, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("expected 401 unauthorized for unknown user, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/admin/login", map[string]string{"username": "root"}, nil)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("expected 400 for missing password, got %d %s", resp.StatusCode, body)
	}
}

func TestLoginRateLimited(t *testing.T) {
	e := newTestEnv(t)

	for i := 0; i < 3; i++ {
		resp, body := e.do(t, "POST", "/api/admin/login",
			map[string]string{"username": testAdminUser, "password": "wrong-password"}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d %s", i+1, resp.StatusCode, body)
		}
	}

	resp, body := e.do(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": testAdminPass}, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after repeated failures, got %d %s", resp.StatusCode, body)
	}
	if code := errorCode(t, body); code != "rate_limited" {
		t.Fatalf("expected rate_limited, got %s", code)
	}
}

func TestUnauthenticatedRequestsBlocked(t *testing.T) {
	e := newTestEnv(t)

	paths := []struct {
		method string
		path   string
	}{
		{"GET", "/api/users"},
		{"GET", "/api/servers"},
		{"GET", "/api/nodes"},
		{"GET", "/api/dashboard"},
		{"GET", "/api/settings"},
		{"GET", "/api/admin/me"},
	}
	for _, p := range paths {
		resp, body := e.do(t, p.method, p.path, nil, nil)
		if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
			t.Fatalf("%s %s: expected 401 unauthorized, got %d %s", p.method, p.path, resp.StatusCode, body)
		}
	}

	resp, body := e.do(t, "GET", "/api/users", nil, &http.Cookie{Name: adminauth.CookieName, Value: "forged"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged cookie: expected 401, got %d %s", resp.StatusCode, body)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "GET", "/api/admin/me", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me before logout: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/admin/logout", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout: %d %s", resp.StatusCode, body)
	}
	var sessionCookies []*http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == adminauth.CookieName {
			sessionCookies = append(sessionCookies, c)
		}
	}
	if len(sessionCookies) != 1 || sessionCookies[0].Value != "" || sessionCookies[0].MaxAge >= 0 {
		t.Fatalf("logout must emit exactly one clearing %s cookie, got %+v", adminauth.CookieName, sessionCookies)
	}

	resp, body = e.do(t, "GET", "/api/admin/me", nil, cookie)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("expected session invalidated after logout, got %d %s", resp.StatusCode, body)
	}

	resp, _ = e.do(t, "POST", "/api/admin/logout", nil, cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("logout without session must be 401, got %d", resp.StatusCode)
	}
}

func TestAdminAndAgentAuthScopesDoNotCross(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")

	agentKey := e.agentKey(t, cookie, serverID)

	resp, body := e.do(t, "GET", "/api/agent/config?version=0", nil, cookie)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("admin cookie must not grant agent config access, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/agent/heartbeat",
		map[string]any{"version": "1.0.0", "cpu_percent": 1.0, "memory_percent": 1.0, "disk_percent": 1.0, "uptime_seconds": 1}, cookie)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("admin cookie must not grant agent heartbeat access, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.doAgent(t, "GET", "/api/users", nil, agentKey)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("agent token must not grant admin user list access, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.doAgent(t, "GET", "/api/admin/me", nil, agentKey)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("agent token must not grant admin me access, got %d %s", resp.StatusCode, body)
	}
}

func TestChangePasswordSuccessAndSessionRotation(t *testing.T) {
	e := newTestEnv(t)
	cookieA := e.login(t)
	cookieB := e.login(t)

	const nextPass = "new-strong-password-2026!"
	resp, body := e.do(t, "PUT", "/api/admin/password", map[string]string{
		"current_password": testAdminPass,
		"new_password":     nextPass,
	}, cookieA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password: %d %s", resp.StatusCode, body)
	}

	var rotated []*http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == adminauth.CookieName {
			rotated = append(rotated, c)
		}
	}
	if len(rotated) != 1 || rotated[0].Value == "" || rotated[0].Value == cookieA.Value {
		t.Fatalf("expected exactly one rotated session cookie, got %+v", rotated)
	}
	freshCookie := rotated[0]

	// New session works immediately.
	resp, body = e.do(t, "GET", "/api/admin/me", nil, freshCookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me with rotated cookie: %d %s", resp.StatusCode, body)
	}

	// Both the previous cookie and other device sessions must be invalidated.
	for name, stale := range map[string]*http.Cookie{"old": cookieA, "other": cookieB} {
		resp, body = e.do(t, "GET", "/api/admin/me", nil, stale)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s session must be revoked after password change, got %d %s", name, resp.StatusCode, body)
		}
	}

	// Old password fails login, new password succeeds.
	resp, _ = e.do(t, "POST", "/api/admin/login", map[string]string{"username": testAdminUser, "password": testAdminPass}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password must fail login, got %d", resp.StatusCode)
	}
	resp, body = e.do(t, "POST", "/api/admin/login", map[string]string{"username": testAdminUser, "password": nextPass}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new password must succeed login, got %d %s", resp.StatusCode, body)
	}
}

func TestChangePasswordValidationAndRateLimit(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	// Unauthenticated request rejected.
	resp, _ := e.do(t, "PUT", "/api/admin/password", map[string]string{
		"current_password": testAdminPass,
		"new_password":     "valid-new-password-123",
	}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated change password must be 401, got %d", resp.StatusCode)
	}

	invalidCases := []struct {
		name string
		cur  string
		next string
	}{
		{"missing current", "", "valid-new-password-123"},
		{"short", testAdminPass, "short77"},
		{"blank", testAdminPass, "        "},
		{"weak", testAdminPass, "password"},
		{"too long", testAdminPass, string(make([]byte, 73))},
		{"same", testAdminPass, testAdminPass},
	}
	for _, tc := range invalidCases {
		resp, body := e.do(t, "PUT", "/api/admin/password", map[string]string{
			"current_password": tc.cur,
			"new_password":     tc.next,
		}, cookie)
		if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
			t.Fatalf("%s: expected 422 validation, got %d %s", tc.name, resp.StatusCode, body)
		}
	}

	// Wrong current password returns 403 and eventually triggers 429 rate_limited.
	for i := 0; i < 3; i++ {
		resp, body := e.do(t, "PUT", "/api/admin/password", map[string]string{
			"current_password": "wrong-current-pass",
			"new_password":     "valid-new-password-123",
		}, cookie)
		if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "forbidden" {
			t.Fatalf("attempt %d: expected 403 forbidden, got %d %s", i+1, resp.StatusCode, body)
		}
	}
	resp, body := e.do(t, "PUT", "/api/admin/password", map[string]string{
		"current_password": testAdminPass,
		"new_password":     "valid-new-password-123",
	}, cookie)
	if resp.StatusCode != http.StatusTooManyRequests || errorCode(t, body) != "rate_limited" {
		t.Fatalf("expected 429 rate_limited after repeated failures, got %d %s", resp.StatusCode, body)
	}
}
