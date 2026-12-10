# Database Guidelines

> SQLite access, migrations, and the two cross-cutting invariants (revision bump, batch idempotency).

---

## Scenario: Any table or query change

### 1. Scope / Trigger
- Trigger: any schema/migration change, new repo query, or new write path.

### 2. Signatures
- Open: `internal/db` — WAL mode, `busy_timeout=5000`, `foreign_keys=ON`, `IsUniqueViolation(err)` helper.
- Migrations: embedded `internal/db/migrations/*.sql`, sequential runner, `schema_migrations` table, per-migration tx, apply-twice = no-op (tested).
- Tx helper: `internal/repo` `Tx(ctx, ...)`; repos accept `DBTX` (db or tx) so handlers compose atomically.

### 3. Contracts (schema conventions)
- INTEGER unix-second timestamps everywhere; byte counters as INTEGER.
- Ownership FKs: `nodes.server_id`, `agents.server_id` UNIQUE (Server 1:1 Agent), `user_nodes(user_id,node_id)` PK.
- `agents.key_hash` UNIQUE (agent key auth lookup) + `agents.key_enc` BLOB (AES-256-GCM via `app_key`, for reveal). The former `agents.token_hash` and `servers.register_token_hash`/`register_token_expires_at` were dropped in migration `0005_stateless_agent.sql`; legacy rows survive with `key_enc` NULL and must be reset via the agent-key endpoint.
- `traffic_records` intentionally has NO FKs to users/nodes/servers — history survives parent deletion until retention cleanup. `online_devices` (current state, not history) cascades on user/node/server deletion.
- Idempotency markers: `traffic_batches` / `device_batches` PK `(agent_id, seq)`.
- `server_revisions`: per-server monotonic counter, the ONLY config-change signal for agents.

### 4. Validation & Error Matrix
- Unique violation → `409 conflict` (port/name within server, token rotation).
- FK/ownership violation → `404 not_found` or `422` per contract; never 500.
- Batch `(agent_id, seq)` already present → return prior result, NO double counting (same tx as totals).

### 5. Good/Base/Bad Cases
- Good: mutation + revision bump + batch marker in ONE tx; crash leaves either all or nothing.
- Base: read paths compute aggregates from `traffic_records` (no denormalized totals except `users.u`/`users.d`).
- Bad: writing `users.u`/`users.d` outside the tx that inserts the batch marker → double counting on retry. Forbidden.

### 6. Tests Required
- Migration idempotency (`db_test.go`), unique/FK enforcement, batch duplicate-once (`janitor`/`web` tests), revision monotonic bump per mutation type.

### 7. Wrong vs Correct
#### Wrong
```go
repo.InsertTrafficRecords(ctx, records)   // separate tx from users.u/d + batch marker
repo.AddUserUsedBytes(ctx, userID, u, d)
repo.RecordTrafficBatch(ctx, agentID, seq)
```

#### Correct
```go
// ONE tx: traffic_records (scaled by nodes.rate) + users.u/d + traffic_batches marker
repo.IngestTrafficBatch(ctx, agentID, seq, records)
```

`IngestTrafficBatch` / `IngestDeviceBatch` are the only production writers for these paths; they scale each record by the owning node's `rate`, accumulate `users.u`/`users.d`, upsert/prune `online_devices`, refresh `online_count`, and insert the batch marker in the same transaction. `InsertTrafficRecords` / `AddUserUsedBytes` / `RecordTrafficBatch` exist for test fixtures only — never call them from handlers.

---

## Retention & Caps

- `internal/janitor` deletes: `traffic_records` (aggregate retention days), `online_devices` stale for >24h, expired `admin_sessions`, and old `traffic_batches`/`device_batches` markers — bounded 500-row batches per loop. Deleting devices recomputes each affected user's `online_count` in the same tx.
- Storage cap: `retention.max_traffic_records` (default 5,000,000; `0` = off) deletes oldest-beyond-cap. `online_devices` is bounded by the stale-device sweep, not a row cap.

---

## Convention: Aggregate queries over traffic_records

- Per-user / per-(user,node) rollups live in `internal/repo/stats.go`: `SumTrafficByUser`, `SumTrafficByUserNode` (JOINs `nodes` + `servers` for display names). Both reuse the shared `TrafficFilter` via `trafficWherePrefixed(f, prefix)` — the prefixed variant exists because JOINed queries make bare `server_id` / `created_at` ambiguous; pass `""` to get the original behavior.
- Dashboard "total" semantics: user-level total = `users.used_bytes` (matches the user list; resets with traffic reset), while per-node splits always come from retained `traffic_records` (bounded by `retention.aggregate_days`, unaffected by resets). The two sums may legitimately differ; state this in the API contract when adding such endpoints.
- Dashboard "today" boundary is `time.Now().UTC().Truncate(24 * time.Hour)` — reuse this exact expression so all dashboard figures share one timezone basis.

