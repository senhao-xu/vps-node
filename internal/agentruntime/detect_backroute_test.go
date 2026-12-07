package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// The stub prints the same hops for every target: private, ??? and 100%-loss
// hops must be filtered, the CN2 pair classifies telecom, 210.51 wins over
// 219.158 for unicom, and 223.118 wins over 221.183 for mobile.
const backRouteStubJSON = `{"report":{"hubs":[` +
	`{"host":"192.168.1.1","Loss%":0},` +
	`{"host":"10.0.0.1","Loss%":0},` +
	`{"host":"???","Loss%":0},` +
	`{"host":"203.0.113.9","Loss%":100},` +
	`{"host":"127.0.0.1","Loss%":0},` +
	`{"host":"59.43.130.1","Loss%":0},` +
	`{"host":"59.43.182.5","Loss%":12.5},` +
	`{"host":"210.51.40.2","Loss%":0},` +
	`{"host":"219.158.9.9","Loss%":0},` +
	`{"host":"223.118.3.3","Loss%":0},` +
	`{"host":"221.183.4.4","Loss%":0}]}}`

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
	d := &BackRouteDetector{mtrPath: stub}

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

func TestBackRouteDetectorFallbackAndColumnFailure(t *testing.T) {
	// The first fallback IP of every carrier target fails, and the beijing
	// unicom fallbacks additionally emit an unusable report (only ??? hops)
	// and garbage: every probe must fall through until a working IP produces
	// the shared JSON, and beijing unicom degrades that column only.
	script := `#!/bin/sh
case "$8" in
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
	d := &BackRouteDetector{mtrPath: stub}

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
	// emits garbage for every fallback and degrades that column only.
	if decoded[0].Unicom != "9929" || decoded[2].Unicom != "9929" {
		t.Fatalf("working unicom fallbacks must classify: %+v", decoded)
	}
	if decoded[1].Unicom != "检测失败" {
		t.Fatalf("beijing unicom garbage probes must degrade the column: %+v", decoded[1])
	}
}

func TestBackRouteDetectorSingleCarrierFailure(t *testing.T) {
	// Every mobile target IP fails: the mobile column degrades to 检测失败
	// while the run itself stays successful.
	script := `#!/bin/sh
case "$8" in
	211.136.112.50|117.131.0.1|120.196.0.1|221.130.33.52|211.137.130.1|120.197.0.1|120.196.165.24|211.139.0.1|117.135.0.1)
		exit 1 ;;
	*)
		echo '` + backRouteStubJSON + `' ;;
esac
`
	stub := writeStubMTR(t, script)
	d := &BackRouteDetector{mtrPath: stub}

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

func TestBackRouteDetectorAllTargetsFail(t *testing.T) {
	stub := writeStubMTR(t, "#!/bin/sh\nexit 1\n")
	d := &BackRouteDetector{mtrPath: stub}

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

func TestParseMTRHopsFilters(t *testing.T) {
	raw := []byte(`{"report":{"hubs":[
		{"host":"192.168.1.1","Loss%":0},
		{"host":"172.16.0.1","Loss%":0},
		{"host":"127.0.0.1","Loss%":0},
		{"host":"???","Loss%":0},
		{"host":"203.0.113.9","Loss%":100},
		{"host":"203.0.113.10","Loss%":100.0},
		{"host":"198.51.100.7","Loss%":33.3},
		{"host":"not-an-ip","Loss%":0}
	]}}`)
	hops, err := parseMTRHops(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(hops) != 1 || hops[0] != "198.51.100.7" {
		t.Fatalf("only public loss-free hops survive, got %v", hops)
	}

	if _, err := parseMTRHops([]byte("garbage")); err == nil {
		t.Fatal("malformed mtr json must error")
	}
	for _, raw := range []string{
		`{"report":{"hubs":[{"host":"???","Loss%":0}]}}`,
		`{"report":{"hubs":[{"host":"203.0.113.9","Loss%":100}]}}`,
		`{"report":{"hubs":[]}}`,
	} {
		if _, err := parseMTRHops([]byte(raw)); err == nil {
			t.Fatalf("report without usable hops must error so the probe falls through: %s", raw)
		}
	}

	hops, err = parseMTRHops([]byte(`{"report":{"hubs":[{"host":"192.168.1.1","Loss%":0}]}}`))
	if err != nil || len(hops) != 0 {
		t.Fatalf("a usable private-only report must succeed (classification sees no public hops), got %v %v", hops, err)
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
		hops []string
		want string
	}{
		{[]string{"202.96.209.5"}, "163"},
		{[]string{"59.43.130.1", "202.96.209.5"}, "CN2 GT"},
		{[]string{"59.43.130.1", "59.43.182.5", "202.96.209.5"}, "CN2 GIA"},
		{[]string{"59.43.130.1", "59.43.182.5", "59.43.190.9"}, "CN2 GIA"},
		{[]string{"202.96.209.5", "58.60.0.1"}, "163"},
	}
	for _, c := range telecom {
		if got := detectTelecomLine(c.hops); got != c.want {
			t.Fatalf("detectTelecomLine(%v) = %q, want %q", c.hops, got, c.want)
		}
	}

	unicom := []struct {
		hops []string
		want string
	}{
		{[]string{"210.22.97.1"}, "169"},
		{[]string{"219.158.9.9", "210.22.97.1"}, "4837"},
		{[]string{"210.51.40.2", "219.158.9.9"}, "9929"},
		{[]string{"218.105.7.7"}, "9929"},
		{[]string{"219.158.9.9", "218.105.7.7"}, "9929"},
	}
	for _, c := range unicom {
		if got := detectUnicomLine(c.hops); got != c.want {
			t.Fatalf("detectUnicomLine(%v) = %q, want %q", c.hops, got, c.want)
		}
	}

	mobile := []struct {
		hops []string
		want string
	}{
		{[]string{"117.131.0.1"}, "CMI"},
		{[]string{"221.183.4.4", "211.136.112.50"}, "CMI Basic"},
		{[]string{"211.137.130.1"}, "CMI Basic"},
		{[]string{"221.183.4.4"}, "CMI Basic"},
		{[]string{"223.118.3.3", "221.183.4.4"}, "CMIN2"},
		{[]string{"223.119.3.3"}, "CMIN2"},
		{[]string{"223.120.3.3"}, "CMIN2"},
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
