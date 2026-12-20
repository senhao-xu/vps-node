package subscription

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"

	"vps-node/internal/singbox"
)

func mustParseProxy(t *testing.T, link string) map[string]any {
	t.Helper()
	proxy, err := ParseShareURI(link)
	if err != nil {
		t.Fatalf("parse %q: %v", link, err)
	}
	return proxy
}

func TestEntryKeyIgnoresName(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	original := mustParseProxy(t, "ss://aes-128-gcm:secret@a.example.com:8388#A")
	renamed := mustParseProxy(t, "ss://aes-128-gcm:secret@a.example.com:8388#A-renamed")

	key, err := EntryKey(appKey, original)
	if err != nil {
		t.Fatalf("entry key: %v", err)
	}
	if len(key) != 64 {
		t.Fatalf("key must be 64 hex chars, got %q", key)
	}
	if _, err := hex.DecodeString(key); err != nil {
		t.Fatalf("key must be hex: %v", err)
	}
	renamedKey, err := EntryKey(appKey, renamed)
	if err != nil {
		t.Fatalf("renamed entry key: %v", err)
	}
	if key != renamedKey {
		t.Fatalf("key must not depend on the name: %q != %q", key, renamedKey)
	}
}

func TestEntryKeysPreviousShareLinkKey(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	vmessDoc := map[string]any{
		"v": "2", "add": "node.example", "port": "443", "id": "old-vmess",
		"net": "tcp", "tls": "tls", "allowInsecure": true,
	}
	encoded, err := json.Marshal(vmessDoc)
	if err != nil {
		t.Fatal(err)
	}
	links := []string{
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#VLESS",
		"vmess://" + base64.StdEncoding.EncodeToString(encoded),
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&type=httpupgrade&path=/vless#VLESS-Upgrade",
		"trojan://tpass@node.example:443?type=httpupgrade&path=/trojan#Trojan-Upgrade",
	}
	for _, link := range links {
		proxy, err := ParseShareURI(link)
		if err != nil {
			t.Fatal(err)
		}
		previous := withoutName(proxy)
		delete(previous, "skip-cert-verify")
		if proxy["type"] == "vmess" && proxy["tls"] != true {
			delete(previous, "servername")
		}
		if ws, ok := previous["ws-opts"].(map[string]any); ok && ws["v2ray-http-upgrade"] == true {
			previous["network"] = "httpupgrade"
			delete(previous, "ws-opts")
		}
		want, err := EntryKey(appKey, previous)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := ResolveEntries(appKey, []string{link}, nil)
		if err != nil || len(resolved) != 1 {
			t.Fatalf("resolve %s: %v", link, err)
		}
		if resolved[0].PreviousKey != want || resolved[0].PreviousKey == resolved[0].Key {
			t.Fatalf("previous key mismatch for %s: got %q want %q", link, resolved[0].PreviousKey, want)
		}
		if _, err := singbox.ProxyToOutbound(proxy); err != nil {
			t.Fatalf("valid current entry should convert: %v", err)
		}
	}

	plain := mustParseProxy(t, "vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls#Plain")
	plainKey, err := EntryKey(appKey, plain)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveEntries(appKey, []string{
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls#Plain",
		"vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#Insecure",
	}, nil)
	if err != nil || len(resolved) != 2 {
		t.Fatalf("resolve exact collision: %v", err)
	}
	if resolved[0].Key != plainKey || resolved[0].PreviousKey != "" || resolved[1].PreviousKey != "" {
		t.Fatalf("exact key must take precedence: %+v", resolved)
	}
}

func TestEntryKeysDisambiguateHTTPUpgrade(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	base := "vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&type=httpupgrade&path="
	links := []string{base + "/one#One", base + "/two#Two", base + "/one#Duplicate"}
	resolved, err := ResolveEntries(appKey, links, nil)
	if err != nil || len(resolved) != 3 {
		t.Fatalf("resolve: %v", err)
	}
	if resolved[0].Key != resolved[2].Key || resolved[0].Key == resolved[1].Key {
		t.Fatalf("unexpected key collision: %+v", resolved)
	}
	for _, entry := range resolved {
		if entry.PreviousKey != "" || entry.AmbiguousKey == "" {
			t.Fatalf("shared previous key must be ambiguous: %+v", entry)
		}
	}
	overrides := map[string]EntryOverride{}
	for _, entry := range resolved {
		overrides[entry.AmbiguousKey] = EntryOverride{Name: "wrong", Server: "192.0.2.1"}
	}
	if _, ok := LookupEntry(overrides, resolved[0].EntryKeys); ok {
		t.Fatal("ambiguous key must not match an override")
	}
	outLinks, _ := SelectEntries(appKey, links, nil, nil, overrides)
	if !reflect.DeepEqual(outLinks, links) {
		t.Fatalf("ambiguous key must not rewrite links: %v", outLinks)
	}
}

func TestSelectEntriesPreviousKeyAuthorizationAndOverride(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	link := "vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#Entry"
	other := "vless://32d38d6a-66b7-42ba-8620-3e0d3196a838@node.example:443?security=tls&allowInsecure=1#Other"
	resolved, err := ResolveEntries(appKey, []string{link, other}, nil)
	if err != nil {
		t.Fatal(err)
	}
	previousKey := resolved[0].PreviousKey
	if previousKey == "" {
		t.Fatal("expected previous key")
	}
	allowed := map[string]struct{}{previousKey: {}}
	outLinks, _ := SelectEntries(appKey, []string{link, "ss://aes-128-gcm:secret@other.example:8388#Denied"}, nil, allowed, nil)
	if !reflect.DeepEqual(outLinks, []string{link}) {
		t.Fatalf("previous key whitelist: %v", outLinks)
	}
	overrides := map[string]EntryOverride{previousKey: {Name: "Renamed", Server: "192.0.2.8"}}
	outLinks, outProxies := SelectEntries(appKey, []string{link, other}, nil, nil, overrides)
	if len(outLinks) != 2 || len(outProxies) != 0 {
		t.Fatalf("override output lengths: %v %v", outLinks, outProxies)
	}
	for _, rewritten := range outLinks {
		proxy, err := ParseShareURI(rewritten)
		if err != nil || proxy["name"] != "Renamed" || proxy["server"] != "192.0.2.8" {
			t.Fatalf("previous key override not applied: %s %v", rewritten, err)
		}
	}
}

