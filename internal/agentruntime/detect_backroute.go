package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-node/internal/agentclient"
)

const (
	detectionTypeBackRoute = "back_route"

	backRouteCityShanghai  = "shanghai"
	backRouteCityBeijing   = "beijing"
	backRouteCityGuangzhou = "guangzhou"

	backRouteLineFailed  = "检测失败"
	backRouteLineHidden  = "回程不可见"
	backRouteLineUnknown = "未知"

	backRouteTelecomCN2GIA = "CN2 GIA"
	backRouteTelecomCN2GT  = "CN2 GT"
	backRouteTelecomCTGGIA = "CTGGIA"
	backRouteTelecom163    = "163"

	backRouteUnicom9929  = "9929"
	backRouteUnicom4837  = "4837"
	backRouteUnicom10099 = "10099"
	backRouteUnicom169   = "169"

	backRouteMobileCMIN2    = "CMIN2"
	backRouteMobileCMIBasic = "CMI Basic"
	backRouteMobileCMI      = "CMI"

	backRouteASNTelecomCN2   = "AS4809"
	backRouteASNTelecom163   = "AS4134"
	backRouteASNTelecomCTG   = "AS23764"
	backRouteASNTelecomMetro = "AS4812"
	backRouteASNUnicom9929   = "AS9929"
	backRouteASNUnicom4837   = "AS4837"
	backRouteASNUnicom10099  = "AS10099"
	backRouteASNMobileCMIN2  = "AS58807"
	backRouteASNMobileCMI    = "AS58453"
	backRouteASNMobileCMCC   = "AS9808"

	backRouteMTRTimeout  = 30 * time.Second
	backRouteProbeBudget = 45 * time.Second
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

type backRouteCarrierProbe struct {
	cityIndex int
	carrier   string
	hops      []mtrHop
	clean     bool
	err       error
}

type BackRouteDetector struct {
	mtrPath string
	asn     *backRouteASNResolver
	// Overridable budgets for tests; zero means the defaults above.
	mtrTimeout  time.Duration
	probeBudget time.Duration
}

func NewBackRouteDetector() *BackRouteDetector {
	return &BackRouteDetector{mtrPath: "mtr", asn: newBackRouteASNResolver()}
}

func (d *BackRouteDetector) mtrCap() time.Duration {
	if d.mtrTimeout > 0 {
		return d.mtrTimeout
	}
	return backRouteMTRTimeout
}

func (d *BackRouteDetector) groupBudget() time.Duration {
	if d.probeBudget > 0 {
		return d.probeBudget
	}
	return backRouteProbeBudget
}

func (d *BackRouteDetector) Type() string { return detectionTypeBackRoute }

// Run probes the 9 (city, carrier) targets concurrently. A group whose mtr
// probes all run clean but stay fully invisible (no usable public hop) or
// never touch the carrier's network degrades that column to 回程不可见; a
// group whose mtr invocations all fail (binary missing, bad JSON, timeout)
// degrades to 检测失败. Neither fails the whole run.
func (d *BackRouteDetector) Run(ctx context.Context, _ json.RawMessage) ([]agentclient.DetectionItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath(d.mtrPath); err != nil {
		return nil, fmt.Errorf("mtr not found: %s (install mtr-tiny on Debian or mtr on RHEL)", d.mtrPath)
	}

	probes := make([]backRouteCarrierProbe, len(backRouteCities)*len(backRouteCarriers))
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
				hops, clean, err := d.probe(ctx, ips)
				probes[probeIndex].hops = hops
				probes[probeIndex].clean = clean
				probes[probeIndex].err = err
			}(probeIndex, carrier, targets[carrier])
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	d.fillASNs(ctx, probes)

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
		line := backRouteLineFailed
		if probe.clean {
			line = backRouteLineHidden
			if len(probe.hops) > 0 {
				switch probe.carrier {
				case "telecom":
					line = detectTelecomLine(probe.hops)
				case "unicom":
					line = detectUnicomLine(probe.hops)
				case "mobile":
					line = detectMobileLine(probe.hops)
				}
			}
		}
		switch probe.carrier {
		case "telecom":
			items[probe.cityIndex].Telecom = line
		case "unicom":
			items[probe.cityIndex].Unicom = line
		case "mobile":
			items[probe.cityIndex].Mobile = line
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

// fillASNs resolves carrier ASNs for hops that mtr (now run without -z, so it
// never does its own per-hop lookups) could not label. The batch goes through
// the backRouteASNResolver chain; unresolved hops keep their empty ASN and the
// classifiers fall back to the IP prefix tables.
func (d *BackRouteDetector) fillASNs(ctx context.Context, probes []backRouteCarrierProbe) {
	if d.asn == nil {
		return
	}
	var ips []string
	seen := map[string]bool{}
	for i := range probes {
		for _, hop := range probes[i].hops {
			if hop.ASN == "" && !seen[hop.IP] {
				seen[hop.IP] = true
				ips = append(ips, hop.IP)
			}
		}
	}
	if len(ips) == 0 {
		return
	}
	asnMap := d.asn.resolve(ctx, ips)
	for i := range probes {
		for j, hop := range probes[i].hops {
			if hop.ASN == "" {
				if asn, ok := asnMap[hop.IP]; ok {
					probes[i].hops[j].ASN = "AS" + asn
				}
			}
		}
	}
}

// probe tries the fallback IPs in order within its own group budget; the
// first report with usable public hops wins. Reports that run clean but stay
// fully hidden mark the attempt clean and keep walking, so the column can
// end as 回程不可见 instead of 检测失败 when every fallback IP looks the
// same. A budget-killed mtr (slow route window) stops the walk: the next
// fallback IP would burn the remaining budget on the same slow path, and
// only instant tooling failures justify trying another IP.
func (d *BackRouteDetector) probe(ctx context.Context, ips []string) ([]mtrHop, bool, error) {
	pctx, cancel := context.WithTimeout(ctx, d.groupBudget())
	defer cancel()
	clean := false
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, clean, ctx.Err()
		}
		if pctx.Err() != nil {
			break
		}
		hops, err := d.runMTR(pctx, ip)
		if err != nil {
			if ctx.Err() != nil {
				return nil, clean, ctx.Err()
			}
			if errors.Is(err, context.DeadlineExceeded) {
				break
			}
			continue
		}
		clean = true
		if len(hops) > 0 {
			return hops, clean, nil
		}
	}
	return nil, clean, nil
}

