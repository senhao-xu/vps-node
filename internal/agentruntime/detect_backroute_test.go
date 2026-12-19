package agentruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/agentclient"
)

func writeStubMTR(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mtr")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub mtr: %v", err)
	}
	return path
}

// deadASNResolver points every lookup at a closed loopback port so tests run
// hermetically and the classifier falls back to the IP prefix tables.
func deadASNResolver() *backRouteASNResolver {
	return &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{"http://127.0.0.1:1/dns-query"},
		whoisBudget: 200 * time.Millisecond,
		dohBudget:   200 * time.Millisecond,
		parallel:    2,
	}
}

// The stub prints the same hops for every target: private, ??? and 100%-loss
// hops must be filtered, the CN2 pair classifies telecom via AS4809, AS9929
// wins over AS4837 for unicom, and AS58807 wins over AS9808 for mobile.
const backRouteStubJSON = `{"report":{"hubs":[` +
	`{"host":"192.168.1.1","Loss%":0},` +
	`{"host":"10.0.0.1","Loss%":0},` +
	`{"host":"???","Loss%":0},` +
	`{"host":"203.0.113.9","Loss%":100},` +
	`{"host":"127.0.0.1","Loss%":0},` +
	`{"host":"59.43.130.1","ASN":"AS4809","Loss%":0},` +
	`{"host":"59.43.182.5","ASN":"AS4809","Loss%":12.5},` +
	`{"host":"210.51.40.2","ASN":"AS9929","Loss%":0},` +
	`{"host":"219.158.9.9","ASN":"AS4837","Loss%":0},` +
	`{"host":"223.118.3.3","ASN":"AS58807","Loss%":0},` +
	`{"host":"221.183.4.4","ASN":"AS9808","Loss%":0}]}}`

func decodeBackRouteItems(t *testing.T, raw []agentclient.DetectionItem) []agentclient.BackRouteResultItem {
	t.Helper()
	out := make([]agentclient.BackRouteResultItem, 0, len(raw))
	for _, item := range raw {
		var decoded agentclient.BackRouteResultItem
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatalf("decode back_route item %s: %v", item, err)
		}
		out = append(out, decoded)
	}
	return out
}

func TestBackRouteDetectorRunAllTargets(t *testing.T) {
	stub := writeStubMTR(t, "#!/bin/sh\ncat <<'EOF'\n"+backRouteStubJSON+"\nEOF\n")
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}

	items, err := d.Run(context.Background(), json.RawMessage(`{"ignored":true}`))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	if len(decoded) != 3 {
		t.Fatalf("expected 3 city items, got %d: %+v", len(decoded), decoded)
	}
	for i, city := range []string{"shanghai", "beijing", "guangzhou"} {
		item := decoded[i]
		if item.City != city || item.Telecom != "CN2 GIA" || item.Unicom != "9929" || item.Mobile != "CMIN2" {
			t.Fatalf("unexpected item %d: %+v", i, item)
		}
	}
}

func TestBackRouteDetectorProbesAllCityCarrierTargetsConcurrently(t *testing.T) {
	script := `#!/bin/sh
set -eu
dir=$(dirname "$0")
lock_dir="$dir/state.lock"
active_file="$dir/active"
peak_file="$dir/peak"
release_file="$dir/release"
lock_state() {
	while ! mkdir "$lock_dir" 2>/dev/null; do sleep 0.01; done
}
lock_state
active=$(cat "$active_file")
active=$((active + 1))
printf '%s\n' "$active" > "$active_file"
peak=$(cat "$peak_file")
if [ "$active" -gt "$peak" ]; then
	printf '%s\n' "$active" > "$peak_file"
fi
if [ "$active" -eq 9 ]; then
	# Last probe is up: open the barrier so the overlap is deterministic.
	touch "$release_file"
fi
rmdir "$lock_dir"
# Hold the active slot until every probe has started (bounded to 25s, inside
# the mtr cap and the group budget, so a serialized detector fails on peak
# instead of hanging; scheduler delays on loaded runners cannot shrink the
# peak).
waited=0
while [ ! -f "$release_file" ] && [ "$waited" -lt 250 ]; do
	sleep 0.1
	waited=$((waited + 1))
done
lock_state
active=$(cat "$active_file")
active=$((active - 1))
printf '%s\n' "$active" > "$active_file"
rmdir "$lock_dir"
cat <<'EOF'
` + backRouteStubJSON + `
EOF
`
	stub := writeStubMTR(t, script)
	dir := filepath.Dir(stub)
	for _, name := range []string{"active", "peak"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("0\n"), 0o600); err != nil {
			t.Fatalf("initialize %s counter: %v", name, err)
		}
	}
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}
	if _, err := d.Run(context.Background(), nil); err != nil {
		t.Fatalf("run: %v", err)
	}

	peakRaw, err := os.ReadFile(filepath.Join(dir, "peak"))
	if err != nil {
		t.Fatalf("read peak concurrency: %v", err)
	}
	if strings.TrimSpace(string(peakRaw)) != "9" {
		t.Fatalf("peak concurrent mtr processes = %s, want 9", peakRaw)
	}
}

