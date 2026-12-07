package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"

	"vps-node/internal/agentclient"
)

const (
	detectionTypeBackRoute = "back_route"

	backRouteCityShanghai  = "shanghai"
	backRouteCityBeijing   = "beijing"
	backRouteCityGuangzhou = "guangzhou"

	backRouteLineFailed = "检测失败"

	backRouteTelecomCN2GIA = "CN2 GIA"
	backRouteTelecomCN2GT  = "CN2 GT"
	backRouteTelecom163    = "163"

	backRouteUnicom9929 = "9929"
	backRouteUnicom4837 = "4837"
	backRouteUnicom169  = "169"

	backRouteMobileCMIN2    = "CMIN2"
	backRouteMobileCMIBasic = "CMI Basic"
	backRouteMobileCMI      = "CMI"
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
			Loss float64 `json:"Loss%"`
		} `json:"hubs"`
	} `json:"report"`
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
	if _, err := exec.LookPath(d.mtrPath); err != nil {
		return nil, fmt.Errorf("mtr not found: %s (install mtr-tiny on Debian or mtr on RHEL)", d.mtrPath)
	}

	items := make([]agentclient.BackRouteResultItem, len(backRouteCities))
	var wg sync.WaitGroup
	for i, city := range backRouteCities {
		wg.Add(1)
		go func(i int, city string) {
			defer wg.Done()
			items[i] = d.detectCity(ctx, city)
		}(i, city)
	}
	wg.Wait()

	results := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		results = append(results, buf)
	}
	return results, nil
}

func (d *BackRouteDetector) detectCity(ctx context.Context, city string) agentclient.BackRouteResultItem {
	targets := backRouteTargets[city]
	item := agentclient.BackRouteResultItem{
		City:    city,
		Telecom: backRouteLineFailed,
		Unicom:  backRouteLineFailed,
		Mobile:  backRouteLineFailed,
	}
	for _, carrier := range backRouteCarriers {
		hops, ok := d.probe(ctx, targets[carrier])
		if !ok {
			continue
		}
		switch carrier {
		case "telecom":
			item.Telecom = detectTelecomLine(hops)
		case "unicom":
			item.Unicom = detectUnicomLine(hops)
		case "mobile":
			item.Mobile = detectMobileLine(hops)
		}
	}
	return item
}

// probe tries the fallback IPs in order; the first successful mtr report wins.
func (d *BackRouteDetector) probe(ctx context.Context, ips []string) ([]string, bool) {
	for _, ip := range ips {
		hops, err := d.runMTR(ctx, ip)
		if err == nil {
			return hops, true
		}
	}
	return nil, false
}

func (d *BackRouteDetector) runMTR(ctx context.Context, ip string) ([]string, error) {
	cmd := exec.CommandContext(ctx, d.mtrPath, "--tcp", "--port", "80", "--report", "--report-cycles", "5", "--json", ip)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("mtr %s: %w", ip, err)
	}
	return parseMTRHops(out)
}

func parseMTRHops(raw []byte) ([]string, error) {
	var report mtrReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("parse mtr json: %w", err)
	}
	usable := 0
	hops := make([]string, 0, len(report.Report.Hubs))
	for _, hub := range report.Report.Hubs {
		if hub.Host == "???" || hub.Loss >= 100 {
			continue
		}
		usable++
		if isPublicIP(hub.Host) {
			hops = append(hops, hub.Host)
		}
	}
	if usable == 0 {
		return nil, fmt.Errorf("mtr report has no usable hops")
	}
	return hops, nil
}

func isPublicIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && !ip.IsPrivate() && !ip.IsLoopback()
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

func detectTelecomLine(hops []string) string {
	cn2 := 0
	for _, hop := range hops {
		if ipHasPrefix(hop, "59.43.*.*") {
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

func detectUnicomLine(hops []string) string {
	for _, hop := range hops {
		if ipHasPrefix(hop, "210.51.*.*") || ipHasPrefix(hop, "218.105.*.*") {
			return backRouteUnicom9929
		}
	}
	for _, hop := range hops {
		if ipHasPrefix(hop, "219.158.*.*") {
			return backRouteUnicom4837
		}
	}
	return backRouteUnicom169
}

func detectMobileLine(hops []string) string {
	for _, hop := range hops {
		if ipHasPrefix(hop, "223.118.*.*") || ipHasPrefix(hop, "223.119.*.*") || ipHasPrefix(hop, "223.120.*.*") {
			return backRouteMobileCMIN2
		}
	}
	for _, hop := range hops {
		if ipHasPrefix(hop, "221.183.*.*") || ipHasPrefix(hop, "211.136.*.*") || ipHasPrefix(hop, "211.137.*.*") {
			return backRouteMobileCMIBasic
		}
	}
	return backRouteMobileCMI
}
