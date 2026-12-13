package agentruntime

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// backRouteASNResolver resolves hop IPs to AS numbers for back-route
// classification. mtr no longer runs with -z because its per-hop lookups
// silently fail on hosts where the resolver cannot answer for
// whois.cymru.com (e.g. Aliyun internal DNS returns SERVFAIL), leaving every
// hop as AS???. The chain is:
//
//  1. Team Cymru bulk whois over TCP 43 — hostname first, then hardcoded
//     addresses so a broken resolver cannot stop the lookup; each address
//     gets a short dial budget because outbound TCP 43 is commonly filtered.
//  2. DoH TXT `<reversed-ip>.origin.asn.cymru.com` against by-IP resolvers
//     (no domain resolution needed), raced concurrently per IP because some
//     paths intermittently return tampered answers.
//
// Every answer is validated: the returned prefix must actually cover the
// queried IP. Tampered or misparsed answers are discarded. Successful
// lookups are cached in memory for a day, so later runs stay stable even
// when the network path to every resolver is flaky.
const (
	maxWhoisResponseBytes = 256 * 1024
	maxDoHResponseBytes   = 64 * 1024
	maxASNCacheEntries    = 4096
)

type backRouteASNResolver struct {
	whoisAddrs  []string
	dohBases    []string
	whoisBudget time.Duration
	whoisDial   time.Duration
	dohBudget   time.Duration
	dohQuery    time.Duration
	parallel    int
	cacheTTL    time.Duration
	maxCache    int
	cacheMu     sync.Mutex
	cache       map[string]asnCacheEntry
}

type asnCacheEntry struct {
	asn     string
	expires time.Time
}

func newBackRouteASNResolver() *backRouteASNResolver {
	return &backRouteASNResolver{
		whoisAddrs:  []string{"whois.cymru.com:43", "216.31.12.17:43", "216.31.12.15:43"},
		dohBases:    []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/resolve", "https://185.222.222.222/dns-query"},
		whoisBudget: 8 * time.Second,
		whoisDial:   4 * time.Second,
		dohBudget:   20 * time.Second,
		dohQuery:    6 * time.Second,
		parallel:    4,
		cacheTTL:    24 * time.Hour,
	}
}

// resolve maps IPs to bare AS numbers ("4809"). It never fails: on total
// lookup failure the map stays empty and classifiers fall back to prefixes.
func (r *backRouteASNResolver) resolve(ctx context.Context, ips []string) map[string]string {
	out := make(map[string]string, len(ips))
	uniq := uniqIPs(ips)
	if len(uniq) == 0 {
		return out
	}
	missing := r.cachedInto(uniq, out)
	if len(missing) == 0 {
		return out
	}

	wctx, cancel := context.WithTimeout(ctx, r.whoisBudget)
	for _, addr := range r.whoisAddrs {
		actx, acancel := context.WithTimeout(wctx, r.whoisDial)
		for ip, asn := range r.bulkWhois(actx, addr, ipsMissing(out, uniq)) {
			out[ip] = asn
			r.cacheStore(ip, asn)
		}
		acancel()
		if wctx.Err() != nil || len(out) == len(uniq) {
			break
		}
	}
	cancel()

	remaining := ipsMissing(out, uniq)
	if len(remaining) > 0 {
		dctx, dcancel := context.WithTimeout(ctx, r.dohBudget)
		r.dohResolve(dctx, remaining, out)
		dcancel()
	}
	return out
}

func (r *backRouteASNResolver) cachedInto(ips []string, out map[string]string) []string {
	now := time.Now()
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	var missing []string
	for _, ip := range ips {
		if entry, ok := r.cache[ip]; ok {
			if now.Before(entry.expires) {
				out[ip] = entry.asn
				continue
			}
			delete(r.cache, ip)
		}
		missing = append(missing, ip)
	}
	return missing
}

func (r *backRouteASNResolver) cacheStore(ip, asn string) {
	now := time.Now()
	maxEntries := r.maxCache
	if maxEntries <= 0 {
		maxEntries = maxASNCacheEntries
	}
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if r.cache == nil {
		r.cache = make(map[string]asnCacheEntry)
	}
	if _, exists := r.cache[ip]; !exists && len(r.cache) >= maxEntries {
		for k, entry := range r.cache {
			if !now.Before(entry.expires) {
				delete(r.cache, k)
			}
		}
		for len(r.cache) >= maxEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, entry := range r.cache {
				if first || entry.expires.Before(oldestExp) {
					oldestKey = k
					oldestExp = entry.expires
					first = false
				}
			}
			if first {
				break
			}
			delete(r.cache, oldestKey)
		}
	}
	r.cache[ip] = asnCacheEntry{asn: asn, expires: now.Add(r.cacheTTL)}
}

