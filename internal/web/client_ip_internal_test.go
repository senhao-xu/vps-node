package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestObservedClientIP(t *testing.T) {
	newReq := func(remote string, headers map[string]string) *http.Request {
		r := httptest.NewRequest("POST", "/api/agent/heartbeat", nil)
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return r
	}

	tests := []struct {
		name    string
		remote  string
		headers map[string]string
		want    string
	}{
		{"public peer ignores headers", "203.0.113.5:4444", map[string]string{"X-Forwarded-For": "198.51.100.1"}, "203.0.113.5"},
		{"loopback peer honors xff", "127.0.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.77"}, "203.0.113.77"},
		{"docker peer honors xff chain", "172.18.0.3:5000", map[string]string{"X-Forwarded-For": "198.51.100.9, 10.0.0.2"}, "198.51.100.9"},
		{"private peer honors x-real-ip", "192.168.1.2:5000", map[string]string{"X-Real-IP": "198.51.100.3"}, "198.51.100.3"},
		{"private peer without headers is dropped", "172.17.0.1:5000", nil, ""},
		{"private forwarded value is dropped", "10.1.1.1:5000", map[string]string{"X-Forwarded-For": "172.20.0.9"}, ""},
		{"invalid peer falls back to raw", "not-an-addr", nil, "not-an-addr"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := observedClientIP(newReq(tt.remote, tt.headers)); got != tt.want {
				t.Fatalf("observedClientIP()=%q want %q", got, tt.want)
			}
		})
	}
}

func TestHandlerClientIPTrustedProxies(t *testing.T) {
	newReq := func(remote string, headers map[string]string) *http.Request {
		r := httptest.NewRequest("POST", "/api/admin/login", nil)
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return r
	}

	// Default (no trusted proxies): MUST always return raw peer address.
	defaultHandler := &Handler{}
	if got := defaultHandler.clientIP(newReq("127.0.0.1:4000", map[string]string{
		"X-Forwarded-For": "203.0.113.9",
		"X-Real-IP":       "203.0.113.10",
	})); got != "127.0.0.1" {
		t.Fatalf("default clientIP must ignore proxy headers, got %q", got)
	}

	prefixes, err := parseTrustedProxies([]string{"127.0.0.1", "172.16.0.0/12", "::1"})
	if err != nil {
		t.Fatalf("parseTrustedProxies: %v", err)
	}
	trustedHandler := &Handler{trustedProxies: prefixes}

	tests := []struct {
		name    string
		remote  string
		headers map[string]string
		want    string
	}{
		{
			name:    "untrusted peer ignores forged XFF",
			remote:  "198.51.100.7:5000",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.1", "X-Real-IP": "203.0.113.2"},
			want:    "198.51.100.7",
		},
		{
			name:    "trusted proxy extracts right-most untrusted IP ignoring spoofed left-most",
			remote:  "172.18.0.2:5000",
			headers: map[string]string{"X-Forwarded-For": "1.1.1.1, 203.0.113.42, 172.18.0.5"},
			want:    "203.0.113.42",
		},
		{
			name:    "trusted loopback single XFF hop",
			remote:  "127.0.0.1:5000",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.20"},
			want:    "198.51.100.20",
		},
		{
			name:    "trusted proxy falls back to X-Real-IP when XFF absent",
			remote:  "172.18.0.2:5000",
			headers: map[string]string{"X-Real-IP": "198.51.100.30"},
			want:    "198.51.100.30",
		},
		{
			name:    "trusted proxy falls back to peer when all XFF hops are trusted and no X-Real-IP",
			remote:  "172.18.0.2:5000",
			headers: map[string]string{"X-Forwarded-For": "127.0.0.1, 172.18.0.9"},
			want:    "172.18.0.2",
		},
		{
			name:    "trusted proxy rejects malformed right-most XFF and falls back to peer",
			remote:  "127.0.0.1:5000",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.1, not-an-ip"},
			want:    "127.0.0.1",
		},
		{
			name:    "trusted IPv6 loopback extracts client IP",
			remote:  "[::1]:5000",
			headers: map[string]string{"X-Forwarded-For": "2001:db8::5"},
			want:    "2001:db8::5",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := trustedHandler.clientIP(newReq(tt.remote, tt.headers)); got != tt.want {
				t.Fatalf("trustedHandler.clientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}
