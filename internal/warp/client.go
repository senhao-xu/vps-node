// Package warp implements the Cloudflare WARP registration client: the same
// calls the 1.1.1.1 Android app (and wgcf) make to create a device, read it
// back, attach a WARP+ license key, and delete it. Request constants (API
// version path, user agent, client-version header) have changed across CF app
// releases, so they are data: built-in defaults plus an owner override stored
// in the panel settings under the key handled by the web layer.
package warp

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
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAPIURL is the Cloudflare client API. Tests point Client elsewhere.
	DefaultAPIURL = "https://api.cloudflareclient.com"
	// DefaultAPIVersion is the path segment pinned to wgcf v2.3.0 (2026-09);
	// the owner override exists because CF rotates it.
	DefaultAPIVersion = "v0a5641"
	// DefaultUserAgent / DefaultCFClientVersion imitate the Android app.
	DefaultUserAgent       = "1.1.1.1/6.38.9-5641 (Android 16.0.0)"
	DefaultCFClientVersion = "a-6.38.9-5641"

	responseLimit = 1 << 20
)

// Params are the registration request constants. Empty fields fall back to
// the built-in defaults.
type Params struct {
	APIVersion      string `json:"api_version"`
	UserAgent       string `json:"user_agent"`
	CFClientVersion string `json:"cf_client_version"`
}

// Defaults are the built-in request constants.
func Defaults() Params {
	return Params{
		APIVersion:      DefaultAPIVersion,
		UserAgent:       DefaultUserAgent,
		CFClientVersion: DefaultCFClientVersion,
	}
}

// WithFallbacks fills empty fields from the built-in defaults.
func (p Params) WithFallbacks() Params {
	merged := Defaults()
	if p.APIVersion != "" {
		merged.APIVersion = p.APIVersion
	}
	if p.UserAgent != "" {
		merged.UserAgent = p.UserAgent
	}
	if p.CFClientVersion != "" {
		merged.CFClientVersion = p.CFClientVersion
	}
	return merged
}

// Customised reports whether any request constant was overridden.
func (p Params) Customised() bool {
	filled := p.WithFallbacks()
	defaults := Defaults()
	return filled.APIVersion != defaults.APIVersion ||
		filled.UserAgent != defaults.UserAgent ||
		filled.CFClientVersion != defaults.CFClientVersion
}

var apiVersionPattern = regexp.MustCompile(`^v[0-9a-z]{2,20}$`)

// Validate refuses values that cannot be a URL path segment or an HTTP header
// value, so an owner override can never smuggle in a malformed request.
func (p Params) Validate() error {
	filled := p.WithFallbacks()
	if !apiVersionPattern.MatchString(filled.APIVersion) {
		return fmt.Errorf("api_version must look like v0a5641")
	}
	for _, field := range []struct{ name, value string }{
		{"user_agent", filled.UserAgent},
		{"cf_client_version", filled.CFClientVersion},
	} {
		if len(field.value) == 0 || len(field.value) > 200 {
			return fmt.Errorf("%s must be 1-200 characters", field.name)
		}
		for _, r := range field.value {
			if r < 0x20 || r > 0x7e {
				return fmt.Errorf("%s must contain printable ASCII only", field.name)
			}
		}
	}
	return nil
}

// APIError is a non-2xx registration answer. Status 429 means Cloudflare is
// rate-limiting /reg and the caller should retry with backoff.
type APIError struct {
	Status  int
	Code    int
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("cloudflare api: %d %s", e.Status, e.Message)
	}
	return fmt.Sprintf("cloudflare api: %d", e.Status)
}

// RateLimited reports whether the error is the /reg rate-limit response.
func (e *APIError) RateLimited() bool {
	return e.Status == http.StatusTooManyRequests
}

// Registration is what the panel keeps from a registration answer. EndpointHost
// is normalized without a port; AddressV4/V6 arrive without prefixes.
type Registration struct {
	ID            string
	Token         string
	License       string
	AccountType   string
	ClientID      string
	PeerPublicKey string
	EndpointHost  string
	EndpointPort  int
	AddressV4     string
	AddressV6     string
}