func TestBackRouteDetectorFallbackAndColumnDegradation(t *testing.T) {
	// The first fallback IP of every carrier target fails, and the beijing
	// unicom fallbacks additionally emit a fully hidden report (only ??? hops)
	// and garbage: every probe must fall through until a working IP produces
	// the shared JSON, and beijing unicom degrades that column only.
	script := `#!/bin/sh
for last; do :; done
case "$last" in
	202.96.209.5|210.22.97.1|211.136.112.50|219.141.140.10|123.123.123.123|221.130.33.52|119.145.0.1|210.21.4.1|120.196.165.24)
		exit 1 ;;
	202.106.50.1)
		echo '{"report":{"hubs":[{"host":"???","Loss%":0},{"host":"???","Loss%":50}]}}' ;;
	60.247.0.1)
		echo 'not json at all' ;;
	*)
		cat <<'EOF'
` + backRouteStubJSON + `
EOF
		;;
esac
`
	stub := writeStubMTR(t, script)
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	for i, item := range decoded {
		if item.Telecom != "CN2 GIA" {
			t.Fatalf("item %d telecom must survive fallback probes: %+v", i, item)
		}
		if item.Mobile != "CMIN2" {
			t.Fatalf("item %d mobile must survive fallback probes: %+v", i, item)
		}
	}
	// Shanghai/guangzhou unicom fall through to a working IP; beijing unicom
	// runs clean but never sees a usable hop, so the column degrades to
	// 回程不可见 instead of the tooling-only 检测失败.
	if decoded[0].Unicom != "9929" || decoded[2].Unicom != "9929" {
		t.Fatalf("working unicom fallbacks must classify: %+v", decoded)
	}
	if decoded[1].Unicom != "回程不可见" {
		t.Fatalf("beijing unicom hidden probes must degrade the column to 回程不可见: %+v", decoded[1])
	}
}

func TestBackRouteDetectorHiddenWhenNoUsableHops(t *testing.T) {
	stub := writeStubMTR(t, `#!/bin/sh
echo '{"report":{"hubs":[{"host":"???","Loss%":0},{"host":"203.0.113.9","Loss%":100}]}}'
`)
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("fully hidden paths must not fail the run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	for _, item := range decoded {
		if item.Telecom != "回程不可见" || item.Unicom != "回程不可见" || item.Mobile != "回程不可见" {
			t.Fatalf("clean but hidden probes must degrade to 回程不可见: %+v", item)
		}
	}
}

func TestBackRouteDetectorResolvesASNsWithCymruWhois(t *testing.T) {
	// mtr no longer resolves ASNs itself (no -z); the detector must batch the
	// hop IPs through the Cymru bulk whois channel before classifying.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	replies := map[string]string{
		"202.97.87.133":  "4134   | 202.97.87.133  | 202.97.80.0/20   | CN | apnic    | 1998-08-17 | CHINANET-BACKBONE",
		"219.158.9.9":    "4837   | 219.158.9.9    | 219.158.0.0/16   | CN | apnic    | 1997-04-15 | CHINA UNICOM",
		"223.120.139.25": "58807  | 223.120.139.25 | 223.120.138.0/23 | CN | apnic    | 2010-07-01 | CMI-INT",
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					if scanner.Text() == "end" {
						break
					}
				}
				var b strings.Builder
				b.WriteString("Bulk mode; whois.cymru.com [2026-12-11 +0000]\n")
				for _, line := range replies {
					b.WriteString(line)
					b.WriteString("\n")
				}
				conn.Write([]byte(b.String()))
			}(conn)
		}
	}()

	stub := writeStubMTR(t, `#!/bin/sh
cat <<'EOF'
{"report":{"hubs":[
{"host":"192.168.1.1","Loss%":0},
{"host":"???","Loss%":0},
{"host":"202.97.87.133","Loss%":0},
{"host":"219.158.9.9","Loss%":0},
{"host":"223.120.139.25","Loss%":0}]}}
EOF
`)
	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{ln.Addr().String()},
		dohBases:    []string{"http://127.0.0.1:1/dns-query"},
		whoisBudget: 2 * time.Second,
		whoisDial:   2 * time.Second,
		dohBudget:   200 * time.Millisecond,
		parallel:    2,
	}
	d := &BackRouteDetector{mtrPath: stub, asn: resolver}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	for _, item := range decoded {
		if item.Telecom != "163" || item.Unicom != "4837" || item.Mobile != "CMIN2" {
			t.Fatalf("cymru-resolved ASNs must drive classification: %+v", item)
		}
	}
}

