package subscription

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// FetchTimeout bounds a single upstream subscription fetch.
	FetchTimeout = 5 * time.Second
	// MaxFetchBytes caps the upstream response body (1 MiB).
	MaxFetchBytes = 1 << 20
	// MaxFetchRedirects bounds redirect hops to the upstream.
	MaxFetchRedirects = 3
	// CacheTTL is how long a fetched upstream subscription is reused.
	CacheTTL = 5 * time.Minute
	// DefaultUserAgent is sent when a custom node leaves its User-Agent unset.
	DefaultUserAgent = "clash-verge/v2.0.0"
)

var errTooManyRedirects = fmt.Errorf("too many redirects")

func newFetchClient(insecureSkipVerify bool) *http.Client {
	return &http.Client{
		Timeout: FetchTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= MaxFetchRedirects {
				return errTooManyRedirects
			}
			return nil
		},
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureSkipVerify},
		},
	}
}

var (
	fetchClient = newFetchClient(false)
	// insecureFetchClient is only used by admins who explicitly disable TLS
	// verification on a custom node (e.g. a self-signed upstream).
	insecureFetchClient = newFetchClient(true)
)

// FetchResult bundles an upstream subscription body with any valid traffic
// metadata reported by the Subscription-Userinfo response header.
type FetchResult struct {
	Content  string
	Userinfo *Userinfo
}

// FetchSubscription downloads an upstream subscription document with the given
// User-Agent; an empty userAgent falls back to DefaultUserAgent. When
// insecureSkipVerify is true the upstream's TLS certificate is not verified
// (admin opt-in per custom node). SSRF surface is limited to http/https with a
// hard timeout and a response size cap; administrators may legitimately point
// at in-network URLs, so no IP range filtering is applied.
func FetchSubscription(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (string, error) {
	result, err := FetchSubscriptionWithMeta(ctx, rawURL, userAgent, insecureSkipVerify)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// FetchSubscriptionWithMeta performs the same upstream fetch as
// FetchSubscription and additionally parses the Subscription-Userinfo header.
// An empty or whitespace-only upstream payload is treated as a fetch error so
// the caller keeps its previous cache (a stored empty body would defeat the
// cache: cached_content == "" reads as "never fetched" on every render).
func FetchSubscriptionWithMeta(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (FetchResult, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		// url.Parse embeds the raw (possibly token-carrying) URL in its error.
		return FetchResult{}, fmt.Errorf("invalid subscription URL: %w", sanitizeFetchError(err))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return FetchResult{}, fmt.Errorf("subscription URL must be http or https")
	}
	if u.Hostname() == "" {
		return FetchResult{}, fmt.Errorf("subscription URL has no host")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, fmt.Errorf("build subscription request: %w", sanitizeFetchError(err))
	}
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	req.Header.Set("User-Agent", userAgent)
	client := fetchClient
	if insecureSkipVerify {
		client = insecureFetchClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return FetchResult{}, fmt.Errorf("fetch subscription: %w", sanitizeFetchError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FetchResult{}, fmt.Errorf("fetch subscription: upstream returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes+1))
	if err != nil {
		return FetchResult{}, fmt.Errorf("read subscription: %w", err)
	}
	if len(body) > MaxFetchBytes {
		return FetchResult{}, fmt.Errorf("fetch subscription: response exceeds %d bytes", MaxFetchBytes)
	}
	content := string(body)
	if strings.TrimSpace(content) == "" {
		return FetchResult{}, fmt.Errorf("fetch subscription: upstream returned an empty body")
	}
	userinfo, _ := ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))
	return FetchResult{
		Content:  content,
		Userinfo: userinfo,
	}, nil
}

// NormalizeFetchedContent classifies an upstream subscription payload into
// share links and/or Clash proxies. Three payload shapes are supported:
// a Clash YAML document with a proxies: sequence, a base64-encoded list of
// share links, or a plain newline-separated list of share links.
func NormalizeFetchedContent(content string) (links []string, proxies []map[string]any) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, nil
	}
	if proxies := extractClashProxies(trimmed); proxies != nil {
		return nil, proxies
	}
	if decoded, err := decodeBase64(strings.Join(strings.Fields(trimmed), "")); err == nil {
		if lines := shareLinkLines(string(decoded)); len(lines) > 0 {
			return lines, nil
		}
	}
	return shareLinkLines(trimmed), nil
}

// extractClashProxies returns the proxies: sequence of a Clash YAML document,
// or nil when the content is not such a document.
func extractClashProxies(content string) []map[string]any {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil
	}
	raw, ok := doc["proxies"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	proxies := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		proxy, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		name, _ := proxy["name"].(string)
		server, _ := proxy["server"].(string)
		proxyType, _ := proxy["type"].(string)
		if name == "" || server == "" || proxyType == "" {
			return nil
		}
		proxies = append(proxies, proxy)
	}
	return proxies
}

// shareLinkLines returns the non-empty lines of content that look like share
// links (they carry a scheme separator).
func shareLinkLines(content string) []string {
	lines := []string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "://") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// SplitLinkLines splits administrator-entered link content verbatim: every
// non-empty line is kept, even ones that cannot be parsed (general format
// passes them through unchanged).
func SplitLinkLines(content string) []string {
	lines := []string{}
	for _, line := range strings.Split(content, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// sanitizeFetchError strips everything after the host from every *url.Error in
// the error chain: client.Do wraps each redirect hop in a nested *url.Error,
// and url.Parse / http.NewRequestWithContext embed the raw URL (including
// query-string tokens) in their errors. Redacting recursively closes every
// path through which a token-carrying subscription URL could reach logs or
// error responses.
func sanitizeFetchError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	redacted := ""
	if parsed, parseErr := url.Parse(ue.URL); parseErr == nil && parsed.Host != "" {
		redacted = parsed.Scheme + "://" + parsed.Host
	}
	return &url.Error{Op: ue.Op, URL: redacted, Err: sanitizeFetchError(ue.Err)}
}
