package web_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"vps-node/internal/web"
)

var warpConfigFixture = map[string]any{
	"client_id": "CQgJ",
	"interface": map[string]any{
		"addresses": map[string]any{"v4": "172.16.0.9", "v6": "2606:4700:110:8b36::9"},
	},
	"peers": []map[string]any{{
		"public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
		"endpoint":   map[string]any{"host": "engage.cloudflareclient.com:2408", "ports": []int{500, 1701, 2408}},
	}},
}

// fakeWarpAPI implements the Cloudflare registration surface the panel uses:
// POST /reg, PUT /reg/:id/account. mode switches behavior (happy path,
// 429 burst, license refusal).
func fakeWarpAPI(t *testing.T, mode string, licensePUTs *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	registerAttempts := &atomic.Int32{}
	mux.HandleFunc("POST /v0a5641/reg", func(w http.ResponseWriter, r *http.Request) {
		if mode == "429-always" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":429,"message":"rate limited"}`))
			return
		}
		if mode == "401" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"invalid token"}`))
			return
		}
		if mode == "403" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":403,"message":"client version rejected"}`))
			return
		}
		if mode == "429-once" && registerAttempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":429,"message":"rate limited"}`))
			return
		}
		var req struct {
			Key       string `json:"key"`
			InstallID string `json:"install_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"bad request"}`))
			return
		}
		if _, err := base64.StdEncoding.DecodeString(req.Key); err != nil || len(req.Key) < 40 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"invalid key"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "device-123",
			"token":  "access-token-abc",
			"config": warpConfigFixture,
		})
	})
	mux.HandleFunc("PUT /v0a5641/reg/device-123/account", func(w http.ResponseWriter, r *http.Request) {
		licensePUTs.Add(1)
		if mode == "license-refused" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"invalid license"}`))
			return
		}
		var req struct {
			License string `json:"license"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"license": req.License})
	})
	return httptest.NewServer(mux)
}

func base64StdDecode(value string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(value)
}