---

## Gotcha: SQLite table rebuild inside tx-based migrations

> **Warning**: the migration runner wraps each file in a transaction and the DSN sets `foreign_keys(1)`. Inside that transaction `PRAGMA foreign_keys=off` and `PRAGMA legacy_alter_table` are **no-ops**, so a plain create-copy-drop-rename on a parent table cascade-wipes or dangles its children.

- To change a parent table (e.g. `users` in 0004): back up child rows → drop children → rebuild parent → recreate children byte-equivalent (columns, PK, CASCADE FKs, UNIQUE constraints, ALL indexes) → reinsert children → all in the same migration tx.
- Always add a migration test asserting: dependent rows survive, `PRAGMA foreign_key_check` is clean, cascade semantics still work post-migration, and recreated indexes exist (`sqlite_master` check).
- Never rely on column order (`SELECT *` / bare `INSERT INTO t VALUES`) — rebuilds may reorder columns.

---

## Gotcha: Adding a column to `users`

> **Warning**: `scanUser` is shared by every user read, but two hot-path queries spell the column list out by hand.

- `scanUser` must receive exactly the columns of `userSelect`, in order. `ListEligibleUsersByServer` (`internal/repo/users.go`) and `ResolveSubscription` (`internal/repo/subscriptions.go`) carry their own hand-written `SELECT u.id, ...` lists — a new `users` column has to be added to all three, or the read fails at scan time (`expected N destination arguments`); `ResolveSubscription`'s failure surfaces as a misleading `404 subscription not found`.
- `grep -rn "scanUser(" internal/repo` is the checklist. Do not add a fourth hand-written list — build on `userSelect`.
- `TestIdentityAndAccountingMigrationPreservesPopulatedDatabase` snapshots only the columns created by migrations `< 16` (it runs before the later migrations apply): never add newer columns to its `tables` map. Cover new columns in a dedicated `migration_<feature>_test.go` that applies migrations `< N`, seeds a row, then calls `Migrate`.

---

## Gotcha: Authorization writes are dimension-specific

> **Warning**: `user_nodes` has TWO full-set mutation semantics. Picking the wrong loop breaks data.

- `SetUserNodesAndBump(userID, nodeIDs)` is **user-dimension** full overwrite: it deletes ALL rows of that user. Never loop it to edit one node's users — that wipes every other node authorization of each user.
- `SetNodeUsersAndBump(nodeID, userIDs)` is **node-dimension** diff update: computes added/removed vs current rows, writes only the delta, bumps the owning server's revision only when something changed.
- Both bump `server_revisions` inside the same tx as the writes (agents poll revision; revocation must be atomic with the delete).
- Disabled nodes/users MAY be authorized (pre-provisioning is legal); the read paths (`ListSubscriptionNodes`, `ListEligibleUsersByServer`) already filter them. `validateNodeIDs` (user-side PUT) additionally requires node active — that strictness is user-side only, do not copy it to node-side handlers.
- Permission groups (`permission_groups`, `group_nodes`, `group_custom_nodes`, `user_groups`; migration `0022_user_groups.sql`) follow the same split:
  - Runtime read paths (agent config, eligibility, subscriptions, telemetry, expiry check, counts) MUST query `effectiveUserNodesSQL` / `effectiveUserCustomNodesSQL` (`direct UNION group`) rather than raw `user_nodes` / `user_custom_nodes`. Keep them as Go subquery constants (not SQL `VIEW`s) so future SQLite table-rebuild migrations cannot fail on dependent views.
  - Admin edit paths (`GET/PUT /api/users/:id/nodes`, `/api/nodes/:id/users`, `/api/users/:id/custom-nodes`) read/write ONLY the direct layer and expose inherited grants separately (`group_node_ids`, `group_user_ids`, `group_custom_node_ids`).
  - `SetGroupUsersAndBump` is group-dimension diff update; `SetUserGroupsAndBump` is user-dimension full overwrite; `UpdateGroupAndBump` / `DeleteGroupAndBump` bump affected servers whenever the group has members.
  - Custom-node entry whitelists (`user_custom_node_entries` / `group_custom_node_entries`) are per-source "missing rows = all entries". `ListEffectiveCustomNodeEntryKeysByUser` applies the group scope to any group-granted source: restricting groups union their whitelists (that union wins over the direct whitelist of the same source), and any granting group without whitelist rows makes the source fully allowed (unrestricted wins over restricting ones); direct-only sources keep their direct whitelist.

## Convention: Server observed_ip resolution order

`observed_ip` / `observed_ipv6` (display-only) are resolved per heartbeat — see `observedIP(r, reported)` / `observedIPv6(reported)` in `internal/web/web.go`:

1. Agent-reported `public_ip` / `public_ipv6` heartbeat fields (self-detected via `agentruntime.PublicIPProvider`: dual-stack probes, v4 default `https://api.ipify.org`, v6 default `https://api6.ipify.org`, 30min cache, static `public_ip`/`public_ipv6` + `AGENT_*` overrides). Adopted only when they parse as public IPs of the correct family; v6 rejects v4/v4-mapped answers. Invalid/private values are **silently ignored** (never 422 — cosmetic fields must not fail the heartbeat).
2. `observed_ipv6` distinguishes "no IPv6" from "unknown" — `observedIPv6Update` in `internal/web/web.go`; `RecordHeartbeat` takes a `*string` and `nil` keeps the column (`COALESCE`). The agent first checks locally for a route to a global IPv6 address (UDP connect, no packet sent): **no route is a definitive "no IPv6"** — empty `public_ipv6` without the flag clears the column and drops the agent's cached address. **Route but probe failed is inconclusive** — `public_ipv6_probe_failed: true` and the column is left untouched, never cleared and never read as "no IPv6". A valid reported address always wins. Agents that do not send the flag behave as before (empty = clear). Do not simplify this to keep-last-on-empty (a host that permanently loses IPv6 must go back to empty) nor to clear-on-empty (a transient probe failure must not wipe a known address).
3. Connection-derived `observedClientIP` (v4 only): forwarding headers (`X-Forwarded-For` first hop, then `X-Real-IP`) trusted ONLY when the direct peer is private/loopback (a local reverse proxy); private results are dropped to `""` so docker-internal addresses never reach the UI.
4. Raw peer address when it is public (v4 only).

`observed_*` never overwrite the admin-managed `servers.ip` / `servers.ipv6` inventory fields; the UI displays `manual || observed`. Do not reuse this pipeline for `clientIP` — the login rate limiter buckets on the RAW peer address and must keep that semantics.

On-demand refresh (the server detail "刷新" button) re-runs step 1 without waiting for the agent's 30-minute probe cache:

- `POST /api/servers/:id/public-ip/refresh` (`internal/web/server_public_ip.go`) records a request in panel memory (`publicIPRefreshTracker`); a second request for the same server is `409 conflict` until the first is delivered. Nothing is persisted — no table, no migration — and a panel restart drops it.
- The next heartbeat response of that server carries `refresh_public_ip: true` exactly once: `deliver` runs after every heartbeat read succeeded and right before the response is written, so a failed heartbeat never consumes the request. An offline agent therefore picks it up on its first heartbeat after reconnecting.
- The agent (`agentruntime.Loop.heartbeatPass`) takes the command, calls `PublicIPProvider.Invalidate()` — it only expires the cache/backoff timestamps and keeps the last confirmed addresses — re-probes both families and sends an immediate heartbeat flagged `public_ip_refreshed: true`. A failed re-probe still reports the last confirmed addresses (v6 with `public_ipv6_probe_failed: true`); a report the panel did not accept stays pending until a heartbeat succeeds.
- The panel records the time of a `public_ip_refreshed` heartbeat as `public_ip_refreshed_at` (RFC3339Nano UTC, in memory, `null` after restart) on the server **detail** DTO only; the UI polls the detail until that value moves.
- Forced probes are rate-limited on the agent to one start per `publicIPRefreshMinInterval` (5s). A panel that commands on every response therefore degrades to at most one probe per heartbeat period (or back-to-back probes when a single probe outlasts the window), never a tight heartbeat–probe loop; a command arriving inside the window is kept, not dropped, and the next regular heartbeat takes it.
- The result still lands only through the heartbeat pipeline above: manual `servers.ip / ipv6` and `server_revision` are never touched (bumping the revision would restart the kernel for a display-only value).

---

## Convention: Agent batch sequence is panel-owned (stateless agent)

The agent persists **no** local state (`state_path` was removed). Batch sequence numbers are agent-memory only; the panel is the single source of truth.

- Resume point = `COALESCE(MAX(seq), 0)` of the agent's `traffic_batches` / `device_batches` / `visit_batches` rows (PK `(agent_id, seq)` makes this an index lookup). `handleAgentHeartbeat` returns `traffic_seq` / `device_seq` / `visit_seq`; the agent adopts `local = max(local, resume)` on every heartbeat.
- Because the agent restarts at 0 and clamps up to the panel max, it can never re-issue a `seq` the panel already stored, so `(agent_id, seq)` dedup stays correct across restarts. An in-flight batch (local already ahead of the panel max) is protected by the `max`, so a retry reuses the same `seq` and is deduplicated.
- Do NOT add per-agent seq columns; derive on read. The janitor deletes oldest markers first, so `MAX(seq)` only ever moves forward.
- `AppliedRevision` is intentionally not persisted nor tracked server-side: the agent `forceApply`s the full config on every start.
