package web_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

const setupPath = "/api/setup/initialize"

func newSetupEnv(test *testing.T) *testEnv {
	test.Helper()
	return newTestEnvWithOptions(test, func(options *web.Options) {
		options.AdminPassword = ""
	})
}

func assertSetupRequired(test *testing.T, env *testEnv, required bool) {
	test.Helper()
	response, body := env.do(test, "GET", "/api/setup/status", nil, nil)
	if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" {
		test.Fatalf("setup status: %d %s", response.StatusCode, body)
	}
	if payload := jsonMap(test, body); len(payload) != 1 || payload["required"] != required {
		test.Fatalf("expected required=%v, got %s", required, body)
	}
}

func TestSetupLifecycle(test *testing.T) {
	var logs bytes.Buffer
	env := newTestEnvWithOptions(test, func(options *web.Options) {
		options.AdminPassword = ""
		options.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		options.Sessions = adminauth.NewSessions(options.DB, time.Hour, true)
	})
	assertSetupRequired(test, env, true)
	if response, _ := env.do(test, "GET", "/healthz", nil, nil); response.StatusCode != http.StatusOK {
		test.Fatal("setup must not block health probes")
	}
	if response, _ := env.do(test, "GET", "/api/dashboard", nil, nil); response.StatusCode != http.StatusUnauthorized {
		test.Fatal("setup must not open protected routes")
	}
	password := " " + testAdminPass + " "
	credentials := map[string]string{"username": "  owner  ", "password": password}
	response, body := env.doWithHeader(test, "POST", setupPath, credentials, "Origin", env.ts.URL)
	if response.StatusCode != http.StatusCreated {
		test.Fatalf("setup: %d %s", response.StatusCode, body)
	}
	cookie := sessionCookie(test, response)
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 3600 {
		test.Fatal("setup did not use configured session cookie flags")
	}
	admin, err := env.repo.GetAdminByUsername(test.Context(), "owner")
	if err != nil || !adminauth.CheckPassword(admin.PasswordHash, password) {
		test.Fatalf("incorrect stored admin: %v", err)
	}
	assertNoSecrets(test, body, testAdminPass, admin.PasswordHash, cookie.Value)
	assertNoSecrets(test, logs.String(), testAdminPass, admin.PasswordHash, cookie.Value)
	me, meBody := env.do(test, "GET", "/api/admin/me", nil, cookie)
	if me.StatusCode != http.StatusOK || body != meBody {
		test.Fatalf("setup response %s does not match session %d %s", body, me.StatusCode, meBody)
	}
	response, body = env.do(test, "PUT", "/api/settings", map[string]bool{"setup_completed": false}, cookie)
	if response.StatusCode != http.StatusOK || strings.Contains(body, "setup_completed") {
		test.Fatalf("setup marker must remain internal: %d %s", response.StatusCode, body)
	}
	if response, _ := env.do(test, "POST", "/api/admin/logout", nil, cookie); response.StatusCode != http.StatusOK {
		test.Fatal("logout after setup failed")
	}
	assertSetupRequired(test, env, false)
	response, body = env.do(test, "POST", setupPath, credentials, nil)
	if response.StatusCode != http.StatusConflict || errorCode(test, body) != "conflict" || len(response.Cookies()) != 0 {
		test.Fatalf("replay: %d %s", response.StatusCode, body)
	}
}

