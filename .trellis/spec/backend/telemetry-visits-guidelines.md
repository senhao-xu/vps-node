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

## Scenario: Read-time service labels for IP destinations

### 1. Scope / Trigger
- Trigger: any change to visit destination labeling (`service` /
  `service_key`), the `service` query filter, `/api/visits/top` merging, or
  the `internal/ipsvc` package.

### 2. Signatures
- `internal/ipsvc`: `Service{Key, Name}`; `MustNew() *Catalog`;
  `(*Catalog).Lookup(host string) (Service, bool)`; `Get(key string)
  (Service, bool)`; `Services() []Service` (sorted by key). Data comes from
  `//go:embed data/*.txt`; the package does no IO and uses stdlib only.
- `internal/web/visit_services.go`: `labeledVisits([]repo.VisitRecord)
  []visitDTO`; `(*Handler).applyVisitService(ctx, f repo.VisitFilter, key
  string) (repo.VisitFilter, error)`; `mergeTopHosts([]repo.TopHost, limit
  int, metric repo.VisitTopMetric) []topHostDTO`; constants
  `serviceHostPrefix = "service:"` and `topMergeFetchLimit = 200`.
  `visitFilterFromQuery` returns `(repo.VisitFilter, string, error)` where the
  string is the `service` key.
- `internal/repo`: `VisitFilter.Hosts []string` and
  `ListDistinctVisitHosts(ctx, f VisitFilter) ([]string, error)`.
- DTOs: visit rows gain `service`, `service_key` (both `omitempty`); top rows
  gain `service`, `service_key`, `hosts` (all `omitempty`).
- Query: `service=<service_key>` on `GET /api/visits`,
  `GET /api/users/:id/visits`, `GET /api/servers/:id/visits`.

### 3. Contracts
- Labels are computed on every read and never stored. The panel is
  baseline-only (see `database-guidelines.md`), so a stored column would cost
  every deployment a dump/restore and still need a backfill; computing on read
  labels historical rows the moment the panel upgrades and re-labels them when
  the range table changes.
- Catalog layout: file name is the key; line 1 is
  `# Source: <url> (fetched YYYY-MM-DD)`; one CIDR per line; `#` and blank
  lines are ignored. Display names live in `displayNames` and a unit test
  keeps the map and the files one-to-one. Adding a service means adding both.
- Refresh: `bash internal/ipsvc/refresh.sh` rewrites every fetched file. It
  writes nothing unless every download succeeded, matched the expected format
  and is non-empty. `private.txt` is hand-written and never touched.
- Matching: longest prefix wins per address family (the catalog indexes
  masked prefixes by bit length). The address is `Unmap()`-ed, so IPv4-mapped
  input and `::ffff:a.b.c.d/n` data rows resolve as IPv4. Anything
  `netip.ParseAddr` rejects (domains, zones, empty) is a miss. The same masked
  prefix declared by two services makes `MustNew` panic; build-time data, so a
  unit test is the real guard.
- Current keys and names: `telegram` (Telegram, official
  `core.telegram.org/resources/cidr.txt`), `google` (Google), `netflix`
  (Netflix), `facebook` (Meta (Facebook)), `twitter` (X (Twitter)),
  `cloudflare` (Cloudflare CDN), `private` (内网). The five MetaCubeX lists are
  plain-text mirrors of the rule-set sources in `internal/singbox/routing.go`.
  A CDN or cloud range names the network operator, never a website.
- `VisitFilter.Hosts`: `nil` adds no condition; a non-nil empty slice emits
  `1 = 0`; a non-empty slice emits `vr.dest_host IN (?, ...)`. The nil/empty
  distinction is what makes "no record of this service in scope" an empty page
  instead of an unfiltered list.
- `applyVisitService` copies the filter, clears `Host` and `Hosts`, keeps
  every other scope condition (user, server, node, `client_ip`, `from`/`to`),
  asks `ListDistinctVisitHosts` (a `SELECT DISTINCT dest_host` over
  `visit_records`), classifies each host in Go and fills `Hosts` with the
  matches. `host` and `service` are ANDed by the SQL.
