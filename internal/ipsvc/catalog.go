// Package ipsvc maps IP addresses to the service that announces them, using
// network ranges embedded at build time.
package ipsvc

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

//go:embed data/*.txt
var data embed.FS

var displayNames = map[string]string{
	"telegram":   "Telegram",
	"google":     "Google",
	"netflix":    "Netflix",
	"facebook":   "Meta (Facebook)",
	"twitter":    "X (Twitter)",
	"cloudflare": "Cloudflare CDN",
	"private":    "内网",
}

type Service struct {
	Key  string
	Name string
}

type Catalog struct {
	services map[string]Service
	order    []Service
	v4       map[netip.Prefix]Service
	v6       map[netip.Prefix]Service
	v4Bits   []int
	v6Bits   []int
}

func MustNew() *Catalog {
	files, err := dataFiles()
	if err != nil {
		panic("ipsvc: " + err.Error())
	}
	c, err := newCatalog(files)
	if err != nil {
		panic("ipsvc: " + err.Error())
	}
	return c
}

func dataFiles() (map[string]string, error) {
	entries, err := fs.ReadDir(data, "data")
	if err != nil {
		return nil, err
	}
	files := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		raw, err := data.ReadFile("data/" + e.Name())
		if err != nil {
			return nil, err
		}
		files[strings.TrimSuffix(e.Name(), ".txt")] = string(raw)
	}
	return files, nil
}

func newCatalog(files map[string]string) (*Catalog, error) {
	c := &Catalog{
		services: make(map[string]Service, len(files)),
		v4:       make(map[netip.Prefix]Service),
		v6:       make(map[netip.Prefix]Service),
	}
	v4Lengths, v6Lengths := map[int]bool{}, map[int]bool{}
	for _, key := range slices.Sorted(maps.Keys(files)) {
		name, ok := displayNames[key]
		if !ok {
			return nil, fmt.Errorf("no display name for service %q", key)
		}
		svc := Service{Key: key, Name: name}
		c.services[key] = svc
		c.order = append(c.order, svc)
		for _, line := range strings.Split(files[key], "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' {
				continue
			}
			p, err := netip.ParsePrefix(line)
			if err != nil {
				return nil, fmt.Errorf("service %q: invalid CIDR %q", key, line)
			}
			p = normalizePrefix(p)
			table, lengths := c.v6, v6Lengths
			if p.Addr().Is4() {
				table, lengths = c.v4, v4Lengths
			}
			if owner, ok := table[p]; ok && owner.Key != key {
				return nil, fmt.Errorf("%s is declared by %q and %q", p, owner.Key, key)
			}
			table[p] = svc
			lengths[p.Bits()] = true
		}
	}
	c.v4Bits = descendingBits(v4Lengths)
	c.v6Bits = descendingBits(v6Lengths)
	return c, nil
}

func normalizePrefix(p netip.Prefix) netip.Prefix {
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked()
}

func descendingBits(set map[int]bool) []int {
	bits := slices.Sorted(maps.Keys(set))
	slices.Reverse(bits)
	return bits
}

func (c *Catalog) Lookup(host string) (Service, bool) {
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return Service{}, false
	}
	addr = addr.Unmap()
	table, lengths := c.v6, c.v6Bits
	if addr.Is4() {
		table, lengths = c.v4, c.v4Bits
	}
	for _, n := range lengths {
		if svc, ok := table[netip.PrefixFrom(addr, n).Masked()]; ok {
			return svc, true
		}
	}
	return Service{}, false
}

func (c *Catalog) Get(key string) (Service, bool) {
	svc, ok := c.services[key]
	return svc, ok
}

func (c *Catalog) Services() []Service {
	return slices.Clone(c.order)
}