func TestSetupRequestChecks(test *testing.T) {
	env := newTestEnvWithOptions(test, func(options *web.Options) {
		options.AdminPassword = ""
		options.Limiter = adminauth.NewLimiter(20, time.Minute, time.Minute)
	})
	credentials := map[string]string{"username": testAdminUser, "password": testAdminPass}
	response, body := env.doWithHeader(test, "POST", setupPath, credentials, "Origin", "https://other.example")
	if response.StatusCode != http.StatusForbidden || errorCode(test, body) != "forbidden" {
		test.Fatalf("cross-site setup: %d %s", response.StatusCode, body)
	}
	response, body = env.doWithHeader(test, "POST", setupPath, credentials, "Content-Type", "text/plain")
	if response.StatusCode != http.StatusBadRequest || errorCode(test, body) != "invalid_request" {
		test.Fatalf("non-JSON setup: %d %s", response.StatusCode, body)
	}
	response, body = env.do(test, "POST", setupPath, map[string]string{"password": strings.Repeat("x", 1<<20)}, nil)
	if response.StatusCode != http.StatusRequestEntityTooLarge || errorCode(test, body) != "payload_too_large" {
		test.Fatalf("oversized setup: %d %s", response.StatusCode, body)
	}
	for _, invalid := range []map[string]string{
		{"username": "  ", "password": testAdminPass},
		{"username": strings.Repeat("界", 43), "password": testAdminPass},
		{"username": "owner", "password": "        "},
		{"username": "owner", "password": "密码太短"},
		{"username": "owner", "password": strings.Repeat("界", 25)},
		{"username": "owner", "password": "PASSWORD"},
		{"username": "owner", "password": "change-me"},
	} {
		response, body = env.do(test, "POST", setupPath, invalid, nil)
		if response.StatusCode != http.StatusUnprocessableEntity || errorCode(test, body) != "validation" || len(response.Cookies()) != 0 {
			test.Fatalf("invalid setup: %d %s", response.StatusCode, body)
		}
	}
	assertSetupRequired(test, env, true)
}

func TestSetupLimiterIsPerIPAndIndependentOfLogin(test *testing.T) {
	env := newSetupEnv(test)
	for attempt := range 3 {
		response, _ := env.do(test, "POST", setupPath, map[string]string{"username": fmt.Sprintf("name-%d", attempt)}, nil)
		if response.StatusCode != http.StatusUnprocessableEntity {
			test.Fatalf("attempt %d: %d", attempt, response.StatusCode)
		}
	}
	credentials := map[string]string{"username": testAdminUser, "password": testAdminPass}
	response, body := env.do(test, "POST", setupPath, credentials, nil)
	if response.StatusCode != http.StatusTooManyRequests || errorCode(test, body) != "rate_limited" {
		test.Fatalf("expected setup lockout, got %d %s", response.StatusCode, body)
	}
	response, _ = env.do(test, "POST", "/api/admin/login", credentials, nil)
	if response.StatusCode != http.StatusUnauthorized {
		test.Fatalf("setup lockout must not lock out login: %d", response.StatusCode)
	}
}

func TestSetupRequiresSingleBoundedJSONBody(test *testing.T) {
	env := newSetupEnv(test)
	credentials := `{"username":"owner","password":"example-password"}`
	for _, invalid := range []struct {
		suffix string
		status int
	}{
		{" {}", http.StatusBadRequest},
		{strings.Repeat(" ", 1<<20), http.StatusRequestEntityTooLarge},
	} {
		request := httptest.NewRequest("POST", setupPath, strings.NewReader(credentials+invalid.suffix))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		env.ts.Config.Handler.ServeHTTP(recorder, request)
		if recorder.Code != invalid.status || len(recorder.Result().Cookies()) != 0 {
			test.Fatalf("setup with extra data: got %d, want %d without a session", recorder.Code, invalid.status)
		}
	}
	assertSetupRequired(test, env, true)
}

func TestSetupConcurrentDifferentUsernames(test *testing.T) {
	env := newSetupEnv(test)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 3)
	for index := range cap(results) {
		go func() {
			payload := fmt.Sprintf(`{"username":"admin-%d","password":"%s"}`, index, testAdminPass)
			request := httptest.NewRequest("POST", setupPath, strings.NewReader(payload))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			<-start
			env.ts.Config.Handler.ServeHTTP(recorder, request)
			results <- recorder
		}()
	}
	close(start)
	successes := 0
	for range cap(results) {
		recorder := <-results
		response := recorder.Result()
		switch response.StatusCode {
		case http.StatusCreated:
			successes++
			sessionCookie(test, response)
		case http.StatusConflict:
			if len(response.Cookies()) != 0 || errorCode(test, recorder.Body.String()) != "conflict" {
				test.Fatal("conflicting initialization must not issue a session")
			}
		default:
			test.Fatalf("setup: %d %s", recorder.Code, recorder.Body.String())
		}
	}
	var admins, sessions int
	if err := env.db.QueryRow(`SELECT (SELECT count(*) FROM admins), (SELECT count(*) FROM admin_sessions)`).Scan(&admins, &sessions); err != nil {
		test.Fatal(err)
	}
	if successes != 1 || admins != 1 || sessions != 1 {
		test.Fatalf("successes=%d admins=%d sessions=%d", successes, admins, sessions)
	}
}

