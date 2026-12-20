package subscription

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var flowLineRE = regexp.MustCompile(`^  - \{ .+ \}$`)

func proxiesBlock(t *testing.T, doc string) ([]string, string) {
	t.Helper()
	lines := strings.SplitAfter(doc, "\n")
	start := -1
	for i, line := range lines {
		if line == "proxies:\n" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("document has no top-level proxies block:\n%s", doc)
	}
	var block []string
	i := start
	for ; i < len(lines) && strings.HasPrefix(lines[i], "  - {"); i++ {
		block = append(block, lines[i])
	}
	if i >= len(lines) {
		t.Fatalf("proxies block is not followed by a top-level key:\n%s", doc)
	}
	return block, lines[i]
}

func TestRenderClashProxiesAreSingleFlowLines(t *testing.T) {
	appKey := make([]byte, 32)
	user := User{ID: 1, UUID: "user-uuid"}

	hy2 := testNode(t, "hysteria2")
	hy2.Name = "🇭🇰 香港01"
	hy2.Address = "42.200.173.250"
	hy2.Settings["tls"] = map[string]any{"server_name": "www.example.cn", "allow_insecure": true}
	hy2.Settings["hop_interval"] = "20000-50000"

	vless := testNode(t, "vless")
	vless.ID, vless.Name, vless.Address = 2, "us-vless", "us.example.com"

	ss := testNode(t, "shadowsocks")
	ss.ID, ss.Name, ss.Address = 3, "sg-ss", "sg.example.com"

	anytls := testNode(t, "anytls")
	anytls.ID, anytls.Name, anytls.Address = 4, "jp-anytls", "jp.example.com"

	socks := testNode(t, "socks")
	socks.ID, socks.Name, socks.Address = 5, "us-socks", "us2.example.com"

	httpNode := testNode(t, "http")
	httpNode.ID, httpNode.Name, httpNode.Address = 6, "us-http", "us3.example.com"

	custom := []CustomSource{
		{ID: 7, Name: "links", Links: []string{
			"trojan://pw@up.example.com:443?sni=www.bing.com&type=tcp#%E5%89%A9%E4%BD%99%E6%B5%81%E9%87%8F%EF%BC%9A59.99%20GB",
			"garbage line",
		}},
		{ID: 8, Name: "upstream", Proxies: []map[string]any{
			{"password": "x", "name": "ext hy2", "skip-cert-verify": true, "sni": "a.b.c", "server": "209.9.200.180", "port": 443, "type": "hysteria2", "udp": true, "ports": "20000-50000"},
		}},
	}

	out, err := RenderClashFilteredMerged(appKey, user, DefaultClashMetaTemplate,
		[]Node{hy2, vless, ss, anytls, socks, httpNode}, custom, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(out)

	block, next := proxiesBlock(t, doc)
	if len(block) != 8 {
		t.Fatalf("expected one line per proxy (8), got %d:\n%s", len(block), doc)
	}
	for i, line := range block {
		if !flowLineRE.MatchString(strings.TrimRight(line, "\n")) {
			t.Fatalf("proxy %d is not a single padded flow line: %q", i, line)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(next), ":") || strings.HasPrefix(next, " ") {
		t.Fatalf("proxies block must be followed by a top-level key, got %q", next)
	}
	if !strings.Contains(doc, "\n  enable: true\n") {
		t.Fatalf("document must use 2-space indentation:\n%s", doc)
	}

	wantHy2 := "  - { name: 🇭🇰 香港01, type: hysteria2, server: 42.200.173.250, port: 443, password: user-uuid, sni: www.example.cn, skip-cert-verify: true, ports: 20000-50000 }\n"
	if block[0] != wantHy2 {
		t.Fatalf("hysteria2 line = %q, want %q", block[0], wantHy2)
	}
	if !strings.HasPrefix(block[1], "  - { name: us-vless, type: vless, server: us.example.com, port: 443, uuid: user-uuid, udp: true, network: tcp, flow: xtls-rprx-vision, tls: true, servername: example.com, client-fingerprint: chrome, reality-opts: {public-key: ") ||
		!strings.HasSuffix(strings.TrimRight(block[1], "\n"), ", short-id: 0123abcd} }") {
		t.Fatalf("vless line = %q", block[1])
	}
	if !strings.HasPrefix(block[2], "  - { name: sg-ss, type: ss, server: sg.example.com, port: 443, cipher: 2022-blake3-aes-128-gcm, password: ") ||
		!strings.HasSuffix(strings.TrimRight(block[2], "\n"), ", udp: true }") {
		t.Fatalf("shadowsocks line = %q", block[2])
	}
	wantAnyTLS := "  - { name: jp-anytls, type: anytls, server: jp.example.com, port: 443, password: user-uuid, udp: true, sni: example.com, skip-cert-verify: false }\n"
	if block[3] != wantAnyTLS {
		t.Fatalf("anytls line = %q, want %q", block[3], wantAnyTLS)
	}
	wantSocks := "  - { name: us-socks, type: socks5, server: us2.example.com, port: 443, password: user-uuid, username: u-1, udp: true }\n"
	if block[4] != wantSocks {
		t.Fatalf("socks line = %q, want %q", block[4], wantSocks)
	}
	wantHTTP := "  - { name: us-http, type: http, server: us3.example.com, port: 443, password: user-uuid, username: u-1, udp: true, tls: true, sni: example.com, skip-cert-verify: false }\n"
	if block[5] != wantHTTP {
		t.Fatalf("http line = %q, want %q", block[5], wantHTTP)
	}
	wantTrojan := "  - { name: 剩余流量：59.99 GB, type: trojan, server: up.example.com, port: 443, password: pw, udp: true, network: tcp, sni: www.bing.com }\n"
	if block[6] != wantTrojan {
		t.Fatalf("trojan line = %q, want %q", block[6], wantTrojan)
	}
	wantExt := "  - { name: ext hy2, type: hysteria2, server: 209.9.200.180, port: 443, password: x, udp: true, sni: a.b.c, skip-cert-verify: true, ports: 20000-50000 }\n"
	if block[7] != wantExt {
		t.Fatalf("upstream line = %q, want %q", block[7], wantExt)
	}
}

func TestRenderClashEmitsAstralRunesLiterally(t *testing.T) {
	appKey := make([]byte, 32)
	node := testNode(t, "hysteria2")
	node.Name = "🇭🇰 香港01"
	literal := "🇯🇵 flag \\U0001F1ED and 🇭🇰"
	custom := []CustomSource{{ID: 7, Name: "upstream", Proxies: []map[string]any{
		{"name": literal, "type": "trojan", "server": "t.example.com", "port": 443, "password": "pw"},
	}}}

	out, err := RenderClashFilteredMerged(appKey, User{UUID: "user-uuid"}, customTestTemplate, []Node{node}, custom, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(out)
	if !strings.Contains(doc, "🇭🇰 香港01") {
		t.Fatalf("emoji name must be emitted literally:\n%s", doc)
	}
	if strings.Count(doc, literal) < 2 {
		t.Fatalf("name with a literal \\U0001F1ED text must appear in proxies and proxy-groups:\n%s", doc)
	}
	if strings.Count(doc, "\\U0001F1ED") != 2 {
		t.Fatalf("only the literal text may contain \\U0001F1ED, got:\n%s", doc)
	}

	var parsed struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Proxies) != 2 {
		t.Fatalf("expected 2 proxies, got %v", parsed.Proxies)
	}
	if parsed.Proxies[0]["name"] != "🇭🇰 香港01" || parsed.Proxies[1]["name"] != literal {
		t.Fatalf("round trip changed names: %v / %v", parsed.Proxies[0]["name"], parsed.Proxies[1]["name"])
	}
}

func TestMarshalClashMatchesBlockMarshal(t *testing.T) {
	config := map[string]any{
		"mode": "rule",
		"dns":  map[string]any{"enable": true, "nameserver": []any{"223.5.5.5", "https://dns.google/dns-query#Proxy"}},
		"tun":  map[string]any{"enable": true, "mtu": 1500},
	}
	proxies := []map[string]any{
		{"name": `weird "name" with 'quotes' \ and \U0001F1ED literal, yes: no #tag`, "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-128-gcm", "password": "p\"w\\d"},
		{"name": "🇯🇵 flag \U0001F1ED", "type": "trojan", "server": "t.example.com", "port": 443, "password": "pw",
			"reality-opts": map[string]any{"public-key": "k", "short-id": "0123abcd", "z-extra": true}, "alpn": []any{"h2", "http/1.1"}},
		{"name": "private \uF8FF marker", "type": "ss", "server": "p.example.com", "port": 1, "password": "\U0001F1ED"},
		{"🇰🇷": true, "123": "port-ish key", "name": "type-like keys", "type": "ss", "server": "k.example.com", "port": 2},
		{"name": "numbers", "type": "ss", "server": "n.example.com", "port": 3, "password": "1234", "udp": "true",
			"ws-opts": map[string]any{"path": "/x", "headers": map[string]any{"Host": "a.b.c"}}, "alpn": []any{}, "empty": nil},
		{"name": "multi\nline", "type": "ss", "server": "m.example.com", "port": 4, "password": "a\nb"},
	}

	wantConfig := map[string]any{}
	for key, value := range config {
		wantConfig[key] = value
	}
	wantConfig["proxies"] = proxies
	want, err := yaml.Marshal(wantConfig)
	if err != nil {
		t.Fatal(err)
	}
	got, err := marshalClash(config, proxies)
	if err != nil {
		t.Fatal(err)
	}

	var wantDoc, gotDoc map[string]any
	if err := yaml.Unmarshal(want, &wantDoc); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(got, &gotDoc); err != nil {
		t.Fatalf("output must stay valid YAML: %v\n%s", err, got)
	}
	if !reflect.DeepEqual(gotDoc, wantDoc) {
		t.Fatalf("flow output parses differently than the block output:\nold:\n%s\nnew:\n%s", want, got)
	}
	if strings.Count(string(got), "\\U0001F1ED") != 1 {
		t.Fatalf("only the literal text may keep \\U0001F1ED:\n%s", got)
	}
}

func TestMarshalClashEmptyAndSparseProxies(t *testing.T) {
	out, err := marshalClash(map[string]any{"mode": "rule"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "mode: rule\nproxies: []\n" {
		t.Fatalf("empty proxies = %q", out)
	}
	out, err = marshalClash(map[string]any{"mode": "rule"}, []map[string]any{{}})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "mode: rule\nproxies:\n  - {}\n" {
		t.Fatalf("empty proxy map = %q", out)
	}
}

func TestMaskAstralRunesExhaustedPUAStaysValidYAML(t *testing.T) {
	// Generate >6401 distinct astral runes (more than the 6400 BMP PUA slots 0xE000..0xF8FF).
	const total = 6500
	var sb strings.Builder
	for i := 0; i < total; i++ {
		sb.WriteRune(rune(0x10000 + i))
	}
	bigName := sb.String()

	proxies := []map[string]any{
		{"name": bigName, "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"},
	}
	out, err := marshalClash(map[string]any{"mode": "rule"}, proxies)
	if err != nil {
		t.Fatalf("marshalClash: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("marshaled output must remain valid YAML after PUA exhaustion: %v", err)
	}
	gotProxies, ok := doc["proxies"].([]any)
	if !ok || len(gotProxies) != 1 {
		t.Fatalf("unexpected proxies after round-trip: %v", doc["proxies"])
	}
	gotName, _ := gotProxies[0].(map[string]any)["name"].(string)
	if gotName != bigName {
		t.Fatalf("name length mismatch after PUA exhaustion: got %d runes, want %d", len([]rune(gotName)), len([]rune(bigName)))
	}
}
