package subscription

import (
	"encoding/base64"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	"vps-node/internal/singbox"
)

func snellNode(t *testing.T) Node {
	t.Helper()
	return Node{ID: 8, Name: "node snell", Protocol: "snell", Address: "snell.example.com", Port: 11080,
		Settings: map[string]any{},
		Secret:   map[string]any{"psk": "snell-shared-psk-123"}}
}

func renderSnellGeneral(t *testing.T, key []byte, node Node, user User) string {
	t.Helper()
	encoded, err := RenderGeneral(key, user, []Node{node})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRenderSnellLinkAndProxy(t *testing.T) {
	key := make([]byte, 32)
	user := User{ID: 9, UUID: "uuid-9"}
	node := snellNode(t)

	link := renderSnellGeneral(t, key, node, user)
	want := "snell://snell-shared-psk-123@snell.example.com:11080?mode=default&userkey=uuid-9&version=6#node%20snell"
	if link != want {
		t.Fatalf("snell link = %q, want %q", link, want)
	}

	template := "proxy-groups:\n  - {name: snell, type: select, proxies: [__SNELL_PROXIES__]}\n"
	out, err := RenderClash(key, user, template, []Node{node})
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(out, &config); err != nil {
		t.Fatal(err)
	}
	proxy := config["proxies"].([]any)[0].(map[string]any)
	if proxy["type"] != "snell" || proxy["psk"] != "snell-shared-psk-123" ||
		proxy["version"] != 6 || proxy["userkey"] != "uuid-9" || proxy["mode"] != "default" || proxy["udp"] != true {
		t.Fatalf("unexpected snell clash proxy: %+v", proxy)
	}
	groups := config["proxy-groups"].([]any)
	expanded := groups[0].(map[string]any)["proxies"].([]any)
	if len(expanded) != 1 || expanded[0].(string) != "node snell" {
		t.Fatalf("__SNELL_PROXIES__ must expand to the snell node, got %v", expanded)
	}
}

func TestRenderSnellCustomMode(t *testing.T) {
	key := make([]byte, 32)
	node := snellNode(t)
	node.Settings["mode"] = singbox.SnellModeUnshaped

	link := renderSnellGeneral(t, key, node, User{UUID: "uuid-9"})
	if !strings.Contains(link, "mode=unshaped") {
		t.Fatalf("snell link must carry the configured mode: %q", link)
	}

	template := "proxy-groups:\n  - {name: all, type: select, proxies: [__ALL_PROXIES__]}\n"
	out, err := RenderClash(key, User{UUID: "uuid-9"}, template, []Node{node})
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(out, &config); err != nil {
		t.Fatal(err)
	}
	proxy := config["proxies"].([]any)[0].(map[string]any)
	if proxy["mode"] != singbox.SnellModeUnshaped {
		t.Fatalf("clash proxy must mirror the mode: %+v", proxy)
	}
}

func TestRenderSnellWithoutPSKSkipped(t *testing.T) {
	key := make([]byte, 32)
	broken := snellNode(t)
	broken.Secret = map[string]any{}
	good := snellNode(t)
	good.ID = 9
	good.Name = "good"

	var skipped []int64
	text := RenderGeneralLinks(key, User{UUID: "uuid"}, []Node{broken, good}, func(n Node, err error) {
		skipped = append(skipped, n.ID)
	})
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "snell://") || strings.Contains(string(raw), "node snell") {
		t.Fatalf("expected only the healthy snell node in %q", string(raw))
	}
	if len(skipped) != 1 || skipped[0] != 8 {
		t.Fatalf("expected node 8 to be skipped, got %v", skipped)
	}
}

func TestRenderSnellLinkEscapesPSK(t *testing.T) {
	key := make([]byte, 32)
	user := User{UUID: "uuid-9"}
	node := snellNode(t)
	node.Secret["psk"] = "ps k@1"

	link := renderSnellGeneral(t, key, node, user)
	want := "snell://ps%20k%401@snell.example.com:11080?mode=default&userkey=uuid-9&version=6#node%20snell"
	if link != want {
		t.Fatalf("snell link must escape the psk userinfo: %q", link)
	}
}

func TestRenderSnellIPv6ExtraEntry(t *testing.T) {
	key := make([]byte, 32)
	node := snellNode(t)
	node.IPv6Address = "2001:db8::1"

	template := "proxy-groups:\n  - {name: all, type: select, proxies: [__ALL_PROXIES__]}\n"
	out, err := RenderClash(key, User{UUID: "uuid"}, template, []Node{node})
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(out, &config); err != nil {
		t.Fatal(err)
	}
	proxies := config["proxies"].([]any)
	if len(proxies) != 2 {
		t.Fatalf("expected a primary and an IPv6 proxy, got %v", proxies)
	}
	primary := proxies[0].(map[string]any)
	extra := proxies[1].(map[string]any)
	if primary["server"] != "snell.example.com" || extra["server"] != "2001:db8::1" || extra["name"] != "node snell-v6" {
		t.Fatalf("unexpected snell family entries: %v / %v", primary, extra)
	}
	if extra["psk"] != primary["psk"] || extra["userkey"] != primary["userkey"] {
		t.Fatalf("IPv6 entry must share credentials with the primary: %v", extra)
	}
}