func TestEntryKeyDependsOnConnectionAndAppKey(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	base := mustParseProxy(t, "ss://aes-128-gcm:secret@a.example.com:8388#A")
	otherServer := mustParseProxy(t, "ss://aes-128-gcm:secret@b.example.com:8388#A")
	otherPort := mustParseProxy(t, "ss://aes-128-gcm:secret@a.example.com:8389#A")

	baseKey, _ := EntryKey(appKey, base)
	serverKey, _ := EntryKey(appKey, otherServer)
	portKey, _ := EntryKey(appKey, otherPort)
	if baseKey == serverKey || baseKey == portKey {
		t.Fatalf("different connection parameters must yield different keys: %q %q %q", baseKey, serverKey, portKey)
	}

	otherAppKey, _ := EntryKey([]byte("fedcba9876543210fedcba9876543210"), base)
	if baseKey == otherAppKey {
		t.Fatal("a different appKey must yield a different key")
	}
}

func TestLinkEntryKeyUnparseable(t *testing.T) {
	if _, ok := LinkEntryKey([]byte("key"), "not-a-link"); ok {
		t.Fatal("unparseable link must not have a key")
	}
	key, ok := LinkEntryKey([]byte("key"), "ss://aes-128-gcm:secret@a.example.com:8388#A")
	if !ok || len(key) != 64 {
		t.Fatalf("parsable link must yield a 64-char key, got %q ok=%v", key, ok)
	}
}

func TestEntryKeyHandlesNestedMapsDeterministically(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	proxy := map[string]any{
		"name": "P1", "type": "vmess", "server": "p1.example.com", "port": 443,
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]any{"Host": "p1.example.com"}},
	}
	first, err := EntryKey(appKey, proxy)
	if err != nil {
		t.Fatalf("entry key: %v", err)
	}
	// A shallow copy with a nested map replaced by an equal map must be stable.
	reordered := map[string]any{
		"ws-opts": map[string]any{"headers": map[string]any{"Host": "p1.example.com"}, "path": "/ws"},
		"port":    443, "server": "p1.example.com", "type": "vmess", "name": "renamed",
	}
	second, err := EntryKey(appKey, reordered)
	if err != nil {
		t.Fatalf("entry key: %v", err)
	}
	if first != second {
		t.Fatalf("nested maps must hash deterministically: %q != %q", first, second)
	}
	// Mutating the nested options must change the key.
	proxy["ws-opts"].(map[string]any)["path"] = "/other"
	changed, _ := EntryKey(appKey, proxy)
	if changed == first {
		t.Fatal("changing nested transport options must change the key")
	}
}

func TestSummarizeEntriesAttachesKeys(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	links := []string{
		"ss://aes-128-gcm:secret@a.example.com:8388#A",
		"not-a-link",
	}
	proxies := []map[string]any{
		{"name": "P1", "type": "trojan", "server": "p1.example.com", "port": 443},
		{"type": "ss", "server": "no-name.example.com", "port": 80},
	}
	entries, skipped := SummarizeEntries(appKey, links, proxies)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Name != "A" || entries[0].Type != "ss" || entries[0].Server != "a.example.com" || entries[0].Port != 8388 {
		t.Fatalf("link summary: %+v", entries[0])
	}
	if entries[1].Name != "P1" || entries[1].Type != "trojan" {
		t.Fatalf("proxy summary: %+v", entries[1])
	}
	for _, entry := range entries {
		if len(entry.Key) != 64 {
			t.Fatalf("entry %q must carry a 64-char key: %+v", entry.Name, entry)
		}
	}
	if len(skipped) != 2 || skipped[0] != "not-a-link" || skipped[1] != "proxy #1" {
		t.Fatalf("skipped = %v", skipped)
	}
}

func TestResolveEntriesKeepsProxyAndLink(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")
	links := []string{
		"ss://aes-128-gcm:secret@a.example.com:8388#A",
		"not-a-link",
	}
	proxies := []map[string]any{
		{"name": "P1", "type": "trojan", "server": "p1.example.com", "port": 443, "password": "pw"},
		{"type": "ss", "server": "no-name.example.com", "port": 80},
	}
	entries, err := ResolveEntries(appKey, links, proxies)
	if err != nil {
		t.Fatalf("resolve entries: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Name != "A" || entries[0].Link != links[0] || entries[0].Proxy["type"] != "ss" {
		t.Fatalf("link entry: %+v", entries[0])
	}
	if entries[1].Name != "P1" || entries[1].Link != "" || entries[1].Proxy["server"] != "p1.example.com" {
		t.Fatalf("proxy entry: %+v", entries[1])
	}
	// Keys match what SummarizeEntries reports for the same entries.
	summaries, _ := SummarizeEntries(appKey, links, proxies)
	for i, entry := range entries {
		if entry.Key != summaries[i].Key {
			t.Fatalf("resolved key %d mismatch: %q != %q", i, entry.Key, summaries[i].Key)
		}
	}
}