func TestBackRouteDetectorSingleCarrierFailure(t *testing.T) {
	// Every mobile target IP fails: the mobile column degrades to 检测失败
	// while the run itself stays successful.
	script := `#!/bin/sh
for last; do :; done
case "$last" in
	211.136.112.50|117.131.0.1|120.196.0.1|221.130.33.52|211.137.130.1|120.197.0.1|120.196.165.24|211.139.0.1|117.135.0.1)
		exit 1 ;;
	*)
		echo '` + backRouteStubJSON + `' ;;
esac
`
	stub := writeStubMTR(t, script)
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("a failing carrier target must not fail the run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	for i, item := range decoded {
		if item.Telecom != "CN2 GIA" || item.Unicom != "9929" {
			t.Fatalf("item %d must keep working carriers: %+v", i, item)
		}
		if item.Mobile != "检测失败" {
			t.Fatalf("item %d mobile must be 检测失败, got %+v", i, item)
		}
	}
}

func TestBackRouteDetectorBudgetKillStopsWalking(t *testing.T) {
	// The first fallback IP of the shanghai telecom target hangs and dies on
	// the per-mtr budget: the walk must stop there instead of burning the
	// remaining budget on fallback IPs that would hit the same slow path.
	script := `#!/bin/sh
dir=$(dirname "$0")
for last; do :; done
printf '%s\n' "$last" >> "$dir/seen"
if [ "$last" = "202.96.209.5" ]; then
	sleep 30
fi
echo '{"report":{"hubs":[{"host":"59.43.130.1","Loss%":0}]}}'
`
	stub := writeStubMTR(t, script)
	dir := filepath.Dir(stub)
	d := &BackRouteDetector{
		mtrPath:     stub,
		asn:         deadASNResolver(),
		mtrTimeout:  500 * time.Millisecond,
		probeBudget: 20 * time.Second,
	}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	if decoded[0].Telecom != "检测失败" {
		t.Fatalf("budget-killed first target must degrade to 检测失败: %+v", decoded[0])
	}
	// Beijing/guangzhou telecom first IPs respond instantly and classify.
	if decoded[1].Telecom != "CN2 GT" || decoded[2].Telecom != "CN2 GT" {
		t.Fatalf("instant targets must still classify: %+v", decoded)
	}

	seen, err := os.ReadFile(filepath.Join(dir, "seen"))
	if err != nil {
		t.Fatalf("read seen: %v", err)
	}
	for _, ip := range strings.Fields(string(seen)) {
		if ip == "61.129.7.1" || ip == "180.169.255.1" {
			t.Fatalf("budget kill must stop the fallback walk, but %s was probed: %s", ip, seen)
		}
	}
}

func TestBackRouteDetectorAllTargetsFail(t *testing.T) {
	stub := writeStubMTR(t, "#!/bin/sh\nexit 1\n")
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}

	items, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("all targets failing must degrade to columns, not a run error: %v", err)
	}
	decoded := decodeBackRouteItems(t, items)
	for i, item := range decoded {
		if item.City == "" || item.Telecom != "检测失败" || item.Unicom != "检测失败" || item.Mobile != "检测失败" {
			t.Fatalf("item %d must carry 检测失败 columns: %+v", i, item)
		}
	}
}

func TestBackRouteDetectorMTRMissing(t *testing.T) {
	d := &BackRouteDetector{mtrPath: filepath.Join(t.TempDir(), "no-such-mtr")}
	_, err := d.Run(context.Background(), nil)
	if err == nil {
		t.Fatal("missing mtr binary must fail the run")
	}
	if !strings.Contains(err.Error(), "mtr not found") || !strings.Contains(err.Error(), "mtr-tiny") {
		t.Fatalf("error must explain the missing binary, got %v", err)
	}
}

