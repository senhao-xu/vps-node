package agentruntime

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	defaultPublicIPURL    = "https://api.ipify.org"
	defaultPublicIPv6URL  = "https://api6.ipify.org"
	publicIPCacheTTL      = 30 * time.Minute
	publicIPFailTTL       = 5 * time.Minute
	publicIPFetchTimeout  = 5 * time.Second
	publicIPResponseLimit = 64
)

// ipv6RouteProbeAddr is a global unicast address used only for a local route
// lookup; nothing is ever sent to it.
const ipv6RouteProbeAddr = "[2606:4700:4700::1111]:53"

var (
	cgnatPrefix          = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix        = netip.MustParsePrefix("0.0.0.0/8")
	awsIMDSv6Prefix      = netip.MustParsePrefix("fd00:ec2::254/128")
	alibabaMetaPrefix    = netip.MustParsePrefix("100.100.100.200/32")
	nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalPrefix     = netip.MustParsePrefix("64:ff9b:1::/48")
)

func isNonPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) ||
		thisNetPrefix.Contains(addr) ||
		awsIMDSv6Prefix.Contains(addr) ||
		alibabaMetaPrefix.Contains(addr) ||
		nat64WellKnownPrefix.Contains(addr) ||
		nat64LocalPrefix.Contains(addr)
}

type ipFamilyCache struct {
	value     string
	fetchedAt time.Time
	failedAt  time.Time
}

// PublicIPResult is the outcome of one address family's public IP lookup.
type PublicIPResult struct {
	// Address is the last confirmed public address; empty when none is known.
	Address string
	// ProbeFailed is set when the host can route packets of this family but the
	// probe endpoint could not confirm an address: the report is inconclusive,
	// not "the host has no address of this family".
	ProbeFailed bool
}

type PublicIPProvider struct {
	staticIP   string
	staticIPv6 string
	url        string
	url6       string
	client4    *http.Client
	client6    *http.Client
	// hasIPv6Route reports whether the host can route to a global IPv6 address.
	// Replaceable so the IPv6 lookup is testable on IPv4-only machines.
	hasIPv6Route func() bool

	mu sync.Mutex
	v4 ipFamilyCache
	v6 ipFamilyCache
}

func dialTCP6(ctx context.Context, _, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp6", addr)
}

func NewPublicIPProvider(staticIP, staticIPv6, url, url6 string) *PublicIPProvider {
	if strings.TrimSpace(url) == "" {
		url = defaultPublicIPURL
	}
	if strings.TrimSpace(url6) == "" {
		url6 = defaultPublicIPv6URL
	}
	t4 := http.DefaultTransport.(*http.Transport).Clone()
	t4.DialContext = dialTCP4
	t6 := http.DefaultTransport.(*http.Transport).Clone()
	t6.DialContext = dialTCP6
	return &PublicIPProvider{
		staticIP:     strings.TrimSpace(staticIP),
		staticIPv6:   strings.TrimSpace(staticIPv6),
		url:          url,
		url6:         url6,
		client4:      &http.Client{Timeout: publicIPFetchTimeout, Transport: t4},
		client6:      &http.Client{Timeout: publicIPFetchTimeout, Transport: t6},
		hasIPv6Route: hasIPv6Route,
	}
}

func (p *PublicIPProvider) Get(ctx context.Context) string {
	return p.lookup(ctx, p.staticIP, p.url, &p.v4, false).Address
}

// Get6 reports the public IPv6. An empty Address means the host has no IPv6
// route, unless ProbeFailed is set: then the lookup was inconclusive and the
// address is merely unknown.
func (p *PublicIPProvider) Get6(ctx context.Context) PublicIPResult {
	return p.lookup(ctx, p.staticIPv6, p.url6, &p.v6, true)
}

// Invalidate expires the cached result of both address families so the next
// lookup probes again instead of serving the 30-minute cache or the 5-minute
// failure backoff. The last confirmed addresses are kept: a probe that fails
// after an invalidation still reports them, flagged as unconfirmed.
func (p *PublicIPProvider) Invalidate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.v4.fetchedAt = time.Time{}
	p.v4.failedAt = time.Time{}
	p.v6.fetchedAt = time.Time{}
	p.v6.failedAt = time.Time{}
}

// hasIPv6Route reports whether this host has a route to a global IPv6 address.
// Connecting a UDP socket only makes the kernel resolve the route: no neighbor
// discovery runs and no packet is sent, so it returns immediately either way.
func hasIPv6Route() bool {
	conn, err := net.Dial("udp6", ipv6RouteProbeAddr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (p *PublicIPProvider) lookup(ctx context.Context, static, url string, cache *ipFamilyCache, wantV6 bool) PublicIPResult {
	if static != "" {
		return PublicIPResult{Address: static}
	}
	if wantV6 && !p.hasIPv6Route() {
		// Without a route "no IPv6" is definitive, so an address cached from
		// before the route went away must not keep being reported.
		p.mu.Lock()
		*cache = ipFamilyCache{}
		p.mu.Unlock()
		return PublicIPResult{}
	}
	p.mu.Lock()
	if cache.value != "" && time.Since(cache.fetchedAt) < publicIPCacheTTL {
		result := PublicIPResult{Address: cache.value}
		p.mu.Unlock()
		return result
	}
	if !cache.failedAt.IsZero() && time.Since(cache.failedAt) < publicIPFailTTL {
		result := PublicIPResult{Address: cache.value, ProbeFailed: true}
		p.mu.Unlock()
		return result
	}
	p.mu.Unlock()

	ip := p.fetch(ctx, url, wantV6)
	p.mu.Lock()
	if ip != "" {
		cache.value = ip
		cache.fetchedAt = time.Now()
		cache.failedAt = time.Time{}
	} else {
		cache.failedAt = time.Now()
	}
	// A failed probe keeps serving the last confirmed address, flagged as
	// unconfirmed.
	result := PublicIPResult{Address: ip}
	if ip == "" {
		result = PublicIPResult{Address: cache.value, ProbeFailed: true}
	}
	p.mu.Unlock()
	return result
}

func (p *PublicIPProvider) fetch(ctx context.Context, url string, wantV6 bool) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	client := p.client4
	if wantV6 {
		client = p.client6
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, publicIPResponseLimit))
	if err != nil {
		return ""
	}
	return normalizePublicIP(string(body), wantV6)
}

func normalizePublicIP(raw string, wantV6 bool) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if addr.Is4In6() {
		return ""
	}
	if wantV6 != addr.Is6() {
		return ""
	}
	if isNonPublicAddr(addr) {
		return ""
	}
	if ip := net.ParseIP(addr.String()); ip == nil {
		return ""
	}
	return addr.String()
}
