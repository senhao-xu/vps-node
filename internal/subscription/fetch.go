package subscription

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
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

var (
	errTooManyRedirects    = errors.New("too many redirects")
	errBlockedIP           = errors.New("target IP address is blocked")
	errRedirectToPrivateIP = errors.New("redirect to private or loopback IP is not allowed")
	errRedirectDowngrade   = errors.New("redirect from https to http is not allowed")
	errRedirectInvalidURL  = errors.New("redirect target must be an http or https URL with a host")

	cgnatPrefix          = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix        = netip.MustParsePrefix("0.0.0.0/8")
	awsIMDSv6Prefix      = netip.MustParsePrefix("fd00:ec2::254/128")
	alibabaMetaPrefix    = netip.MustParsePrefix("100.100.100.200/32")
	nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalPrefix     = netip.MustParsePrefix("64:ff9b:1::/48")
)

type fetchPolicyKey struct{}

// fetchPolicy tracks per-request SSRF state across redirect hops. An admin may
// explicitly point a custom node at an in-network/private address, so direct
// fetches to private/loopback IPs are allowed; however, link-local/metadata,
// multicast, and unspecified addresses are always blocked, and a request whose
// initial target resolved to a public IP cannot redirect onto private,
// loopback, ULA, or CGNAT space.
type fetchPolicy struct {
	mu               sync.Mutex
	initialChecked   bool
	initialWasPublic bool
	redirected       bool
}

func (p *fetchPolicy) recordInitial(ips []netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.initialChecked {
		return
	}
	p.initialChecked = true
	p.initialWasPublic = anyPublicIP(ips)
}

func (p *fetchPolicy) setRedirected() {
	p.mu.Lock()
	p.redirected = true
	p.mu.Unlock()
}

func (p *fetchPolicy) state() (initialChecked, initialWasPublic, redirected bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.initialChecked, p.initialWasPublic, p.redirected
}

type ipLookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)
type rawDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func defaultLookupNetIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func resolveHostIPs(ctx context.Context, host string, lookup ipLookupFunc) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for host")
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.Unmap())
	}
	return out, nil
}

// isAlwaysBlockedIP reports whether ip belongs to link-local / cloud metadata
// (169.254.0.0/16, fe80::/10, AWS IPv6 IMDS, Alibaba metadata, NAT64),
// multicast, or unspecified (0.0.0.0/8, ::) space.
func isAlwaysBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	return ip.IsUnspecified() ||
		thisNetPrefix.Contains(ip) ||
		awsIMDSv6Prefix.Contains(ip) ||
		alibabaMetaPrefix.Contains(ip) ||
		nat64WellKnownPrefix.Contains(ip) ||
		nat64LocalPrefix.Contains(ip) ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast()
}

// IsPrivateOrSpecialIP reports whether ip is non-public (always-blocked,
// loopback, RFC1918, ULA fc00::/7, or CGNAT 100.64.0.0/10).
func IsPrivateOrSpecialIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if isAlwaysBlockedIP(ip) {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || cgnatPrefix.Contains(ip)
}

func anyPublicIP(ips []netip.Addr) bool {
	for _, ip := range ips {
		if !IsPrivateOrSpecialIP(ip) {
			return true
		}
	}
	return false
}

func validateTargetIPs(ips []netip.Addr, blockPrivate bool) error {
	for _, ip := range ips {
		if isAlwaysBlockedIP(ip) {
			return errBlockedIP
		}
		if blockPrivate && IsPrivateOrSpecialIP(ip) {
			return errRedirectToPrivateIP
		}
	}
	return nil
}

func newFetchClient(insecureSkipVerify bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   FetchTimeout,
		KeepAlive: 30 * time.Second,
	}
	return newFetchClientWithDialer(insecureSkipVerify, defaultLookupNetIP, dialer.DialContext)
}