func TestBackRouteDetectorPropagatesContextCancellation(t *testing.T) {
	stub := writeStubMTR(t, "#!/bin/sh\nexit 0\n")
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	items, err := d.Run(ctx, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled detector run must return context.Canceled, got %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("canceled detector run must not return partial snapshots, got %v", items)
	}
}

func TestBackRouteDetectorPropagatesCommandTimeout(t *testing.T) {
	stub := writeStubMTR(t, "#!/bin/sh\nexec sleep 5\n")
	d := &BackRouteDetector{mtrPath: stub, asn: deadASNResolver()}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	items, err := d.Run(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out detector run must return context.DeadlineExceeded, got %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("timed out detector run must not return partial snapshots, got %v", items)
	}
}

func TestParseMTRHopsFilters(t *testing.T) {
	raw := []byte(`{"report":{"hubs":[
		{"host":"192.168.1.1","Loss%":0},
		{"host":"172.16.0.1","ASN":"AS64496","Loss%":0},
		{"host":"127.0.0.1","Loss%":0},
		{"host":"???","Loss%":0},
		{"host":"203.0.113.9","Loss%":100},
		{"host":"203.0.113.10","Loss%":100.0},
		{"host":"198.51.100.7","ASN":"AS64512","Loss%":33.3},
		{"host":"198.51.100.8","ASN":"AS???","Loss%":33.3},
		{"host":"not-an-ip","Loss%":0}
	]}}`)
	hops, err := parseMTRHops(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(hops) != 2 || hops[0].IP != "198.51.100.7" || hops[0].ASN != "AS64512" {
		t.Fatalf("only public loss-free hops survive with their ASN, got %v", hops)
	}
	if hops[1].IP != "198.51.100.8" || hops[1].ASN != "" {
		t.Fatalf("unresolved AS??? marker must normalize to an empty ASN, got %+v", hops[1])
	}

	if _, err := parseMTRHops([]byte("garbage")); err == nil {
		t.Fatal("malformed mtr json must error")
	}
	// Reports without usable public hops are clean-but-empty: the probe marks
	// the attempt clean and falls through to the next fallback IP, ending in
	// 回程不可见 instead of a tooling failure.
	for _, raw := range []string{
		`{"report":{"hubs":[{"host":"???","Loss%":0}]}}`,
		`{"report":{"hubs":[{"host":"203.0.113.9","Loss%":100}]}}`,
		`{"report":{"hubs":[]}}`,
		`{"report":{"hubs":[{"host":"192.168.1.1","Loss%":0}]}}`,
	} {
		hops, err := parseMTRHops([]byte(raw))
		if err != nil || len(hops) != 0 {
			t.Fatalf("report without usable hops must parse to an empty hop list: %s -> %v %v", raw, hops, err)
		}
	}
}

func TestIPHasPrefix(t *testing.T) {
	cases := []struct {
		ip      string
		pattern string
		want    bool
	}{
		{"59.43.130.1", "59.43.*.*", true},
		{"59.43.130.1", "59.43.*", true},
		{"59.43.130.1", "59.43.130.*", true},
		{"59.43.130.1", "59.43.131.*", false},
		{"59.44.130.1", "59.43.*.*", false},
		{"210.51.40.2", "210.51.*.*", true},
		{"210.14.40.2", "210.14.*.*", true},
		{"218.105.1.1", "218.105.*.*", true},
		{"221.183.4.4", "221.183.*.*", true},
		{"221.183.4.4", "221.183.4.4", true},
		{"221.183.4.4", "221.183.4.5", false},
		{"2001:db8::1", "59.43.*.*", false},
		{"59.43", "59.43.*.*", false},
	}
	for _, c := range cases {
		if got := ipHasPrefix(c.ip, c.pattern); got != c.want {
			t.Fatalf("ipHasPrefix(%q, %q) = %v, want %v", c.ip, c.pattern, got, c.want)
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"59.43.130.1", true},
		{"203.0.113.9", true},
		{"10.0.0.1", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"127.0.0.1", false},
		{"???", false},
		{"gateway.local", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isPublicIP(c.host); got != c.want {
			t.Fatalf("isPublicIP(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

func TestDetectCarrierLines(t *testing.T) {
	telecom := []struct {
		hops []mtrHop
		want string
	}{
		{[]mtrHop{{IP: "202.96.209.5"}}, "163"},
		{[]mtrHop{{IP: "59.43.130.1"}, {IP: "202.96.209.5"}}, "CN2 GT"},
		{[]mtrHop{{IP: "59.43.130.1"}, {IP: "59.43.182.5"}, {IP: "202.96.209.5"}}, "CN2 GIA"},
		{[]mtrHop{{IP: "59.43.130.1"}, {IP: "59.43.182.5"}, {IP: "59.43.190.9"}}, "CN2 GIA"},
		{[]mtrHop{{IP: "202.96.209.5"}, {IP: "58.60.0.1"}}, "163"},
		{[]mtrHop{{IP: "104.16.0.1", ASN: "AS4809"}}, "CN2 GT"},
		{[]mtrHop{{IP: "104.16.0.1", ASN: "AS4809"}, {IP: "59.43.182.5", ASN: "AS4809"}}, "CN2 GIA"},
		// 59.43 is CN2-owned space: it counts as a CN2 hop even when a stale
		// resolver record claims another ASN.
		{[]mtrHop{{IP: "59.43.130.1", ASN: "AS4134"}}, "CN2 GT"},
		{[]mtrHop{{IP: "59.43.130.1"}, {IP: "59.43.182.5", ASN: "AS4809"}}, "CN2 GIA"},
		{[]mtrHop{{IP: "203.22.182.1", ASN: "AS23764"}}, "CTGGIA"},
		{[]mtrHop{{IP: "203.22.182.1"}}, "CTGGIA"},
		{[]mtrHop{{IP: "104.16.0.1", ASN: "AS4134"}}, "163"},
		{[]mtrHop{{IP: "104.16.0.1", ASN: "AS2914"}}, "回程不可见"},
		{[]mtrHop{{IP: "104.16.0.1"}}, "回程不可见"},
		// Telecom-owned blocks are authoritative over stale foreign ASNs.
		{[]mtrHop{{IP: "219.141.138.246", ASN: "AS4847"}, {IP: "61.152.25.161", ASN: "AS4812"}}, "163"},
		{[]mtrHop{{IP: "61.152.25.161", ASN: "AS4812"}, {IP: "180.169.255.122", ASN: "AS4812"}}, "163"},
		{[]mtrHop{{IP: "180.169.255.122"}}, "163"},
		{[]mtrHop{{IP: "61.152.25.161", ASN: "AS9808"}, {IP: "219.158.8.209", ASN: "AS4837"}}, "163"},
	}
	for _, c := range telecom {
		if got := detectTelecomLine(c.hops); got != c.want {
			t.Fatalf("detectTelecomLine(%v) = %q, want %q", c.hops, got, c.want)
		}
	}

	unicom := []struct {
		hops []mtrHop
		want string
	}{
		{[]mtrHop{{IP: "210.22.97.1"}}, "回程不可见"},
		{[]mtrHop{{IP: "219.158.9.9"}, {IP: "210.22.97.1"}}, "4837"},
		{[]mtrHop{{IP: "210.51.40.2"}, {IP: "219.158.9.9"}}, "9929"},
		{[]mtrHop{{IP: "218.105.7.7"}}, "9929"},
		{[]mtrHop{{IP: "210.14.7.7"}}, "9929"},
		{[]mtrHop{{IP: "219.158.9.9"}, {IP: "218.105.7.7"}}, "9929"},
		{[]mtrHop{{IP: "45.134.52.1", ASN: "AS9929"}}, "9929"},
		{[]mtrHop{{IP: "219.158.9.9", ASN: "AS4837"}, {IP: "45.134.52.1", ASN: "AS9929"}}, "9929"},
		{[]mtrHop{{IP: "219.158.9.9", ASN: "AS4837"}}, "4837"},
		{[]mtrHop{{IP: "45.134.52.1", ASN: "AS10099"}}, "10099"},
		{[]mtrHop{{IP: "203.160.66.253"}}, "10099"},
		{[]mtrHop{{IP: "219.158.9.9", ASN: "AS4837"}, {IP: "45.134.52.2", ASN: "AS10099"}}, "4837"},
		{[]mtrHop{{IP: "219.158.9.9", ASN: "AS2914"}}, "回程不可见"},
		{[]mtrHop{{IP: "104.16.0.1"}}, "回程不可见"},
	}
	for _, c := range unicom {
		if got := detectUnicomLine(c.hops); got != c.want {
			t.Fatalf("detectUnicomLine(%v) = %q, want %q", c.hops, got, c.want)
		}
	}

	mobile := []struct {
		hops []mtrHop
		want string
	}{
		{[]mtrHop{{IP: "117.131.0.1"}}, "回程不可见"},
		{[]mtrHop{{IP: "221.183.4.4"}, {IP: "211.136.112.50"}}, "CMI Basic"},
		{[]mtrHop{{IP: "211.137.130.1"}}, "CMI Basic"},
		{[]mtrHop{{IP: "221.183.4.4"}}, "CMI Basic"},
		{[]mtrHop{{IP: "223.118.3.3"}, {IP: "221.183.4.4"}}, "未知"},
		{[]mtrHop{{IP: "223.119.3.3"}}, "未知"},
		{[]mtrHop{{IP: "223.120.3.3"}}, "未知"},
		{[]mtrHop{{IP: "223.120.6.22", ASN: "AS58453"}}, "CMI"},
		{[]mtrHop{{IP: "223.118.3.3", ASN: "AS58453"}, {IP: "211.136.112.50"}}, "CMI"},
		{[]mtrHop{{IP: "223.120.6.22", ASN: "AS58807"}}, "CMIN2"},
		{[]mtrHop{{IP: "221.183.4.4", ASN: "AS9808"}, {IP: "223.118.3.3", ASN: "AS58807"}}, "CMIN2"},
		{[]mtrHop{{IP: "211.136.112.50", ASN: "AS24400"}}, "回程不可见"},
		{[]mtrHop{{IP: "45.134.52.1", ASN: "AS2914"}, {IP: "211.136.112.50", ASN: "AS24400"}}, "回程不可见"},
		{[]mtrHop{{IP: "211.136.112.50"}, {IP: "223.118.3.3"}}, "未知"},
		{[]mtrHop{{IP: "104.16.0.1", ASN: "AS9808"}}, "CMI Basic"},
	}
	for _, c := range mobile {
		if got := detectMobileLine(c.hops); got != c.want {
			t.Fatalf("detectMobileLine(%v) = %q, want %q", c.hops, got, c.want)
		}
	}
}

func TestBackRouteTargetsCoverAllCities(t *testing.T) {
	if len(backRouteCities) != 3 {
		t.Fatalf("expected 3 cities, got %v", backRouteCities)
	}
	for _, city := range backRouteCities {
		targets, ok := backRouteTargets[city]
		if !ok {
			t.Fatalf("missing target table for %s", city)
		}
		for _, carrier := range backRouteCarriers {
			if len(targets[carrier]) != 3 {
				t.Fatalf("%s/%s must have 3 fallback IPs, got %v", city, carrier, targets[carrier])
			}
		}
	}
}

func TestBackRouteDetectorImplementsDetector(t *testing.T) {
	var _ Detector = &BackRouteDetector{}
	if d := NewBackRouteDetector(); d.Type() != "back_route" {
		t.Fatalf("unexpected type %q", d.Type())
	}
}

func TestBackRouteASNBulkWhoisParsing(t *testing.T) {
	good := "4134    | 202.97.87.133    | 202.97.80.0/20      | CN | apnic    | 1998-08-17 | CHINANET-BACKBONE"
	ip, asn, ok := parseCymruVerboseLine(good)
	if !ok || ip != "202.97.87.133" || asn != "4134" {
		t.Fatalf("verbose line must parse, got %q %q %v", ip, asn, ok)
	}

	// Poisoned answer: the prefix does not cover the IP field on the line.
	ip, asn, ok = parseCymruVerboseLine("7509 | 133.87.97.202 | 203.0.113.0/24 | JP | apnic | 1997-03-01 | IIJ")
	if ok || ip != "" || asn != "" {
		t.Fatalf("answers whose prefix misses the IP must be dropped, got %q %q %v", ip, asn, ok)
	}

	// Multi-origin ASN field keeps the last numeric token.
	ip, asn, ok = parseCymruVerboseLine("23456 12345 | 203.0.113.5 | 203.0.113.0/24 | US | arin | 1992-12-01 | x")
	if !ok || asn != "12345" {
		t.Fatalf("multi-origin ASN must keep the last token, got %q %v", asn, ok)
	}

	for _, line := range []string{
		"Bulk mode; whois.cymru.com [2026-12-11 +0000]",
		"no pipes at all",
		"| | |",
		"4134 | not-an-ip | 202.97.80.0/20 | CN",
	} {
		if _, _, ok := parseCymruVerboseLine(line); ok {
			t.Fatalf("junk line %q must not parse", line)
		}
	}
}

func TestBackRouteASNBulkWhoisMembership(t *testing.T) {
	// The fake server also reports an IP that was never requested; membership
	// gating must keep it out of the result map.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			if scanner.Text() == "end" {
				break
			}
		}
		fmt.Fprintf(conn, "Bulk mode\n4134 | 202.97.87.133 | 202.97.80.0/20 | CN\n15169 | 8.8.8.8 | 8.8.8.0/24 | US\n")
	}()

	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{ln.Addr().String()},
		dohBases:    []string{},
		whoisBudget: 2 * time.Second,
		dohBudget:   100 * time.Millisecond,
		parallel:    2,
	}
	got := resolver.bulkWhois(context.Background(), ln.Addr().String(), []string{"202.97.87.133"})
	if got["202.97.87.133"] != "4134" {
		t.Fatalf("requested IP must resolve, got %v", got)
	}
	if _, ok := got["8.8.8.8"]; ok {
		t.Fatalf("unrequested IP must stay out of the result, got %v", got)
	}
	select {
	case <-serverDone:
	case <-time.After(2 * time.Second):
		t.Fatal("fake whois server did not finish")
	}
}

func TestBackRouteASNResolverSkipsPoisonedDoH(t *testing.T) {
	const queriedName = "133.87.97.202.origin.asn.cymru.com" // reverse of 202.97.87.133
	poison := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != queriedName {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Tampered answer: correct shape, wrong prefix (does not cover the
		// queried IP). Must be discarded.
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":16,"data":"\"7509 | 133.87.0.0/16 | JP | apnic | 1997-03-01\""}]}`)
	}))
	defer poison.Close()
	honest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":16,"data":"\"4134 | 202.97.80.0/20 | CN | apnic | 1998-08-17\""}]}`)
	}))
	defer honest.Close()

	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{poison.URL, honest.URL},
		whoisBudget: 100 * time.Millisecond,
		dohBudget:   5 * time.Second,
		dohQuery:    2 * time.Second,
		parallel:    2,
	}
	got := resolver.resolve(context.Background(), []string{"202.97.87.133"})
	if got["202.97.87.133"] != "4134" {
		t.Fatalf("poisoned DoH answers must be skipped in favor of the next resolver, got %v", got)
	}
}

