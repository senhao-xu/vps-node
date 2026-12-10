# Telemetry & Visit Guidelines

> Agent-reported telemetry (traffic / devices / visits), the embedded-sing-box
> kernel tracking lifecycle, and the visit traffic contract.

---

## Scenario: Visit records carry per-connection traffic (migration 0024)

### 1. Scope / Trigger
- Trigger: any change to visit generation, the agent visits report payload,
  `visit_records` / `visit_daily_domains` schema, or `/api/visits/top`.

### 2. Signatures
- Kernel: `ConnTracker.release(e)` → `recordVisit(e)` — visits are generated at
  **connection close** (NOT at open), carrying final counters:
  `Visit{UserID, NodeID, DestHost, DestPort, Network, ClientIP, At, Upload, Download}`.
  `destHost/destPort/network` are captured once in `entry()` (close time has no metadata).
- Agent report: `POST /api/agent/visits` records gain `upload` / `download`
  (int64 bytes, `>= 0` validated, else `422 invalid_request`).
- Repo: `IngestVisitBatch` writes `visit_records` rows AND accumulates
  `visit_daily_domains` (`upload = upload + excluded.upload`,
  `download = download + excluded.download`) in the SAME tx as the
  `visit_batches (agent_id, seq)` marker — replay-safe by construction.
- Admin: `GET /api/visits/top?metric=hits|traffic` (`hits` default; invalid →
  `400 invalid_request`). Response always includes `upload`/`download`/`total`
  (`total = upload + download`); `metric` only changes the ordering
  (`SUM(hits)` vs `SUM(upload + download)`).

### 3. Contracts
- Byte semantics: per-connection totals counted by `trackedConn` /
  `trackedPacketConn` wrappers; a visit's bytes are the connection's lifetime
  totals at close. Legacy rows (pre-0024) legitimately carry 0.
- Timestamp semantics: `created_at` = connection **close** time (was: open time).
  Aggregation day = UTC day of close time.
- Dedup: bytes ride the existing `visit_batches` idempotency; a replayed batch
  must NOT double-count bytes (same tx as the marker).
- Collection switch: `collection.visits` gates the whole visit+traffic stream
  (disabled → agent told `accepted:false`, no retry).
- Retention: `visit_records` → `retention.visit_days` (default `30`);
  `visit_daily_domains` → `retention.visit_aggregate_days` (default `90`)
  (existing janitor sweeps, no new cleanup path). Each default is hardcoded
  in two places that must change together: `settingsFromMap`
  (`internal/web/web.go`, what `GET /api/settings` returns) and `Sweep`
  (`internal/janitor/janitor.go`, the fallback the sweeper applies);
  `web/src/pages/SettingsPage.vue` mirrors them as the form default. An
  upgrade never rewrites an already stored value: a deployment that saved
  the settings page while the `retention.visit_days` default was still 7
  keeps that stored 7 until an administrator changes it.

### 4. Validation & Error Matrix
- `upload < 0` or `download < 0` → `422 invalid_request`.
- `metric` not `hits|traffic` → `400 invalid_request`.
- Unknown node / unauthorized (user, node) pair → `422` (unchanged).
- Duplicate `(agent_id, seq)` → prior result returned, no writes.

### 5. Good/Base/Bad Cases
- Good: kernel swap/stop → retired tracker keeps collecting until every
  connection releases; `DrainVisits()` returns every record exactly once.
- Base: short-lived conns produce one visit row each with full byte counts.
- Bad: recording a visit at open and "updating" bytes later — no reliable
  correlation path across batches; forbidden.
- Bad: draining a retired tracker one-shot right after `inst.Close()` —
  loses straggler records (see gotcha below).

### 6. Tests Required
- Kernel: close-time round trip over a real proxy hop; bytes on the drained
  Visit + second drain empty; swap preserves an open connection's eventual
  record; Stop preserves buffered records (`runtime_visit_tail_test.go`).
- Panel: same-key daily byte accumulation; same-seq replay no double-count;
  negative bytes → 422; `collection.visits=false` stores nothing
  (`web/agent_test.go`).
- Admin: `metric=traffic` ordering + fields; default hits unchanged
  (`web/visits_test.go`).
- Migration: columns usable, UPSERT accumulation, legacy 0 defaults,
  idempotent re-run (`db/migration_visit_traffic_test.go`).

### 7. Wrong vs Correct
#### Wrong
```go
// entry(): record visit when the connection opens (no bytes exist yet)
t.recordVisit(metadata, userID, nodeID, ip)
```
#### Correct
```go
// release(): record once at close with the connection's final counters
func (t *ConnTracker) release(e *connEntry) {
    t.recordVisit(e) // Upload: e.upload.Load(), Download: e.download.Load()
    t.mu.Lock()
    delete(t.live, e.id)
    t.mu.Unlock()
}
```

---

## Gotcha: sing-box closes tracked connections asynchronously

> **Warning**: `box.Box.Close()` (used by `Runtime.Start` swaps and `Stop`)
> batch-closes only the *remote* side of connections; the inbound
> `trackedConn.Close` → `release()` → `recordVisit()` fires **asynchronously**
> from relay goroutines. A one-shot "drain old tracker's buffer into a tail
> slice right after `stopLocked()`" LOSES records still winding down.

Instead, `Runtime` **retires** the old tracker into `pendingTrackers`:
- `DrainVisits()` drains retired + active trackers; a retired tracker is kept
  until `hasLive()` is false.
- Order matters: observe `hasLive()` **BEFORE** the final drain. `release()`
  buffers the visit before removing the entry from the live set, so an empty
  live set guarantees the subsequent drain captures every straggler exactly
  once. Checking `hasLive()` after draining races: a release landing in the
  drain→check window prunes the tracker with its record undelivered.
- Restore-on-failure path (`Start` failing, falling back to the previous
  config) must **unretire** the previous tracker before reactivating it.
- `Loop.shutdownFlush()` must call `DrainVisits()` **after** `kernel.Stop()`.

---

## Convention: `visit_daily_domains` conflict key omits server_id

The daily aggregate UPSERT keys on `(day, user_id, node_id, dest_host)`;
`server_id` is written on first insert but ignored by `ON CONFLICT`
(pre-existing behavior kept for hits, now also for bytes). Do not "fix" this
in isolation — changing the conflict target is a data-model decision that
affects existing aggregated rows and must come with a migration plan.

---

## Frontend note

Visit traffic display reuses `formatBytes` from `@/utils/format` (0 → `—`,
tooltip shows `↑ up · ↓ down`). The `visitTraffic()` helper currently exists
in 3 Vue files (VisitsPage / UserVisits / ServerDetailPage); if it spreads
further, promote it to `utils/format.ts`.
