package web

import (
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"time"
)

const subscriptionCacheMaxEntries = 1024

type subscriptionCacheEntry struct {
	nodes   int
	body    []byte
	etag    string
	expires time.Time
}

type subscriptionCache struct {
	mu        sync.Mutex
	now       func() time.Time
	entries   map[string]subscriptionCacheEntry
	capacity  int
	ttlBase   time.Duration
	ttlJitter time.Duration
}

func newSubscriptionCache(now func() time.Time) *subscriptionCache {
	return &subscriptionCache{
		now:       now,
		entries:   make(map[string]subscriptionCacheEntry),
		capacity:  subscriptionCacheMaxEntries,
		ttlBase:   25 * time.Second,
		ttlJitter: 5 * time.Second,
	}
}

// subscriptionCacheKey namespaces a subscriber's format entry under the
// current content epoch: after repo.BumpContentEpoch the old keys can never
// match again, so mutations invalidate immediately while TTL eviction reclaims
// the stale entries.
func subscriptionCacheKey(tokenHash, flag string, epoch uint64) string {
	return tokenHash + "\x00" + flag + "\x00" + strconv.FormatUint(epoch, 10)
}

// ttl spreads expiry across [ttlBase, ttlBase+ttlJitter) deterministically per
// key so entries created in a burst do not all expire on the same tick.
func (c *subscriptionCache) ttl(key string) time.Duration {
	if c.ttlJitter <= 0 {
		return c.ttlBase
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return c.ttlBase + time.Duration(h.Sum32()%uint32(c.ttlJitter/time.Second))*time.Second
}

func (c *subscriptionCache) get(key string) (subscriptionCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return subscriptionCacheEntry{}, false
	}
	if !c.now().Before(entry.expires) {
		delete(c.entries, key)
		return subscriptionCacheEntry{}, false
	}
	return entry, true
}

func (c *subscriptionCache) put(key string, body []byte) subscriptionCacheEntry {
	return c.putCounted(key, body, 0)
}
func (c *subscriptionCache) putCounted(key string, body []byte, nodes int) subscriptionCacheEntry {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.capacity {
		c.evictLocked(now)
	}
	entry := subscriptionCacheEntry{nodes: nodes, body: body, etag: strongETag(body), expires: now.Add(c.ttl(key))}
	c.entries[key] = entry
	return entry
}

// evictLocked drops expired entries first, then the soonest-to-expire live
// entries until there is room for one more.
func (c *subscriptionCache) evictLocked(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			delete(c.entries, key)
		}
	}
	for len(c.entries) >= c.capacity {
		victim := ""
		var victimExpires time.Time
		found := false
		for key, entry := range c.entries {
			if !found || entry.expires.Before(victimExpires) {
				victim, victimExpires, found = key, entry.expires, true
			}
		}
		if !found {
			return
		}
		delete(c.entries, victim)
	}
}

func strongETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// ifNoneMatchMatches applies the RFC 7232 weak comparison of an If-None-Match
// header value against the current validator.
func ifNoneMatchMatches(header, etag string) bool {
	header = strings.TrimSpace(header)
	if header == "" {
		return false
	}
	if header == "*" {
		return true
	}
	current := strings.TrimPrefix(etag, "W/")
	for _, raw := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(raw), "W/") == current {
			return true
		}
	}
	return false
}
