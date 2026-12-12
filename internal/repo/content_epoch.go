package repo

import "sync/atomic"

// contentEpoch is the process-global generation counter for the subscription
// body cache. The cache is in-memory, so a restart resets both together; no
// persistence is needed.
var contentEpoch atomic.Uint64

// BumpContentEpoch invalidates every cached subscription body: cache keys
// embed the epoch, so old entries can never match again and are reclaimed by
// TTL eviction. Call it only after committed mutations that can change a
// rendered subscription body — never from traffic, session, device, visit, or
// heartbeat ingest paths, which must leave the cache effective.
func BumpContentEpoch() { contentEpoch.Add(1) }

// ContentEpoch reports the current generation for cache key construction.
func ContentEpoch() uint64 { return contentEpoch.Load() }
