# Codebase facts: 自动流量重置调研

Research date: 2026-12-10. All paths relative to repo root.

## 1. Current user traffic model

- `users` table (`internal/db/migrations/0001_init.sql`): `u`, `d`, `transfer_enable`,
  `status` (`active|disabled|expired`), `started_at`, `expires_at`. **No reset fields.**
- Eligibility is **computed at read time**, never stored:
  - Agent config payload: `(transfer_enable = 0 OR (u.u + u.d) < u.transfer_enable)`
    + status/expiry + group authorization (`internal/repo/users.go:189`, `ListEligibleUsersByServer`).
  - Per-record telemetry: `internal/repo/telemetry.go:87` checks `status = 'active'
    AND (expires_at IS NULL OR expires_at > ?) AND transfer_enable > 0 AND u + d < transfer_enable`
    before applying a delta; if the delta **depletes** the user (`u + d >= transfer_enable`),
    the user's server revisions are bumped in the same tx so agents drop the user
    (`internal/repo/telemetry.go:101-115`).
  - Consequence: after a reset zeroes `u`/`d`, **server revisions must be bumped again**
    or agents keep excluding the user until some other config change.
  - Correction (review, 2026-12-10): the agent runtime ignores `u`/`d` (`toUserRefs` keeps
    only ID/DeviceLimit/node refs), so the bump is needed only when the reset brings a
    quota-exhausted user back; every bump reloads sing-box on the agent.
- Lifetime detail history lives in `traffic_records` (agent batches, purged by retention);
  resetting `u`/`d` must NOT touch `traffic_records` (charts keep history) — same as Xboard.
- Dashboard totals are computed from u+d with the note "受保留策略与流量重置影响，合计以 u+d 为准"
  (`internal/web/dashboard.go:137`) — the comment already anticipates resets.

## 2. Mutation + revision-bump patterns to reuse

- `UpdateUserAndBump(ctx, userID, UserPatch)` (`internal/repo/mutations.go:122`): one tx →
  patch user → if `affectsAgentConfig` (status/transfer_enable/started_at/expires_at/
  device_limit/speed_limit) → `listServerIDsByUserExec` (nodes joined from
  `effectiveUserNodesSQL`, i.e. direct + group authorization) → `bumpRevisionExec` per server.
- Manual-action precedent: `POST /api/users/:id/expire-now` → `handleUserExpireNow`
  (`internal/web/users.go:450`) builds a `UserPatch` and calls `UpdateUserAndBump`.
  A `reset-traffic-now` endpoint should mirror this.
- `expire-now` uses `optInt64`/optional-field patch pattern; user create/update DTOs live in
  `internal/web/users.go:145,301` (`transfer_enable` validation `>= 0`).

## 3. Background worker patterns (two established)

- Janitor: `internal/janitor/janitor.go` — `Sweep` runs every `cfg.Retention.SweepInterval`
  (`internal/config/config.go:30`, default **1h**), drains repo batch deletes, logs a debug
  summary. Wired in `cmd/panel/main.go:113` as a goroutine alongside `CustomNodeRefresher`.
- CustomNodeRefresher: `janitor.NewCustomNodeRefresher(store, key, time.Minute, logger)`
  (`cmd/panel/main.go:116`) — dedicated 1-minute ticker for time-sensitive work.
- Implication: a reset scan with minute precision needs either its own refresher-style
  worker or a janitor pass (which would fire up to 1h late — new-window traffic counted
  against the old quota in the delay).

## 4. Migration mechanics

- Numbered SQL files in `internal/db/migrations/` (next free: `0027_user_traffic_reset.sql`)
  + per-feature `migration_<feature>_test.go` in `internal/db/`.
- **Gotcha**: `internal/db/migration_identity_accounting_test.go` asserts the exact column
  list of every table (`users` at line 39) — adding columns requires updating it.
- Indexes: users currently indexed on `status`, `expires_at`; a `next_reset_at` index is
  needed for the due-scan (`WHERE next_reset_at IS NOT NULL AND next_reset_at <= ?`).

## 5. Cycle-boundary computation precedent

`internal/repo/server_usage.go` `ServerCycleStart` (traffic_reset_day + clamping to the
month's last day) is the existing month-boundary math to reuse for "monthly on day N"
and for month-end clamping (Jan 31 anchor → Feb 28). Timezone: server usage math uses UTC;
the panel is UTC-first (RFC3339 UTC bucket starts, `time.Unix` comparisons).

## 6. Frontend touchpoints

- `web/src/components/UserCreateDialog.vue` — create/edit form (quota, expiry fields live here).
- `web/src/components/user/UserDetailTraffic.vue` — traffic card (u/d/percent display).
- `web/src/api/types.ts` — hand mirror of the contract; user DTO must gain the new fields.
- `UserTrafficStats.vue` has its own bucket select — unaffected.

## 7. Xboard reference (from 09-22-xboard-parity research)

- `v2_plan.reset_traffic_method`: null=follow system, **0=calendar 1st, 1=monthly
  anniversary, 2=never, 3=Jan 1, 4=yearly**; user columns `next_reset_at`, `last_reset_at`,
  `reset_count`; `v2_traffic_reset_logs` table; manual reset is order type 4.
- Job resets `u=d=0` when due and advances `next_reset_at`; billing stays `u+d` vs
  `transfer_enable` (`getRemainingTraffic()`), subscription header reports raw u/d.
- vps-node has no plans → the reset mode belongs on the **user** (per-user column),
  not on a plan entity.

## 8. Risks / edge cases

- Reset must be idempotent and crash-safe: single tx per user
  (`SET u=0, d=0, last_reset_at=?, reset_count=reset_count+1, next_reset_at=?` guarded by
  `next_reset_at <= now`), server revision bumps in the same tx.
- Users who are expired/disabled: reset is harmless (eligibility already false) — decide
  whether to skip them (recommended: skip `status != 'active'` to avoid pointless revision
  bumps; or reset anyway but skip bumps when the user was not eligible before/after).
- Month-end anchor clamping (Jan 31 → Feb 28/29, Aug 31 → Sep 30) must follow
  `ServerCycleStart`'s clamp-to-last-day behavior.
- Timezone choice: UTC vs panel-local for "1st of month 00:00". Current codebase is
  UTC-first (`server_traffic_daily` day boundaries, RFC3339 UTC buckets).
- Agent-side: no changes needed — user list arrives via config sync; the depleted
  eligibility SQL picks up zeroed counters on next sync after revision bump.
- Subscription display needs no change (`subscription-userinfo` reports u/d raw).