- `/api/visits/top` always fetches `topMergeFetchLimit` rows (the repository
  cap), folds rows whose `dest_host` resolves to the same service into one row
  and truncates to `limit`. A merged row has `dest_host = "service:<key>"`,
  `service`, `service_key`, and `hosts` in rank order; `hits`, `upload`,
  `download`, `total` are sums. Plain rows are unchanged. Order is metric
  descending, then `dest_host` ascending, so merged and plain rows compete on
  the same rule.
- The merge is approximate by contract: it only sees the top 200 aggregated
  rows. Do not describe it as exact.
- Cost ceiling (accepted): a `service` request runs one `DISTINCT` scan sized
  to the scope and re-binds every matching IP. SQLite allows 32766 bound
  parameters per statement; a service with more distinct in-scope IPs than
  that fails the query. Drill-down is user-triggered, not polled, so there is
  no cache in front of it.

### 4. Validation & Error Matrix
- `service` is not a catalog key -> `400 invalid_request` on the three list
  endpoints and on `/api/visits/top` (same helper as `metric`, not `422`).
- `service` names a key but the scope holds no record of it -> `200` with
  `items: []`, `total: 0`.
- `/api/visits/top` with a known `service` key -> no effect on the ranking.
- Malformed or conflicting embedded data -> `MustNew` panics at first use;
  `catalog_test.go` must fail first.

### 5. Good/Base/Bad Cases
- Good: `dest_host` `149.154.167.51` -> `service: "Telegram"` on all three
  list endpoints; `service=telegram` returns only Telegram ranges even when
  combined with `user_id` and `from`/`to`.
- Base: a domain or an unlisted IP carries neither field and keeps one row in
  the ranking.
- Bad: writing `service` into `visit_records` at ingest time; calling
  `ipsvc` from `internal/repo` (the repository must stay label-agnostic — it
  only knows `Hosts`); replacing a record's `dest_host` with the service name
  (the API would lose the IP).
- Known data caveat: `google.txt` contains `172.68.158.0/24`, which sits
  inside Cloudflare's `172.64.0.0/13`. Longest prefix labels those 256
  addresses as Google. It is the only cross-service nesting in the table and
  is left as-is so `refresh.sh` stays a faithful mirror of upstream.

### 6. Tests Required
- `internal/ipsvc/catalog_test.go`: embedded catalog loads and `Services()`
  matches `displayNames`; every prefix's first and last address resolves to
  its service (no hard-coded third-party IPs except Telegram's official
  ranges); private ranges; misses for domains, look-alike hostnames and
  documentation ranges; longest-prefix and duplicate-declaration behaviour on
  inline data.
- `internal/repo/visits_test.go`: `Hosts` nil / empty / non-empty and
  `ListDistinctVisitHosts` scope handling.
- `internal/web/visits_test.go`: labels on all three endpoints (IPv4 and
  IPv6), `service` combined with `user_id`, `server_id`, `node_id`, `host`,
  `from`/`to`, unknown key -> 400, empty page, top merging under both metrics,
  tie-break, `limit` truncation.
- `web/tests/regressions.test.mjs`: drill-down by service for `VisitsPage`
  and `user/UserVisits`, `TopHostsRank` service rows, and source-level
  assertions that the three visit tables use `VisitTargetCell`.

### 7. Wrong vs Correct
#### Wrong
```go
// repo must not know about services, and labels must not be persisted
func (r *Repo) ListVisits(ctx context.Context, f VisitFilter, cat *ipsvc.Catalog) ([]VisitRecord, int64, error)
```
#### Correct
```go
// web computes labels on read; repo only receives an IN-list
filter, err := h.applyVisitService(ctx, filter, service) // fills filter.Hosts
visits, total, err := h.repo.ListVisits(ctx, filter)
writePage(w, labeledVisits(visits), total, page)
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

The visit **target** cell is shared: `web/src/components/VisitTargetCell.vue`
renders `host:port` (bracketed IPv6, port omitted when `<= 0`) and, when the
row carries `service`, a service badge on a second line. The three visit
tables (`VisitsPage`, `user/UserVisits`, `server-detail/ServerDetailActivity`)
must use it instead of formatting `dest_host` locally — a local `formatTarget`
copy was removed when the component landed.