func TestWarpAccountRegisterEndpoint(t *testing.T) {
	licensePUTs := &atomic.Int32{}
	fake := fakeWarpAPI(t, "happy", licensePUTs)
	e := newTestEnvWithOptions(t, func(o *web.Options) {
		o.WarpAPIURL = fake.URL
	})
	cookie := e.login(t)
	serverID := e.seedServer(t, "register-srv")

	// 401 without a session.
	resp, body := e.do(t, "POST", "/api/warp-accounts/register", map[string]any{"name": "n"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("register without session must be 401, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "POST", "/api/warp-accounts/register", map[string]any{
		"name": "registered-1", "license_key": "plus-key", "server_id": serverID,
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %s", resp.StatusCode, body)
	}
	dto := jsonMap(t, body)
	if dto["name"] != "registered-1" || dto["device_id"] != "device-123" || dto["has_license"] != true {
		t.Fatalf("unexpected dto: %s", body)
	}
	if dto["reserved"] != "9,8,9" {
		t.Fatalf("client_id must become reserved bytes: %s", body)
	}
	if dto["address_v4"] != "172.16.0.9/32" || dto["address_v6"] != "2606:4700:110:8b36::9/128" {
		t.Fatalf("addresses must be prefixed for storage: %s", body)
	}
	if dto["endpoint"] != "engage.cloudflareclient.com" || dto["endpoint_port"] != float64(2408) {
		t.Fatalf("endpoint must come from the peer config: %s", body)
	}
	if licensePUTs.Load() != 1 {
		t.Fatalf("license key must be attached via PUT account: %d", licensePUTs.Load())
	}

	// A license refusal persists the free-tier account and surfaces the
	// refusal in license_error instead of throwing the registration away.
	refusing := fakeWarpAPI(t, "license-refused", &atomic.Int32{})
	eRefuse := newTestEnvWithOptions(t, func(o *web.Options) {
		o.WarpAPIURL = refusing.URL
	})
	cookieRefuse := eRefuse.login(t)
	refuseServer := eRefuse.seedServer(t, "refuse-srv")
	resp, body = eRefuse.do(t, "POST", "/api/warp-accounts/register", map[string]any{
		"name": "registered-2", "license_key": "bad-key", "server_id": refuseServer,
	}, cookieRefuse)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refused license must still create the account, got %d %s", resp.StatusCode, body)
	}
	refused := jsonMap(t, body)
	if refused["has_license"] != false || !strings.Contains(refused["license_error"].(string), "invalid license") {
		t.Fatalf("refusal must surface in license_error with no license attached: %s", body)
	}
	resp, body = eRefuse.do(t, "GET", "/api/warp-accounts", nil, cookieRefuse)
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["has_license"] != false {
		t.Fatalf("refused-license account must persist as free tier: %s", body)
	}

	// 429 once retries and succeeds.
	retrying := fakeWarpAPI(t, "429-once", &atomic.Int32{})
	e2 := newTestEnvWithOptions(t, func(o *web.Options) {
		o.WarpAPIURL = retrying.URL
	})
	cookieRetry := e2.login(t)
	retryServer := e2.seedServer(t, "retry-srv")
	resp, body = e2.do(t, "POST", "/api/warp-accounts/register", map[string]any{"name": "retry", "server_id": retryServer}, cookieRetry)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("429 must be retried, got %d %s", resp.StatusCode, body)
	}

	// Upstream non-429 errors (401/403/etc.) must map to 502 upstream_error so
	// Cloudflare 401/403 never trigger SPA session logout or misreport auth errors.
	for _, tc := range []struct {
		mode    string
		message string
	}{
		{"403", "client version rejected"},
		{"401", "invalid token"},
	} {
		upstream := fakeWarpAPI(t, tc.mode, &atomic.Int32{})
		eUpstream := newTestEnvWithOptions(t, func(o *web.Options) {
			o.WarpAPIURL = upstream.URL
		})
		cookieUpstream := eUpstream.login(t)
		upstreamServer := eUpstream.seedServer(t, "upstream-srv")
		resp, body = eUpstream.do(t, "POST", "/api/warp-accounts/register", map[string]any{"name": "err-" + tc.mode, "server_id": upstreamServer}, cookieUpstream)
		if resp.StatusCode != http.StatusBadGateway || errorCode(t, body) != "upstream_error" || !strings.Contains(body, tc.message) {
			t.Fatalf("upstream %s must map to 502 upstream_error with message %q, got %d %s", tc.mode, tc.message, resp.StatusCode, body)
		}
	}

	// Malformed name fails validation before any network IO.
	resp, body = e.do(t, "POST", "/api/warp-accounts/register", map[string]any{"name": "", "server_id": serverID}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("empty name must be 422 validation, got %d %s", resp.StatusCode, body)
	}
}

// TestWarpSettingsEndpoints covers the registration-constant override surface:
// defaults, validated write, customised read-back, reset.
func TestWarpSettingsEndpoints(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "GET", "/api/warp-settings", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get settings: %d %s", resp.StatusCode, body)
	}
	settings := jsonMap(t, body)
	params := settings["params"].(map[string]any)
	if params["api_version"] != "v0a5641" || settings["customised"] != false {
		t.Fatalf("defaults must be returned: %s", body)
	}

	resp, body = e.do(t, "PUT", "/api/warp-settings", map[string]any{
		"api_version": "v0b9999", "user_agent": "custom/1.0", "cf_client_version": "b-1",
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put settings: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", "/api/warp-settings", nil, cookie)
	settings = jsonMap(t, body)
	params = settings["params"].(map[string]any)
	if params["api_version"] != "v0b9999" || settings["customised"] != true {
		t.Fatalf("override must persist: %s", body)
	}

	// Registration now uses the overridden version path: the fake API only
	// serves the default version, so the request must 404 at /v0b9999/reg.
	resp, body = e.do(t, "PUT", "/api/warp-settings", map[string]any{"api_version": "bad/../x"}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("malformed api_version must be 422, got %d %s", resp.StatusCode, body)
	}

	// Empty body resets to defaults.
	resp, body = e.do(t, "PUT", "/api/warp-settings", map[string]any{}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/warp-settings", nil, cookie)
	if jsonMap(t, body)["customised"] != false {
		t.Fatalf("reset must clear the override: %s", body)
	}
}
