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

// restoreEpoch counts committed database restores. A retention sweep resolves
// its delete boundary from the data it can see, then deletes in batches that
// each take the maintenance read lock again; a restore can complete in
// between and replace the tables with unrelated rows. Sampling this epoch
// alongside the boundary and re-checking it under every batch's read lock
// stops a sweep from applying a stale boundary to restored data.
var restoreEpoch atomic.Uint64

// BumpRestoreEpoch marks that a restore replaced the business tables. Call it
// while still holding the maintenance write lock.
func BumpRestoreEpoch() { restoreEpoch.Add(1) }

// RestoreEpoch reports the current restore generation.
func RestoreEpoch() uint64 { return restoreEpoch.Load() }