func newFetchClientWithDialer(insecureSkipVerify bool, lookup ipLookupFunc, rawDial rawDialFunc) *http.Client {
	// Clone the default transport for HTTP/2 tuning, disable environment
	// proxies so DialContext always validates the destination IPs, and disable
	// cross-request keep-alive pooling so redirects never reuse an idle socket
	// established under a different fetchPolicy (e.g. a private hop-0 fetch).
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := resolveHostIPs(ctx, host, lookup)
		if err != nil {
			return nil, err
		}
		policy, _ := ctx.Value(fetchPolicyKey{}).(*fetchPolicy)
		blockPrivate := false
		if policy != nil {
			checked, initialPublic, redirected := policy.state()
			if !redirected {
				if !checked {
					policy.recordInitial(ips)
				}
				// Reject mixed public+private DNS responses on hop 0 too so a
				// public upstream cannot smuggle a private/loopback record.
				if anyPublicIP(ips) {
					blockPrivate = true
				}
			} else if initialPublic {
				blockPrivate = true
			}
		}
		if err := validateTargetIPs(ips, blockPrivate); err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := rawDial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
	if insecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // admin opt-in for self-signed upstreams
	}
	return &http.Client{
		Timeout: FetchTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= MaxFetchRedirects {
				return errTooManyRedirects
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errRedirectInvalidURL
			}
			if req.URL.Hostname() == "" {
				return errRedirectInvalidURL
			}
			if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme == "http" {
				return errRedirectDowngrade
			}
			policy, _ := req.Context().Value(fetchPolicyKey{}).(*fetchPolicy)
			if policy != nil {
				checked, _, _ := policy.state()
				if !checked && len(via) > 0 {
					// If hop 0 reused a keep-alive connection and skipped DialContext,
					// classify the initial host now; fail closed to public on lookup error.
					if initialIPs, err := resolveHostIPs(req.Context(), via[0].URL.Hostname(), lookup); err == nil {
						policy.recordInitial(initialIPs)
					} else {
						policy.mu.Lock()
						if !policy.initialChecked {
							policy.initialChecked = true
							policy.initialWasPublic = true
						}
						policy.mu.Unlock()
					}
				}
				policy.setRedirected()
				_, initialPublic, _ := policy.state()
				targetIPs, err := resolveHostIPs(req.Context(), req.URL.Hostname(), lookup)
				if err != nil {
					return err
				}
				if err := validateTargetIPs(targetIPs, initialPublic); err != nil {
					return err
				}
			}
			return nil
		},
		Transport: transport,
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
// (admin opt-in per custom node). Connections always reject link-local /
// metadata, multicast, and unspecified IPs; redirects reject https->http
// downgrades and prevent public upstreams from redirecting to private/loopback
// addresses.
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
	client := fetchClient
	if insecureSkipVerify {
		client = insecureFetchClient
	}
	return fetchSubscriptionWithClient(ctx, client, rawURL, userAgent)
}

func fetchSubscriptionWithClient(ctx context.Context, client *http.Client, rawURL, userAgent string) (FetchResult, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		// url.Parse embeds the raw (possibly token-carrying) URL in its error.
		return FetchResult{}, fmt.Errorf("invalid subscription URL: %w", sanitizeURLError(err))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return FetchResult{}, fmt.Errorf("subscription URL must be http or https")
	}
	if u.Hostname() == "" {
		return FetchResult{}, fmt.Errorf("subscription URL has no host")
	}
	policy := &fetchPolicy{}
	if ip, parseErr := netip.ParseAddr(u.Hostname()); parseErr == nil {
		ip = ip.Unmap()
		if isAlwaysBlockedIP(ip) {
			return FetchResult{}, fmt.Errorf("fetch subscription: %w", errBlockedIP)
		}
		policy.recordInitial([]netip.Addr{ip})
	}
	reqCtx := context.WithValue(ctx, fetchPolicyKey{}, policy)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, fmt.Errorf("build subscription request: %w", sanitizeURLError(err))
	}
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return FetchResult{}, fmt.Errorf("fetch subscription: %w", sanitizeURLError(err))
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
// or nil when the content is not such a document (or no entry survives
// validation). Entries without name/server/type are skipped individually so a
// single malformed upstream proxy no longer discards the whole subscription.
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
			continue
		}
		name, _ := proxy["name"].(string)
		server, _ := proxy["server"].(string)
		proxyType, _ := proxy["type"].(string)
		if name == "" || server == "" || proxyType == "" {
			continue
		}
		proxies = append(proxies, proxy)
	}
	if len(proxies) == 0 {
		return nil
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
