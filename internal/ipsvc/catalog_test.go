package ipsvc

import (
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

var embeddedServices = []Service{
	{Key: "cloudflare", Name: "Cloudflare CDN"},
	{Key: "facebook", Name: "Meta (Facebook)"},
	{Key: "google", Name: "Google"},
	{Key: "netflix", Name: "Netflix"},
	{Key: "private", Name: "内网"},
	{Key: "telegram", Name: "Telegram"},
	{Key: "twitter", Name: "X (Twitter)"},
}

func assertService(t *testing.T, c *Catalog, host, key string) {
	t.Helper()
	svc, ok := c.Lookup(host)
	if !ok || svc.Key != key {
		t.Fatalf("Lookup(%q) = %v, %v; want %q", host, svc, ok, key)
	}
}

func assertMiss(t *testing.T, c *Catalog, host string) {
	t.Helper()
	if svc, ok := c.Lookup(host); ok {
		t.Fatalf("Lookup(%q) = %v; want a miss", host, svc)
	}
}

func prefixRange(p netip.Prefix) (netip.Addr, netip.Addr) {
	b := p.Addr().AsSlice()
	hostBits := len(b)*8 - p.Bits()
	for i := len(b) - 1; hostBits > 0; i-- {
		n := min(hostBits, 8)
		b[i] |= byte(1<<n) - 1
		hostBits -= n
	}
	last, ok := netip.AddrFromSlice(b)
	if !ok {
		panic("unreachable")
	}
	return p.Addr(), last
}

func TestEmbeddedCatalog(t *testing.T) {
	c := MustNew()

	if got := c.Services(); !slices.Equal(got, embeddedServices) {
		t.Fatalf("Services() = %v, want %v", got, embeddedServices)
	}

	files, err := dataFiles()
	if err != nil {
		t.Fatalf("read embedded data: %v", err)
	}
	if fileKeys, nameKeys := slices.Sorted(maps.Keys(files)), slices.Sorted(maps.Keys(displayNames)); !slices.Equal(fileKeys, nameKeys) {
		t.Fatalf("display names %v must match data files %v one to one", nameKeys, fileKeys)
	}
	for _, svc := range embeddedServices {
		if got, ok := c.Get(svc.Key); !ok || got != svc {
			t.Fatalf("Get(%q) = %v, %v; want %v", svc.Key, got, ok, svc)
		}
	}
	if _, ok := c.Get("nope"); ok {
		t.Fatal("Get must reject an unknown key")
	}

	hasIPv4 := map[string]bool{}
	for key, text := range files {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' {
				continue
			}
			p := normalizePrefix(netip.MustParsePrefix(line))
			first, last := prefixRange(p)
			for _, addr := range []netip.Addr{first, last} {
				if svc, ok := c.Lookup(addr.String()); !ok || svc.Key != key {
					t.Fatalf("%s, an edge of %s declared by %q, resolves to %v, %v", addr, p, key, svc, ok)
				}
			}
			hasIPv4[key] = hasIPv4[key] || p.Addr().Is4()
		}
	}
	for _, svc := range embeddedServices {
		if !hasIPv4[svc.Key] {
			t.Fatalf("service %q declares no IPv4 range", svc.Key)
		}
	}
}

func TestLookupTelegramRanges(t *testing.T) {
	c := MustNew()
	want := Service{Key: "telegram", Name: "Telegram"}
	for _, host := range []string{"149.154.167.51", "91.108.16.1", "2001:b28:f23d::5", "::ffff:149.154.167.51"} {
		if svc, ok := c.Lookup(host); !ok || svc != want {
			t.Fatalf("Lookup(%q) = %v, %v; want %v", host, svc, ok, want)
		}
	}
}

func TestLookupPrivateRanges(t *testing.T) {
	c := MustNew()
	want := Service{Key: "private", Name: "内网"}
	for _, host := range []string{"10.0.0.1", "172.16.0.1", "192.168.1.1", "127.0.0.1", "169.254.1.1", "100.64.0.1", "::1", "fe80::1", "fd00::1"} {
		if svc, ok := c.Lookup(host); !ok || svc != want {
			t.Fatalf("Lookup(%q) = %v, %v; want %v", host, svc, ok, want)
		}
	}
}

func TestLookupMisses(t *testing.T) {
	c := MustNew()
	for _, host := range []string{
		"example.com",
		"149.154.167.51.example.com",
		"203.0.113.10",
		"2001:db8::1",
		"",
		"fe80::1%eth0",
		"149.154.167.51:443",
		"[2001:b28:f23d::5]",
	} {
		assertMiss(t, c, host)
	}
}

func TestCatalogLongestPrefixWins(t *testing.T) {
	c, err := newCatalog(map[string]string{
		"telegram": "149.154.160.0/20\n2001:b28:f23d::/48",
		"google":   "149.154.167.0/24\n2001:b28:f23d:5::/64",
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	for host, key := range map[string]string{
		"149.154.167.51":        "google",
		"149.154.166.255":       "telegram",
		"::ffff:149.154.167.51": "google",
		"2001:b28:f23d:5::1":    "google",
		"2001:b28:f23d::5":      "telegram",
	} {
		assertService(t, c, host, key)
	}
	for _, host := range []string{"149.154.159.255", "149.154.176.0", "2001:b28:f23e::1"} {
		assertMiss(t, c, host)
	}
}

func TestCatalogRejectsRangeDeclaredByTwoServices(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"same prefix":          {"telegram": "149.154.160.0/20", "google": "149.154.160.0/20"},
		"same masked prefix":   {"telegram": "149.154.160.0/20", "google": "149.154.175.255/20"},
		"mapped vs plain IPv4": {"telegram": "::ffff:149.154.160.0/116", "google": "149.154.160.0/20"},
	} {
		if _, err := newCatalog(files); err == nil {
			t.Errorf("%s: expected a construction error", name)
		}
	}

	c, err := newCatalog(map[string]string{"telegram": "10.0.0.1/8\n10.0.0.0/8"})
	if err != nil {
		t.Fatalf("one service may repeat its own range: %v", err)
	}
	assertService(t, c, "10.1.2.3", "telegram")
}

func TestCatalogRejectsInvalidData(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"not a CIDR":          {"telegram": "example.com"},
		"missing length":      {"telegram": "10.0.0.0"},
		"length out of range": {"telegram": "10.0.0.0/33"},
		"unknown service":     {"nope": "10.0.0.0/8"},
	} {
		if _, err := newCatalog(files); err == nil {
			t.Errorf("%s: expected a construction error", name)
		}
	}
}

func TestCatalogParsesDataFileFormat(t *testing.T) {
	c, err := newCatalog(map[string]string{"telegram": "# Source: example\r\n\r\n  ::ffff:149.154.160.0/116  \r\n"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if got := c.Services(); !slices.Equal(got, []Service{{Key: "telegram", Name: "Telegram"}}) {
		t.Fatalf("Services() = %v", got)
	}
	assertService(t, c, "149.154.167.51", "telegram")
	assertMiss(t, c, "2001:b28:f23d::5")
}