func (d *BackRouteDetector) runMTR(ctx context.Context, ip string) ([]mtrHop, error) {
	mctx, cancel := context.WithTimeout(ctx, d.mtrCap())
	defer cancel()
	cmd := exec.CommandContext(mctx, d.mtrPath, "-n", "--tcp", "--port", "80", "--report", "--report-cycles", "5", "-Z", "3", "-G", "2", "--json", ip)
	out, err := cmd.Output()
	if err != nil {
		if mctx.Err() != nil {
			return nil, fmt.Errorf("mtr %s: %w", ip, mctx.Err())
		}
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
	backRouteUnicom9929Prefixes     = []string{"210.14.*.*", "210.51.*.*", "210.78.*.*", "218.105.*.*"}
	backRouteUnicom4837Prefixes     = []string{"219.158.*.*"}
	// CUG (AS10099) blocks per the TcpQuality reference list; lets unicom
	// paths classify as 10099 even when ASN resolution is down.
	backRouteUnicom10099Prefixes = []string{
		"103.214.*.*", "103.228.68.*", "103.239.176.*", "118.26.151.*",
		"162.219.32.*", "162.219.33.*", "162.219.34.*", "162.219.35.*",
		"162.219.36.*", "162.219.37.*", "162.219.38.*", "162.219.39.*",
		"162.219.85.*", "162.219.86.*", "162.219.87.*", "162.219.88.*",
		"162.219.89.*", "162.219.90.*", "162.219.91.*", "162.219.92.*",
		"162.245.124.*", "202.77.23.*", "203.160.66.*", "203.160.75.*",
	}
	// Telecom-owned backbone and metro blocks (59.43 CN2, 202.97/202.96/219.141/
	// 219.142/106.37 163 backbone, 61.152/180.169/101.95 Chinanet-SH metro as
	// observed live). Ownership wins over a possibly stale foreign ASN.
	backRouteTelecomCN2Prefixes = []string{"59.43.*.*"}
	backRouteTelecom163Prefixes = []string{"202.97.*.*", "202.96.*.*", "219.141.*.*", "219.142.*.*", "106.37.*.*", "61.152.*.*", "180.169.*.*", "101.95.*.*"}
	backRouteTelecomCTGPrefixes = []string{"203.22.182.*", "203.22.178.*", "203.22.179.*", "203.128.224.*", "69.194.*"}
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
// Prefixes are only consulted when the hop has no resolved ASN.
func hopMatchesASN(hop mtrHop, asn string, fallbackPrefixes []string) bool {
	if hop.ASN == asn {
		return true
	}
	return hop.ASN == "" && ipHasAnyPrefix(hop.IP, fallbackPrefixes)
}

// detectTelecomLine treats telecom-owned blocks as authoritative: a hop in a
// telecom block counts even when its resolved ASN looks foreign (stale whois
// records like 219.141.x → AS4847 do happen), so a run that only saw the
// metro layer still classifies instead of reporting 回程不可见.
func detectTelecomLine(hops []mtrHop) string {
	cn2 := 0
	ctg := false
	c163 := false
	for _, hop := range hops {
		if hop.ASN == backRouteASNTelecomCN2 || ipHasAnyPrefix(hop.IP, backRouteTelecomCN2Prefixes) {
			cn2++
		}
		if hop.ASN == backRouteASNTelecomCTG || ipHasAnyPrefix(hop.IP, backRouteTelecomCTGPrefixes) {
			ctg = true
		}
		if hop.ASN == backRouteASNTelecom163 || hop.ASN == backRouteASNTelecomMetro ||
			ipHasAnyPrefix(hop.IP, backRouteTelecom163Prefixes) {
			c163 = true
		}
	}
	if cn2 == 0 && !ctg && !c163 {
		return backRouteLineHidden
	}
	switch {
	case cn2 >= 2:
		return backRouteTelecomCN2GIA
	case cn2 == 1:
		return backRouteTelecomCN2GT
	case ctg:
		return backRouteTelecomCTGGIA
	default:
		return backRouteTelecom163
	}
}

func detectUnicomLine(hops []mtrHop) string {
	sawCUG := false
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNUnicom10099, backRouteUnicom10099Prefixes) {
			sawCUG = true
			break
		}
	}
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
	if sawCUG {
		return backRouteUnicom10099
	}
	return backRouteLineHidden
}

func detectMobileLine(hops []mtrHop) string {
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNMobileCMIN2, nil) {
			return backRouteMobileCMIN2
		}
	}
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNMobileCMI, nil) {
			return backRouteMobileCMI
		}
	}
	for _, hop := range hops {
		if hop.ASN == "" && ipHasAnyPrefix(hop.IP, backRouteCMIN2AmbiguousPrefixes) {
			return backRouteLineUnknown
		}
	}
	for _, hop := range hops {
		if hopMatchesASN(hop, backRouteASNMobileCMCC, backRouteMobileBasicPrefixes) {
			return backRouteMobileCMIBasic
		}
	}
	return backRouteLineHidden
}
