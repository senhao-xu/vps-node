package warp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParamsValidate(t *testing.T) {
	valid := Defaults()
	if err := valid.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if valid.Customised() {
		t.Fatal("defaults must not report customised")
	}

	bad := []Params{
		{APIVersion: "0a5641"},
		{APIVersion: "v0a5641/../etc"},
		{APIVersion: "v" + strings.Repeat("a", 30)},
		{UserAgent: "bad\nagent"},
		{UserAgent: strings.Repeat("a", 201)},
		{CFClientVersion: "bad\x00version"},
	}
	for i, params := range bad {
		if err := params.Validate(); err == nil {
			t.Fatalf("case %d must be rejected: %+v", i, params)
		}
	}

	customised := Params{APIVersion: "v0b9999"}
	if !customised.Customised() {
		t.Fatal("override must report customised")
	}
	if got := customised.WithFallbacks(); got.UserAgent != DefaultUserAgent || got.APIVersion != "v0b9999" {
		t.Fatalf("fallbacks must fill only empty fields: %+v", got)
	}
}

// TestRegisterRequestShape verifies the wire request mimics wgcf v2.3.0: empty
// install_id/fcm_token, curve25519 key type, Android 16.0.0, RFC3339Nano TOS.
func TestRegisterRequestShape(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0a5641/reg" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("User-Agent") != DefaultUserAgent || r.Header.Get("CF-Client-Version") != DefaultCFClientVersion {
			t.Errorf("missing app headers: %+v", r.Header)
		}
		if r.Header.Get("Connection") != "Keep-Alive" {
			t.Errorf("missing keep-alive header")
		}
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"d1","token":"t1","config":{"client_id":"CQgJ","interface":{"addresses":{"v4":"172.16.0.2","v6":"2606:4700::2"}},"peers":[{"public_key":"pk","endpoint":{"host":"engage.cloudflareclient.com","ports":[2408]}}]}}`))
	}))
	defer server.Close()

	client := NewClientFor(server.URL, http.DefaultClient, Defaults())
	tos := time.Date(2026, 12, 13, 10, 30, 0, 123456789, time.UTC)
	reg, err := client.Register(t.Context(), "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=", tos)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if reg.AddressV4 != "172.16.0.2" || reg.EndpointPort != 2408 || reg.PeerPublicKey != "pk" {
		t.Fatalf("unexpected registration parse: %+v", reg)
	}
	for field, want := range map[string]string{
		"key":           "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		"key_type":      "curve25519",
		"tunnel_type":   "wireguard",
		"type":          "Android",
		"os_version":    "16.0.0",
		"model":         "PC",
		"locale":        "en_US",
		"install_id":    "",
		"fcm_token":     "",
		"serial_number": "",
	} {
		if got, _ := captured[field].(string); got != want {
			t.Fatalf("field %s = %q, want %q (body: %+v)", field, got, want, captured)
		}
	}
	if got, _ := captured["tos"].(string); got != tos.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("tos format mismatch: %q", got)
	}
}

func TestRegisterSplitsEndpointHostPort(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		wantHost string
		wantPort int
	}{
		{
			name:     "host with explicit port",
			endpoint: `{"host":"engage.cloudflareclient.com:2408","ports":[500,1701,2408]}`,
			wantHost: "engage.cloudflareclient.com",
			wantPort: 2408,
		},
		{
			name:     "ipv4 with zero port falls back to ports list",
			endpoint: `{"v4":"162.159.192.1:0","ports":[2408,500]}`,
			wantHost: "162.159.192.1",
			wantPort: 2408,
		},
		{
			name:     "ipv6 bracketed with zero port",
			endpoint: `{"v6":"[2606:4700:d0::a29f:c001]:0","ports":[1701]}`,
			wantHost: "2606:4700:d0::a29f:c001",
			wantPort: 1701,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"d1","token":"t1","config":{"client_id":"CQgJ","interface":{"addresses":{"v4":"172.16.0.2","v6":"2606:4700::2"}},"peers":[{"public_key":"pk","endpoint":` + tc.endpoint + `}]}}`))
			}))
			defer server.Close()
			client := NewClientFor(server.URL, http.DefaultClient, Defaults())
			defer client.CloseIdleConnections()
			reg, err := client.Register(t.Context(), "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=", time.Now().UTC())
			if err != nil {
				t.Fatalf("register: %v", err)
			}
			if reg.EndpointHost != tc.wantHost || reg.EndpointPort != tc.wantPort {
				t.Fatalf("got %s:%d, want %s:%d", reg.EndpointHost, reg.EndpointPort, tc.wantHost, tc.wantPort)
			}
		})
	}
}

func TestRateLimitedAndLicenseScrub(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/account") {
			w.WriteHeader(http.StatusForbidden)
			// Echo the secret like a sloppy upstream error page.
			_, _ = w.Write([]byte(`{"message":"invalid license SECRET-KEY-123"}`))
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":429,"message":"rate limited"}`))
	}))
	defer server.Close()

	client := NewClientFor(server.URL, http.DefaultClient, Defaults())
	_, err := client.Register(t.Context(), "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=", time.Now().UTC())
	apiErr, ok := err.(*APIError)
	if !ok || !apiErr.RateLimited() {
		t.Fatalf("register 429 must surface as a rate-limited APIError: %v", err)
	}

	err = client.SetLicense(t.Context(), "device", "token", "SECRET-KEY-123")
	if err == nil {
		t.Fatal("license refusal must error")
	}
	if strings.Contains(err.Error(), "SECRET-KEY-123") {
		t.Fatalf("license key must be scrubbed from the error: %v", err)
	}
}
