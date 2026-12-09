package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func (e *testEnv) doWithHeaders(t *testing.T, method, path string, body any, cookie *http.Cookie, headers map[string]string) (*http.Response, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(raw)
}

func TestAdminSameOriginMounted(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	// Headerless (non-browser) write passes.
	resp, body := e.do(t, "POST", "/api/servers", map[string]any{"name": "plain"}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("headerless write must pass, got %d %s", resp.StatusCode, body)
	}

	// Cross-site Origin is rejected on admin writes.
	resp, body = e.doWithHeaders(t, "POST", "/api/servers", map[string]any{"name": "x"}, cookie,
		map[string]string{"Origin": "https://evil.example.com"})
	if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "forbidden" {
		t.Fatalf("cross-site Origin must be 403 forbidden, got %d %s", resp.StatusCode, body)
	}

	// Sec-Fetch-Site cross-site is rejected even with a same-origin Origin.
	resp, body = e.doWithHeaders(t, "POST", "/api/servers", map[string]any{"name": "x"}, cookie,
		map[string]string{"Origin": e.ts.URL, "Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site cross-site must be 403, got %d %s", resp.StatusCode, body)
	}

	// Same-origin Origin passes.
	resp, body = e.doWithHeaders(t, "POST", "/api/servers", map[string]any{"name": "same-origin"}, cookie,
		map[string]string{"Origin": e.ts.URL, "Sec-Fetch-Site": "same-origin"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("same-origin write must pass, got %d %s", resp.StatusCode, body)
	}

	// GET stays exempt from the origin check.
	resp, body = e.doWithHeaders(t, "GET", "/api/servers", nil, cookie,
		map[string]string{"Origin": "https://evil.example.com", "Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET must be exempt, got %d %s", resp.StatusCode, body)
	}

	// Login is covered too (no cookie involved).
	resp, body = e.doWithHeaders(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": testAdminPass}, nil,
		map[string]string{"Origin": "https://evil.example.com"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site login must be 403, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.doWithHeaders(t, "POST", "/api/admin/login",
		map[string]string{"username": testAdminUser, "password": testAdminPass}, nil,
		map[string]string{"Origin": e.ts.URL})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin login must pass, got %d %s", resp.StatusCode, body)
	}
}

func TestDecodeJSONRequiresJSONContentType(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	post := func(contentType string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, e.ts.URL+"/api/servers", bytes.NewReader([]byte(`{"name":"ct"}`)))
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.AddCookie(cookie)
		resp, err := e.ts.Client().Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if got := post("text/plain"); got != http.StatusBadRequest {
		t.Fatalf("text/plain body must be 400 invalid_request, got %d", got)
	}
	if got := post(""); got != http.StatusBadRequest {
		t.Fatalf("missing Content-Type must be 400, got %d", got)
	}
	if got := post("application/json; charset=utf-8"); got != http.StatusCreated {
		t.Fatalf("application/json (with charset) must pass, got %d", got)
	}
}
