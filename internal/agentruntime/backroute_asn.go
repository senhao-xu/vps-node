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
//     addresses so a broken resolver cannot stop the lookup.
//  2. DoH TXT `<reversed-ip>.origin.asn.cymru.com` against by-IP resolvers
//     (no domain resolution needed), for networks where outbound TCP 43 is
//     filtered.
//
// Every answer is validated: the returned prefix must actually cover the
// queried IP. Tampered or misparsed answers (observed in the wild on 1.1.1.1
// DoH paths that reinterpret the queried name) are discarded, letting the
// next resolver or the classifier's prefix tables take over.
type backRouteASNResolver struct {
	whoisAddrs  []string
	dohBases    []string
	whoisBudget time.Duration
	dohBudget   time.Duration
	parallel    int
}

func newBackRouteASNResolver() *backRouteASNResolver {
	return &backRouteASNResolver{
		whoisAddrs:  []string{"whois.cymru.com:43", "216.31.12.17:43", "216.31.12.15:43"},
		dohBases:    []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/resolve", "https://185.222.222.222/dns-query"},
		whoisBudget: 10 * time.Second,
		dohBudget:   15 * time.Second,
		parallel:    4,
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

	wctx, cancel := context.WithTimeout(ctx, r.whoisBudget)
	for _, addr := range r.whoisAddrs {
		for ip, asn := range r.bulkWhois(wctx, addr, ipsMissing(out, uniq)) {
			out[ip] = asn
		}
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

	raw, err := io.ReadAll(conn)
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
			for _, base := range r.dohBases {
				if ctx.Err() != nil {
					return
				}
				asn, ok := r.dohTXT(ctx, base, ip)
				if !ok {
					continue
				}
				mu.Lock()
				out[ip] = asn
				mu.Unlock()
				return
			}
		}(ip)
	}
	wg.Wait()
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
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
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
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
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
		asn := strings.TrimSpace(fields[0])
		if _, err := strconv.Atoi(asn); err != nil {
			continue
		}
		if !cidrCovers(strings.TrimSpace(fields[1]), ip) {
			continue
		}
		return asn, true
	}
	return "", false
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
	asn = ""
	for _, token := range strings.Fields(fields[0]) {
		if _, err := strconv.Atoi(token); err == nil {
			asn = token
		}
	}
	if asn == "" {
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
