package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"vps-node/internal/agentclient"
)

const (
	detectionTypeBackRoute = "back_route"

	backRouteCityShanghai  = "shanghai"
	backRouteCityBeijing   = "beijing"
	backRouteCityGuangzhou = "guangzhou"

	backRouteLineFailed  = "检测失败"
	backRouteLineUnknown = "未知"

	backRouteTelecomCN2GIA = "CN2 GIA"
	backRouteTelecomCN2GT  = "CN2 GT"
	backRouteTelecom163    = "163"

	backRouteUnicom9929 = "9929"
	backRouteUnicom4837 = "4837"
	backRouteUnicom169  = "169"

	backRouteMobileCMIN2    = "CMIN2"
	backRouteMobileCMIBasic = "CMI Basic"
	backRouteMobileCMI      = "CMI"

	backRouteASNTelecomCN2  = "AS4809"
	backRouteASNUnicom9929  = "AS9929"
	backRouteASNUnicom4837  = "AS4837"
	backRouteASNMobileCMIN2 = "AS58807"
	backRouteASNMobileCMI   = "AS58453"
)

var backRouteCities = []string{backRouteCityShanghai, backRouteCityBeijing, backRouteCityGuangzhou}

// Carrier target IP tables are copied from the reference project
// (slinxlink/node internal/service/back_route.go). Operator IP segments may
// drift over time — when a classification starts misreporting, fix the
// prefixes/classifiers here only.
var backRouteTargets = map[string]map[string][]string{
	backRouteCityShanghai: {
		"telecom": {"202.96.209.5", "61.129.7.1", "180.169.255.1"},
		"unicom":  {"210.22.97.1", "58.247.0.1", "116.228.111.1"},
		"mobile":  {"211.136.112.50", "117.131.0.1", "120.196.0.1"},
	},
	backRouteCityBeijing: {
		"telecom": {"219.141.140.10", "202.106.0.20", "61.51.0.1"},
		"unicom":  {"123.123.123.123", "202.106.50.1", "60.247.0.1"},
		"mobile":  {"221.130.33.52", "211.137.130.1", "120.197.0.1"},
	},
	backRouteCityGuangzhou: {
		"telecom": {"119.145.0.1", "113.108.0.1", "58.60.0.1"},
		"unicom":  {"210.21.4.1", "120.80.0.1", "183.56.0.1"},
		"mobile":  {"120.196.165.24", "211.139.0.1", "117.135.0.1"},
	},
}

var backRouteCarriers = []string{"telecom", "unicom", "mobile"}

type mtrReport struct {
	Report struct {
		Hubs []struct {
			Host string  `json:"host"`
			ASN  string  `json:"ASN"`
			Loss float64 `json:"Loss%"`
		} `json:"hubs"`
	} `json:"report"`
}

type mtrHop struct {
	IP  string
	ASN string
}

type BackRouteDetector struct {
	mtrPath string
}

func NewBackRouteDetector() *BackRouteDetector {
	return &BackRouteDetector{mtrPath: "mtr"}
}

func (d *BackRouteDetector) Type() string { return detectionTypeBackRoute }

// Run probes the 9 (city, carrier) targets concurrently. One carrier target
// failing all of its fallback IPs degrades that single column to 检测失败 and
// never fails the whole run. params is ignored.
func (d *BackRouteDetector) Run(ctx context.Context, _ json.RawMessage) ([]agentclient.DetectionItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath(d.mtrPath); err != nil {
		return nil, fmt.Errorf("mtr not found: %s (install mtr-tiny on Debian or mtr on RHEL)", d.mtrPath)
	}

	type carrierProbeResult struct {
		cityIndex int
		carrier   string
		line      string
		err       error
	}
	probes := make([]carrierProbeResult, len(backRouteCities)*len(backRouteCarriers))
	var wg sync.WaitGroup
	for cityIndex, city := range backRouteCities {
		targets := backRouteTargets[city]
		for carrierIndex, carrier := range backRouteCarriers {
			probeIndex := cityIndex*len(backRouteCarriers) + carrierIndex
			probes[probeIndex].cityIndex = cityIndex
			probes[probeIndex].carrier = carrier
			wg.Add(1)
			go func(probeIndex int, carrier string, ips []string) {
				defer wg.Done()
				hops, ok, err := d.probe(ctx, ips)
				if err != nil {
					probes[probeIndex].err = err
					return
				}
				line := backRouteLineFailed
				if ok {
					switch carrier {
					case "telecom":
						line = detectTelecomLine(hops)
					case "unicom":
						line = detectUnicomLine(hops)
					case "mobile":
						line = detectMobileLine(hops)
					}
				}
				probes[probeIndex].line = line
			}(probeIndex, carrier, targets[carrier])
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	items := make([]agentclient.BackRouteResultItem, len(backRouteCities))
	for i, city := range backRouteCities {
		items[i] = agentclient.BackRouteResultItem{
			City:    city,
			Telecom: backRouteLineFailed,
			Unicom:  backRouteLineFailed,
			Mobile:  backRouteLineFailed,
		}
	}
	for _, probe := range probes {
		if probe.err != nil {
			return nil, probe.err
		}
		switch probe.carrier {
		case "telecom":
			items[probe.cityIndex].Telecom = probe.line
		case "unicom":
			items[probe.cityIndex].Unicom = probe.line
		case "mobile":
			items[probe.cityIndex].Mobile = probe.line
		}
	}

	results := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		results = append(results, buf)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// probe tries the fallback IPs in order; the first successful mtr report wins.
func (d *BackRouteDetector) probe(ctx context.Context, ips []string) ([]mtrHop, bool, error) {
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		hops, err := d.runMTR(ctx, ip)
		if err == nil {
			return hops, true, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
	}
	return nil, false, nil
}

func (d *BackRouteDetector) runMTR(ctx context.Context, ip string) ([]mtrHop, error) {
	cmd := exec.CommandContext(ctx, d.mtrPath, "-n", "-z", "--tcp", "--port", "80", "--report", "--report-cycles", "5", "--json", ip)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("mtr %s: %w", ip, err)
	}
	return parseMTRHops(out)
}

func parseMTRHops(raw []byte) ([]mtrHop, error) {
	var report mtrReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("parse mtr json: %w", err)
	}
	hops := make([]mtrHop, 0, len(report.Report.Hubs))
	for _, hub := range report.Report.Hubs {
		if hub.Host == "???" || hub.Loss >= 100 {
			continue
		}
		if isPublicIP(hub.Host) {
			hops = append(hops, mtrHop{IP: hub.Host, ASN: normalizeASN(hub.ASN)})
		}
	}
	if len(hops) == 0 {
		return nil, fmt.Errorf("mtr report has no usable public hops")
	}
	return hops, nil
}

func isPublicIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && !ip.IsPrivate() && !ip.IsLoopback()
}

