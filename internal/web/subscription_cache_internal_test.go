package web

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func newFixedCache(now func() time.Time) *subscriptionCache {
	c := newSubscriptionCache(now)
	c.ttlJitter = 0
	return c
}

func TestSubscriptionCacheRenderOnceWithinTTL(t *testing.T) {
	now := time.Now()
	clock := now
	c := newFixedCache(func() time.Time { return clock })
	renders := 0
	render := func() []byte {
		renders++
		return []byte("body")
	}
	first := c.put("k", render())
	if renders != 1 {
		t.Fatalf("renders = %d, want 1", renders)
	}
	for i := 0; i < 3; i++ {
		clock = now.Add(time.Duration(i+1) * time.Second)
		entry, ok := c.get("k")
		if !ok {
			t.Fatalf("get %d: cache miss within TTL", i)
		}
		if entry.etag != first.etag || string(entry.body) != "body" {
			t.Fatalf("get %d: unexpected entry %q %q", i, entry.etag, entry.body)
		}
	}
	if renders != 1 {
		t.Fatalf("renders = %d, want 1 (cache must serve within TTL)", renders)
	}
}

func TestSubscriptionCacheExpiresAndReRenders(t *testing.T) {
	now := time.Now()
	clock := now
	c := newFixedCache(func() time.Time { return clock })
	n := 0
	render := func() []byte {
		n++
		if n == 1 {
			return []byte("v1")
		}
		return []byte("v2")
	}
	first := c.put("k", render())
	if _, ok := c.get("k"); !ok {
		t.Fatal("get at T+0 must hit")
	}
	clock = now.Add(c.ttl("k") - time.Second)
	if _, ok := c.get("k"); !ok {
		t.Fatal("get just before expiry must hit")
	}
	clock = now.Add(c.ttl("k"))
	if _, ok := c.get("k"); ok {
		t.Fatal("get at expiry must miss")
	}
	second := c.put("k", render())
	if second.etag == first.etag {
		t.Fatal("changed body must produce a new ETag")
	}
	if _, ok := c.get("k"); !ok {
		t.Fatal("re-put must be served")
	}
}

func TestSubscriptionCacheTTLJitterBounds(t *testing.T) {
	now := time.Now()
	c := newSubscriptionCache(func() time.Time { return now })
	seen := map[time.Duration]bool{}
	for i := 0; i < 32; i++ {
		key := strings.Repeat("k", i+1)
		ttl := c.ttl(key)
		if ttl < c.ttlBase || ttl >= c.ttlBase+c.ttlJitter {
			t.Fatalf("ttl(%q) = %v outside [%v, %v)", key, ttl, c.ttlBase, c.ttlBase+c.ttlJitter)
		}
		if ttl != c.ttl(key) {
			t.Fatalf("ttl(%q) must be deterministic", key)
		}
		seen[ttl] = true
	}
	if len(seen) < 2 {
		t.Fatal("jitter must produce distinct TTLs across keys")
	}
}

func TestSubscriptionCacheEvictsSoonestToExpireWhenFull(t *testing.T) {
	now := time.Now()
	clock := now
	c := newFixedCache(func() time.Time { return clock })
	c.capacity = 2
	c.put("a", []byte("a"))
	clock = now.Add(time.Second)
	c.put("b", []byte("b"))
	clock = now.Add(2 * time.Second)
	c.put("c", []byte("c"))
	if _, ok := c.get("a"); ok {
		t.Fatal("earliest-expiring entry must be evicted")
	}
	if _, ok := c.get("b"); !ok {
		t.Fatal("live entry b must survive")
	}
	if _, ok := c.get("c"); !ok {
		t.Fatal("live entry c must survive")
	}
}

func TestSubscriptionCacheEvictsExpiredFirst(t *testing.T) {
	now := time.Now()
	clock := now
	c := newFixedCache(func() time.Time { return clock })
	c.capacity = 2
	c.put("a", []byte("a"))
	clock = now.Add(time.Second)
	c.put("b", []byte("b"))
	clock = now.Add(30 * time.Second)
	c.put("c", []byte("c"))
	if _, ok := c.get("a"); ok {
		t.Fatal("expired entry must be gone")
	}
	if _, ok := c.get("b"); ok {
		t.Fatal("expired entry must be gone")
	}
	if _, ok := c.get("c"); !ok {
		t.Fatal("fresh entry must survive")
	}
}

func TestSubscriptionCacheConcurrentAccess(t *testing.T) {
	now := time.Now()
	c := newFixedCache(func() time.Time { return now })
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				key := string(rune('a' + g%4))
				if i%2 == 0 {
					c.put(key, []byte{byte(g), byte(i)})
				}
				_, _ = c.get(key)
			}
		}(g)
	}
	wg.Wait()
}

func TestSubscriptionCacheKeySeparatesContentEpochs(t *testing.T) {
	if subscriptionCacheKey("tok", "general", 1) == subscriptionCacheKey("tok", "general", 2) {
		t.Fatal("keys must differ across epochs")
	}
	if subscriptionCacheKey("tok", "general", 7) == subscriptionCacheKey("tok", "clash-meta", 7) ||
		subscriptionCacheKey("tok", "general", 7) == subscriptionCacheKey("other", "general", 7) {
		t.Fatal("keys must still separate token and format within one epoch")
	}

	now := time.Now()
	c := newFixedCache(func() time.Time { return now })
	oldKey := subscriptionCacheKey("tok", "general", 1)
	newKey := subscriptionCacheKey("tok", "general", 2)
	c.put(oldKey, []byte("old-body"))
	if entry, ok := c.get(newKey); ok {
		t.Fatalf("new epoch must miss after a bump, got %+v", entry)
	}
	entry, ok := c.get(oldKey)
	if !ok || string(entry.body) != "old-body" {
		t.Fatalf("old epoch entry must remain until TTL eviction: ok=%v entry=%+v", ok, entry)
	}
}

func TestStrongETagFormat(t *testing.T) {
	etag := strongETag([]byte("body"))
	if len(etag) != 66 || etag[0] != '"' || etag[65] != '"' {
		t.Fatalf("etag must be a quoted 64-char hex sha256: %q", etag)
	}
	if etag == strongETag([]byte("other")) {
		t.Fatal("different bodies must produce different etags")
	}
	if etag != strongETag([]byte("body")) {
		t.Fatal("same body must produce the same etag")
	}
}

func TestIfNoneMatchMatching(t *testing.T) {
	etag := strongETag([]byte("body"))
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{etag, true},
		{`W/` + etag, true},
		{`"other", ` + etag, true},
		{etag + `, "other"`, true},
		{`"other"`, false},
		{"*", true},
	}
	for _, tc := range cases {
		if got := ifNoneMatchMatches(tc.header, etag); got != tc.want {
			t.Fatalf("ifNoneMatchMatches(%q, etag) = %v, want %v", tc.header, got, tc.want)
		}
	}
}