// GenerateKeyPair returns a base64 std-encoded wireguard key pair for one
// device. WireGuard uses curve25519, which crypto/ecdh X25519 provides.
func GenerateKeyPair() (privateKey, publicKey string, err error) {
	key, err := ecdhX25519Generate()
	if err != nil {
		return "", "", err
	}
	private := base64.StdEncoding.EncodeToString(key.Bytes())
	public := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	return private, public, nil
}

// Client talks to the Cloudflare client API. Requests imitate the Android
// app: an OkHttp-shaped uTLS ClientHello and the app's identifying headers.
type Client struct {
	base   string
	hc     *http.Client
	params Params
}

// NewClient builds a client whose TLS handshakes imitate the Android app.
func NewClient(params Params) *Client {
	return &Client{
		base:   DefaultAPIURL,
		hc:     utlsHTTPClient(params.WithFallbacks()),
		params: params.WithFallbacks(),
	}
}

// NewClientFor overrides the base URL and HTTP client (tests inject a fake
// API served over plain HTTP).
func NewClientFor(base string, hc *http.Client, params Params) *Client {
	return &Client{base: base, hc: hc, params: params.WithFallbacks()}
}

// CloseIdleConnections releases idle keep-alive connections held by this
// client's transport.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.hc != nil {
		c.hc.CloseIdleConnections()
	}
}

type registerRequest struct {
	FcmToken     string `json:"fcm_token"`
	InstallID    string `json:"install_id"`
	Key          string `json:"key"`
	KeyType      string `json:"key_type"`
	Locale       string `json:"locale"`
	Model        string `json:"model"`
	OSVersion    string `json:"os_version"`
	SerialNumber string `json:"serial_number"`
	TOS          string `json:"tos"`
	TunnelType   string `json:"tunnel_type"`
	Type         string `json:"type"`
}

type registerResponse struct {
	ID      string `json:"id"`
	Token   string `json:"token"`
	Account struct {
		License     string `json:"license"`
		AccountType string `json:"account_type"`
	} `json:"account"`
	Config struct {
		ClientID  string `json:"client_id"`
		Interface struct {
			Addresses struct {
				V4 string `json:"v4"`
				V6 string `json:"v6"`
			} `json:"addresses"`
		} `json:"interface"`
		Peers []struct {
			PublicKey string `json:"public_key"`
			Endpoint  struct {
				Host  string `json:"host"`
				V4    string `json:"v4"`
				V6    string `json:"v6"`
				Ports []int  `json:"ports"`
			} `json:"endpoint"`
		} `json:"peers"`
	} `json:"config"`
}

// Register creates an anonymous device for the given wireguard public key.
// tos is the moment the owner accepted Cloudflare's terms; callers must gate
// the click on UI text linking the terms.
func (c *Client) Register(ctx context.Context, publicKey string, tos time.Time) (Registration, error) {
	body := registerRequest{
		FcmToken:     "",
		InstallID:    "",
		Key:          publicKey,
		KeyType:      "curve25519",
		Locale:       "en_US",
		Model:        "PC",
		OSVersion:    "16.0.0",
		SerialNumber: "",
		TOS:          tos.UTC().Format(time.RFC3339Nano),
		TunnelType:   "wireguard",
		Type:         "Android",
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return Registration{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(c.base, "/")+"/"+c.params.APIVersion+"/reg", bytes.NewReader(buf))
	if err != nil {
		return Registration{}, err
	}
	c.identify(req)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	respBody, err := c.do(req)
	if err != nil {
		return Registration{}, err
	}
	var parsed registerResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Registration{}, fmt.Errorf("decode registration: %w", err)
	}
	if parsed.ID == "" || parsed.Token == "" {
		return Registration{}, errors.New("registration answer missing id/token")
	}
	out := Registration{
		ID:           parsed.ID,
		Token:        parsed.Token,
		License:      parsed.Account.License,
		AccountType:  parsed.Account.AccountType,
		ClientID:     parsed.Config.ClientID,
		AddressV4:    parsed.Config.Interface.Addresses.V4,
		AddressV6:    parsed.Config.Interface.Addresses.V6,
		EndpointHost: DefaultEndpointHost,
		EndpointPort: DefaultEndpointPort,
	}
	if len(parsed.Config.Peers) > 0 {
		peer := parsed.Config.Peers[0]
		out.PeerPublicKey = peer.PublicKey
		rawEndpoint := peer.Endpoint.Host
		if rawEndpoint == "" {
			rawEndpoint = peer.Endpoint.V4
		}
		if rawEndpoint == "" {
			rawEndpoint = peer.Endpoint.V6
		}
		parsedPort := 0
		if host, port := splitEndpointHostPort(rawEndpoint); host != "" {
			out.EndpointHost = host
			if port > 0 {
				out.EndpointPort = port
				parsedPort = port
			}
		}
		if parsedPort == 0 && len(peer.Endpoint.Ports) > 0 && peer.Endpoint.Ports[0] > 0 {
			out.EndpointPort = peer.Endpoint.Ports[0]
		}
	}
	return out, nil
}