func (r *backRouteASNResolver) bulkWhois(ctx context.Context, addr string, ips []string) map[string]string {
	out := map[string]string{}
	if len(ips) == 0 {
		return out
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return out
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(r.whoisBudget)
	}
	conn.SetDeadline(deadline)

	var request strings.Builder
	request.WriteString("begin\nverbose\n")
	requested := make(map[string]bool, len(ips))
	for _, ip := range ips {
		request.WriteString(ip)
		request.WriteString("\n")
		requested[ip] = true
	}
	request.WriteString("end\n")
	if _, err := conn.Write([]byte(request.String())); err != nil {
		return out
	}

	raw, err := io.ReadAll(io.LimitReader(conn, maxWhoisResponseBytes))
	if err != nil && len(raw) == 0 {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		ip, asn, ok := parseCymruVerboseLine(line)
		if ok && requested[ip] {
			out[ip] = asn
		}
	}
	return out
}

func (r *backRouteASNResolver) dohResolve(ctx context.Context, ips []string, out map[string]string) {
	var mu sync.Mutex
	sem := make(chan struct{}, r.parallel)
	var wg sync.WaitGroup
	for _, ip := range ips {
		if strings.Count(ip, ".") != 3 {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			if asn, ok := r.dohTXTRace(ctx, ip); ok {
				mu.Lock()
				out[ip] = asn
				mu.Unlock()
				r.cacheStore(ip, asn)
			}
		}(ip)
	}
	wg.Wait()
}

// dohTXTRace queries every DoH base concurrently and takes the first answer
// that survives the prefix-cover check, so a tampering resolver cannot slow
// the rest down by forcing sequential retries.
func (r *backRouteASNResolver) dohTXTRace(ctx context.Context, ip string) (string, bool) {
	type answer struct {
		asn string
		ok  bool
	}
	qctx, cancel := context.WithTimeout(ctx, r.dohQuery)
	defer cancel()
	ch := make(chan answer, len(r.dohBases))
	for _, base := range r.dohBases {
		go func(base string) {
			asn, ok := r.dohTXT(qctx, base, ip)
			ch <- answer{asn: asn, ok: ok}
		}(base)
	}
	for range r.dohBases {
		if a := <-ch; a.ok {
			return a.asn, true
		}
	}
	return "", false
}

type dohResponse struct {
	Status int `json:"Status"`
	Answer []struct {
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"`
}

func (r *backRouteASNResolver) dohTXT(ctx context.Context, base, ip string) (string, bool) {
	name := reversedIP(ip) + ".origin.asn.cymru.com"
	qctx, cancel := context.WithTimeout(ctx, r.dohQuery)
	defer cancel()
	req, err := http.NewRequestWithContext(qctx, http.MethodGet, base+"?name="+url.QueryEscape(name)+"&type=TXT", nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("accept", "application/dns-json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var payload dohResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDoHResponseBytes)).Decode(&payload); err != nil {
		return "", false
	}
	if payload.Status != 0 {
		return "", false
	}
	for _, answer := range payload.Answer {
		if answer.Type != 16 {
			continue
		}
		fields := strings.Split(strings.Trim(answer.Data, `"`), "|")
		if len(fields) < 2 {
			continue
		}
		asn, ok := parseASNField(fields[0])
		if !ok {
			continue
		}
		if !cidrCovers(strings.TrimSpace(fields[1]), ip) {
			continue
		}
		return asn, true
	}
	return "", false
}

// parseASNField extracts the last valid uint32 ASN token from a Cymru ASN
// field (which may carry multiple space-separated ASNs for MOAS prefixes).
func parseASNField(field string) (string, bool) {
	asn := ""
	for _, token := range strings.Fields(field) {
		if _, err := strconv.ParseUint(token, 10, 32); err == nil {
			asn = token
		}
	}
	return asn, asn != ""
}

// parseCymruVerboseLine parses one bulk-whois reply line of the form
// "ASN | IP | BGP prefix | CC | registry | allocated | owner". Multi-origin
// ASN fields take the last numeric token; the prefix must cover the IP.
func parseCymruVerboseLine(line string) (ip, asn string, ok bool) {
	fields := strings.Split(line, "|")
	if len(fields) < 3 {
		return "", "", false
	}
	ip = strings.TrimSpace(fields[1])
	if net.ParseIP(ip) == nil {
		return "", "", false
	}
	asn, ok = parseASNField(fields[0])
	if !ok {
		return "", "", false
	}
	if !cidrCovers(strings.TrimSpace(fields[2]), ip) {
		return "", "", false
	}
	return ip, asn, true
}

func cidrCovers(cidr, ip string) bool {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return false
	}
	parsed := net.ParseIP(ip)
	return parsed != nil && network.Contains(parsed)
}

func reversedIP(ip string) string {
	parts := strings.Split(ip, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}

func uniqIPs(ips []string) []string {
	seen := make(map[string]bool, len(ips))
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		if ip == "" || seen[ip] {
			continue
		}
		seen[ip] = true
		out = append(out, ip)
	}
	return out
}

func ipsMissing(resolved map[string]string, ips []string) []string {
	var missing []string
	for _, ip := range ips {
		if _, ok := resolved[ip]; !ok {
			missing = append(missing, ip)
		}
	}
	return missing
}