// normalizeASN maps mtr's unresolved lookup marker (AS???) to an empty ASN
// so classification falls back to the prefix tables for that hop.
func normalizeASN(asn string) string {
	if len(asn) > 2 && asn[:2] == "AS" {
		if _, err := strconv.Atoi(asn[2:]); err == nil {
			return asn
		}
	}
	return ""
}

// ipHasPrefix matches an IPv4 address against a dotted prefix pattern where
// each segment is either a literal or the `*` wildcard. A pattern may be
// shorter than the address, in which case only the leading segments compare.
func ipHasPrefix(ip, pattern string) bool {
	ipParts := strings.Split(ip, ".")
	patternParts := strings.Split(pattern, ".")
	if len(patternParts) > len(ipParts) {
		return false
	}
	for i, part := range patternParts {
		if part == "*" {
			continue
		}
		if ipParts[i] != part {
			return false
		}
	}
	return true
}

var (
	backRouteCMIN2AmbiguousPrefixes = []string{"223.118.*.*", "223.119.*.*", "223.120.*.*"}
	backRouteMobileBasicPrefixes    = []string{"221.183.*.*", "211.136.*.*", "211.137.*.*"}
	backRouteUnicom9929Prefixes     = []string{"210.51.*.*", "218.105.*.*"}
	backRouteUnicom4837Prefixes     = []string{"219.158.*.*"}
)

func ipHasAnyPrefix(ip string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if ipHasPrefix(ip, prefix) {
			return true
		}
	}
	return false
}

// hopMatchesASN reports whether the hop originates from the carrier ASN.
// Prefixes are only consulted when `mtr -z` could not resolve the hop's ASN.
func hopMatchesASN(hop mtrHop, asn string, fallbackPrefixes []string) bool {
	if hop.ASN == asn {
		return true
	}
	return hop.ASN == "" && ipHasAnyPrefix(hop.IP, fallbackPrefixes)
}

func detectTelecomLine(hops []mtrHop) string {
	cn2 := 0
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNTelecomCN2, []string{"59.43.*.*"}) {
			cn2++
		}
	}
	switch {
	case cn2 >= 2:
		return backRouteTelecomCN2GIA
	case cn2 == 1:
		return backRouteTelecomCN2GT
	default:
		return backRouteTelecom163
	}
}

func detectUnicomLine(hops []mtrHop) string {
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNUnicom9929, backRouteUnicom9929Prefixes) {
			return backRouteUnicom9929
		}
	}
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNUnicom4837, backRouteUnicom4837Prefixes) {
			return backRouteUnicom4837
		}
	}
	return backRouteUnicom169
}

func detectMobileLine(hops []mtrHop) string {
	for _, hop := range hops {
		if hop.ASN == backRouteASNMobileCMIN2 {
			return backRouteMobileCMIN2
		}
	}
	for _, hop := range hops {
		if hop.ASN == backRouteASNMobileCMI {
			return backRouteMobileCMI
		}
	}
	for _, hop := range hops {
		if hop.ASN == "" && ipHasAnyPrefix(hop.IP, backRouteCMIN2AmbiguousPrefixes) {
			return backRouteLineUnknown
		}
	}
	for _, hop := range hops {
		if hop.ASN == "" && ipHasAnyPrefix(hop.IP, backRouteMobileBasicPrefixes) {
			return backRouteMobileCMIBasic
		}
	}
	return backRouteMobileCMI
}