func splitEndpointHostPort(raw string) (string, int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0
	}
	if host, portText, err := net.SplitHostPort(raw); err == nil {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			port = 0
		}
		return strings.TrimSpace(host), port
	}
	return strings.Trim(raw, "[]"), 0
}

// SetLicense binds a WARP+ license key to the device (the 1.1.1.1 app call
// behind redeeming a key; wgcf's update --license). The key is the only secret
// of the request: an echo of it in Cloudflare's error text is scrubbed so no
// log line or response can carry it.
func (c *Client) SetLicense(ctx context.Context, id, token, key string) error {
	buf, _ := json.Marshal(map[string]string{"license": key})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		strings.TrimSuffix(c.base, "/")+"/"+c.params.APIVersion+"/reg/"+url.PathEscape(id)+"/account", bytes.NewReader(buf))
	if err != nil {
		return err
	}
	c.identify(req)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	_, err = c.do(req)
	if err != nil && key != "" {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			scrubbed := *apiErr
			scrubbed.Message = strings.ReplaceAll(scrubbed.Message, key, "***")
			return &scrubbed
		}
		if errors.Is(err, context.Canceled) {
			if strings.Contains(err.Error(), key) {
				return fmt.Errorf("%s: %w", strings.ReplaceAll(err.Error(), key, "***"), context.Canceled)
			}
			return err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if strings.Contains(err.Error(), key) {
				return fmt.Errorf("%s: %w", strings.ReplaceAll(err.Error(), key, "***"), context.DeadlineExceeded)
			}
			return err
		}
		return errors.New(strings.ReplaceAll(err.Error(), key, "***"))
	}
	return err
}

// Delete removes the panel's own device; an already-gone 404 is success.
func (c *Client) Delete(ctx context.Context, id, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		strings.TrimSuffix(c.base, "/")+"/"+c.params.APIVersion+"/reg/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	c.identify(req)
	req.Header.Set("Authorization", "Bearer "+token)
	if err := c.doErrorOnly(req); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}

func (c *Client) identify(req *http.Request) {
	req.Header.Set("User-Agent", c.params.UserAgent)
	req.Header.Set("CF-Client-Version", c.params.CFClientVersion)
	req.Header.Del("Accept")
	req.Header.Set("Connection", "Keep-Alive")
}

func (c *Client) do(req *http.Request) ([]byte, error) {
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, decodeAPIError(resp.StatusCode, data)
	}
	return data, nil
}

func (c *Client) doErrorOnly(req *http.Request) error {
	_, err := c.do(req)
	return err
}

func decodeAPIError(status int, body []byte) error {
	apiErr := &APIError{Status: status}
	var parsed struct {
		Code    int    `json:"code"`
		Errors  []any  `json:"errors"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		apiErr.Code = parsed.Code
		apiErr.Message = strings.TrimSpace(parsed.Message)
	}
	if apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
	}
	if len(apiErr.Message) > 200 {
		apiErr.Message = apiErr.Message[:200]
	}
	return apiErr
}