func TestSetupRollbackAndReadFailure(test *testing.T) {
	env := newSetupEnv(test)
	if _, err := env.db.Exec(`CREATE TRIGGER fail_session BEFORE INSERT ON admin_sessions BEGIN SELECT RAISE(ABORT, 'db detail'); END`); err != nil {
		test.Fatal(err)
	}
	credentials := map[string]string{"username": testAdminUser, "password": testAdminPass}
	response, body := env.do(test, "POST", setupPath, credentials, nil)
	if response.StatusCode != http.StatusInternalServerError || errorCode(test, body) != "internal" || len(response.Cookies()) != 0 {
		test.Fatalf("failed session insert: %d %s", response.StatusCode, body)
	}
	assertNoSecrets(test, body, testAdminPass, "db detail")
	assertSetupRequired(test, env, true)
	if _, err := env.db.Exec(`DROP TRIGGER fail_session; DROP TABLE settings`); err != nil {
		test.Fatal(err)
	}
	response, body = env.do(test, "GET", "/api/setup/status", nil, nil)
	if response.StatusCode != http.StatusInternalServerError || errorCode(test, body) != "internal" || strings.Contains(body, "required") {
		test.Fatalf("failed status read: %d %s", response.StatusCode, body)
	}
	response, body = env.do(test, "POST", setupPath, credentials, nil)
	if response.StatusCode != http.StatusInternalServerError || errorCode(test, body) != "internal" || len(response.Cookies()) != 0 {
		test.Fatalf("setup with unknown state: %d %s", response.StatusCode, body)
	}
}

func TestSetupConfiguredAdminWithoutMarker(test *testing.T) {
	env := newTestEnv(test)
	assertSetupRequired(test, env, false)
	var sessions int
	if err := env.db.QueryRow(`SELECT count(*) FROM admin_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		test.Fatalf("configured bootstrap created %d sessions: %v", sessions, err)
	}
	if _, err := env.db.Exec(`DELETE FROM settings WHERE key = ?`, repo.SetupCompletedKey); err != nil {
		test.Fatal(err)
	}
	assertSetupRequired(test, env, false)
	options := web.Options{DB: env.db.DB, Repo: env.repo, AdminUsername: "different", AdminPassword: "different-password"}
	if _, err := web.New(options); err != nil {
		test.Fatal(err)
	}
	if state, err := env.repo.SetupState(test.Context()); err != nil || !state.HasAdmin || state.Completed {
		test.Fatalf("startup changed setup state: %+v, %v", state, err)
	}
	env.login(test)
}

func TestSetupMarkerWithoutAdmin(test *testing.T) {
	env := newTestEnv(test)
	options := web.Options{DB: env.db.DB, Repo: env.repo, AdminUsername: "different", AdminPassword: "different-password"}
	if _, err := env.db.Exec(`DELETE FROM admins`); err != nil {
		test.Fatal(err)
	}
	if _, err := web.New(options); err != nil {
		test.Fatal(err)
	}
	assertSetupRequired(test, env, false)
	if count, err := env.repo.CountAdmins(test.Context()); err != nil || count != 0 {
		test.Fatalf("closed setup recreated an admin: %d, %v", count, err)
	}
	response, body := env.do(test, "POST", setupPath, map[string]string{"username": "other", "password": testAdminPass}, nil)
	if response.StatusCode != http.StatusConflict || errorCode(test, body) != "conflict" || len(response.Cookies()) != 0 {
		test.Fatalf("closed setup reopened: %d %s", response.StatusCode, body)
	}
}