func TestBackRouteASNResolverAllSourcesDead(t *testing.T) {
	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{"http://127.0.0.1:1/dns-query"},
		whoisBudget: 100 * time.Millisecond,
		dohBudget:   100 * time.Millisecond,
		parallel:    2,
	}
	got := resolver.resolve(context.Background(), []string{"202.97.87.133", "202.97.87.133"})
	if len(got) != 0 {
		t.Fatalf("dead resolvers must yield an empty map, got %v", got)
	}
	if got := resolver.resolve(context.Background(), nil); len(got) != 0 {
		t.Fatalf("no IPs must yield an empty map, got %v", got)
	}
}

func TestBackRouteASNResolverCaches(t *testing.T) {
	var requests int32
	honest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":16,"data":"\"4134 | 202.97.80.0/20 | CN | apnic | 1998-08-17\""}]}`)
	}))
	defer honest.Close()

	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{honest.URL},
		whoisBudget: 100 * time.Millisecond,
		dohBudget:   5 * time.Second,
		dohQuery:    2 * time.Second,
		parallel:    2,
		cacheTTL:    time.Hour,
	}
	first := resolver.resolve(context.Background(), []string{"202.97.87.133"})
	if first["202.97.87.133"] != "4134" {
		t.Fatalf("first resolve must come from the server, got %v", first)
	}
	second := resolver.resolve(context.Background(), []string{"202.97.87.133"})
	if second["202.97.87.133"] != "4134" {
		t.Fatalf("second resolve must be served from cache, got %v", second)
	}
	if n := atomic.LoadInt32(&requests); n != 1 {
		t.Fatalf("cached resolve must not hit the server again, requests=%d", n)
	}
}

func TestReversedIPAndCIDRCover(t *testing.T) {
	if got := reversedIP("202.97.87.133"); got != "133.87.97.202" {
		t.Fatalf("reversedIP = %q", got)
	}
	if !cidrCovers("223.120.128.0/17", "223.120.139.25") {
		t.Fatal("covering prefix must match")
	}
	if cidrCovers("133.87.0.0/16", "202.97.87.133") {
		t.Fatal("non-covering prefix must not match")
	}
	if cidrCovers("not-a-cidr", "202.97.87.133") {
		t.Fatal("invalid CIDR must not match")
	}
}

func TestBackRouteASNResolverDoHMOASAndValidation(t *testing.T) {
	moasSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":16,"data":"\"23456 4134 | 202.97.80.0/20 | CN | apnic | 1998-08-17\""}]}`)
	}))
	defer moasSrv.Close()

	badASNSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Status":0,"Answer":[{"type":16,"data":"\"-4134 99999999999 | 202.97.80.0/20 | CN\""}]}`)
	}))
	defer badASNSrv.Close()

	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{badASNSrv.URL, moasSrv.URL},
		whoisBudget: 50 * time.Millisecond,
		dohBudget:   2 * time.Second,
		dohQuery:    1 * time.Second,
		parallel:    2,
		cacheTTL:    time.Hour,
	}
	got := resolver.resolve(context.Background(), []string{"202.97.87.133"})
	if got["202.97.87.133"] != "4134" {
		t.Fatalf("MOAS DoH answer must resolve last uint32 ASN, got %v", got)
	}
}

func TestBackRouteASNResolverBoundedReadsAndCacheCap(t *testing.T) {
	// 1. Oversized DoH response (>64 KiB) is bounded and fails decode cleanly.
	hugeDoH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"Status":0,"Padding":"%s","Answer":[{"type":16,"data":"\"4134 | 202.97.80.0/20 | CN\""}]}`,
			strings.Repeat("x", maxDoHResponseBytes+4096))
	}))
	defer hugeDoH.Close()

	resolver := &backRouteASNResolver{
		whoisAddrs:  []string{"127.0.0.1:1"},
		dohBases:    []string{hugeDoH.URL},
		whoisBudget: 50 * time.Millisecond,
		dohBudget:   2 * time.Second,
		dohQuery:    1 * time.Second,
		parallel:    2,
		cacheTTL:    time.Hour,
	}
	if got := resolver.resolve(context.Background(), []string{"202.97.87.133"}); len(got) != 0 {
		t.Fatalf("oversized DoH response must be truncated/rejected, got %v", got)
	}

	// 2. Oversized bulkWhois response (>256 KiB) is bounded to 256 KiB.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			if scanner.Text() == "end" {
				break
			}
		}
		// Write >256 KiB of junk BEFORE the target line so the cap cuts it off.
		_, _ = conn.Write([]byte(strings.Repeat("junk line\n", maxWhoisResponseBytes/10+100)))
		_, _ = conn.Write([]byte("4134 | 202.97.87.133 | 202.97.80.0/20 | CN\n"))
	}()
	whoisRes := resolver.bulkWhois(context.Background(), ln.Addr().String(), []string{"202.97.87.133"})
	if len(whoisRes) != 0 {
		t.Fatalf("bulkWhois must stop reading past %d bytes, got %v", maxWhoisResponseBytes, whoisRes)
	}

	// 3. CacheStore prunes expired entries and enforces maxCache cap.
	capped := &backRouteASNResolver{
		cacheTTL: time.Hour,
		maxCache: 3,
	}
	capped.cache = map[string]asnCacheEntry{
		"1.1.1.1": {asn: "13335", expires: time.Now().Add(-time.Minute)}, // expired
		"2.2.2.2": {asn: "2", expires: time.Now().Add(10 * time.Minute)},
		"3.3.3.3": {asn: "3", expires: time.Now().Add(20 * time.Minute)},
	}
	// Inserting 4.4.4.4 should prune expired 1.1.1.1 first without evicting live entries.
	capped.cacheStore("4.4.4.4", "4")
	if _, ok := capped.cache["1.1.1.1"]; ok {
		t.Fatal("expired entry must be pruned on cacheStore")
	}
	if len(capped.cache) != 3 {
		t.Fatalf("cache size = %d, want 3", len(capped.cache))
	}
	// Inserting 5.5.5.5 when all 3 are live must evict the earliest-expiring entry (2.2.2.2).
	capped.cacheStore("5.5.5.5", "5")
	if len(capped.cache) != 3 {
		t.Fatalf("cache size must stay capped at 3, got %d", len(capped.cache))
	}
	if _, ok := capped.cache["2.2.2.2"]; ok {
		t.Fatal("oldest-expiring entry 2.2.2.2 must be evicted when cap is exceeded")
	}
	if capped.cache["5.5.5.5"].asn != "5" {
		t.Fatalf("new entry must be stored, got %+v", capped.cache)
	}
}
