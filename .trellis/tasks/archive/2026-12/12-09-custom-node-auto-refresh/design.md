# Technical Design: 自定义节点订阅支持定时自动更新

## 1. Architecture & Data Flow

```
Admin UI (CustomNodeFormDialog / CustomNodesPage)
  │  POST/PUT /api/custom-nodes { auto_refresh_enabled, auto_refresh_interval_minutes }
  ▼
internal/web/custom_nodes.go  ──►  internal/repo/custom_nodes.go  ──►  SQLite custom_nodes
                                              ▲                               │
                                              │ ListAutoRefreshCustomNodes()  │
cmd/panel/main.go                             │ UpdateCustomNodeCache()       │
  └─ go janitor.NewCustomNodeRefresher(...).Run(ctx)                          │
        ├─ every 1m tick -> RefreshDue(ctx)                                   │
        ├─ decrypt content_enc (internal/secrets)                             │
        ├─ FetchSubscriptionWithMeta (internal/subscription)                  │
        ├─ on error: keep stale cache/fetched_at + in-memory backoff          │
        └─ on success: UpdateCustomNodeCache + bump chained servers if diff   │
                                                                              │
internal/web/subscriptions.go (fetchCustomNodeContent) ◄──────────────────────┘
  └─ ttl = auto_refresh_enabled ? interval : subscription.CacheTTL (5m)
```

## 2. Database Migration

`internal/db/migrations/0021_custom_nodes_auto_refresh.sql`:

```sql
ALTER TABLE custom_nodes ADD COLUMN auto_refresh_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE custom_nodes ADD COLUMN auto_refresh_interval_minutes INTEGER NOT NULL DEFAULT 360;
```

- Purely additive, transaction-safe under `foreign_keys=ON`.
- Existing rows safely default to disabled (`0`) with a valid default interval (`360` minutes = 6 hours).

## 3. Backend Package Changes

### 3.1 `internal/repo/custom_nodes.go`

- Add constants:
  - `MinCustomNodeAutoRefreshMinutes = 5`
  - `MaxCustomNodeAutoRefreshMinutes = 43200` (30 days)
  - `DefaultCustomNodeAutoRefreshMinutes = 360` (6 hours)
- Extend `CustomNode` and `NewCustomNode`:
  - `AutoRefreshEnabled bool`
  - `AutoRefreshIntervalMinutes int`
- Update `customNodeSelect`, `ListActiveCustomNodesByUser`, `scanCustomNode`, `CreateCustomNode`, `UpdateCustomNode` to read/write both columns.
  - Note: in `CreateCustomNode`, if `n.AutoRefreshIntervalMinutes <= 0`, normalize to `DefaultCustomNodeAutoRefreshMinutes`.
  - In `UpdateCustomNode`, changing `autoRefreshEnabled` or `autoRefreshIntervalMinutes` MUST NOT set `invalidateCache`.
- Add `ListAutoRefreshCustomNodes(ctx context.Context) ([]CustomNode, error)`:
  - Queries `WHERE source_type = 'subscription' AND status = 'active' AND auto_refresh_enabled = 1 ORDER BY id`.

### 3.2 `internal/janitor/custom_refresh.go` (new)

- `type CustomNodeRefresher struct`:
  - `repo *repo.Repo`
  - `appKey []byte`
  - `tickInterval time.Duration` (default `1 * time.Minute`)
  - `logger *slog.Logger`
  - `now func() time.Time` (injectable for tests)
  - `fetch func(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (subscription.FetchResult, error)` (defaults to `subscription.FetchSubscriptionWithMeta`)
  - `lastAttempt map[int64]refreshAttempt` (`type refreshAttempt struct { at time.Time; updatedAt time.Time }`)
- `Run(ctx context.Context)`:
  - `time.NewTicker(r.tickInterval)` loop exiting cleanly on `ctx.Done()`, calling `r.RefreshDue(ctx)`.
- `RefreshDue(ctx context.Context) error`:
  1. Load active auto-refresh subscription nodes via `r.repo.ListAutoRefreshCustomNodes(ctx)`.
  2. Prune `r.lastAttempt` entries whose ID is no longer in the returned list.
  3. For each node `cn`:
     - Respect `ctx.Err()` before starting each fetch.
     - Compute `interval := time.Duration(max(cn.AutoRefreshIntervalMinutes, repo.MinCustomNodeAutoRefreshMinutes)) * time.Minute`.
     - Check due: `!cn.FetchedAt.IsZero() && now.Sub(cn.FetchedAt) < interval` → skip.
     - Check failure backoff: if `prev, ok := r.lastAttempt[cn.ID]; ok && prev.updatedAt.Equal(cn.UpdatedAt) && now.Sub(prev.at) < interval` → skip.
     - Decrypt `cn.ContentEnc`; on error record `lastAttempt`, log warn, continue.
     - Call `r.fetch(ctx, strings.TrimSpace(string(upstream)), cn.UserAgent, cn.InsecureSkipVerify)`.
     - On error: record `r.lastAttempt[cn.ID] = refreshAttempt{at: now, updatedAt: cn.UpdatedAt}`, log warn, keep old cache/userinfo/`fetched_at` untouched, continue.
     - On success: format `userinfo`, call `r.repo.UpdateCustomNodeCache(ctx, cn.ID, fetched.Content, userinfo, now.Unix())`, `delete(r.lastAttempt, cn.ID)`.
     - If `fetched.Content != cn.CachedContent`: list chained server IDs via `r.repo.ListServersChainingCustomNode(ctx, cn.ID)` and call `r.repo.BumpServerRevision(ctx, serverID)` for each.
     - Log info with `custom_node_id` and `changed` (never URL or payload).
- Wire into `cmd/panel/main.go`:
  ```go
  refresher := janitor.NewCustomNodeRefresher(store, cfg.AppKey(), time.Minute, logger)
  go refresher.Run(ctx)
  ```

### 3.3 `internal/web/custom_nodes.go` & `internal/web/subscriptions.go`

- `customNodeDTO`: add `AutoRefreshEnabled bool` (`auto_refresh_enabled`) and `AutoRefreshIntervalMinutes int` (`auto_refresh_interval_minutes`).
- `createCustomNodeRequest`: add `AutoRefreshEnabled bool` and `AutoRefreshIntervalMinutes *int`.
- `customNodeRequest` (update): add `AutoRefreshEnabled *bool` and `AutoRefreshIntervalMinutes *int`.
- Validation helper `validateAutoRefreshInterval(minutes int) error`:
  - Rejects `< repo.MinCustomNodeAutoRefreshMinutes || > repo.MaxCustomNodeAutoRefreshMinutes` with `422 validation`.
- `links` sources: always force `autoRefreshEnabled = false`, `autoRefreshIntervalMinutes = repo.DefaultCustomNodeAutoRefreshMinutes` (ignore request fields, matching `user_agent` / `insecure_skip_verify`).
- `subscriptions.go` `fetchCustomNodeContent`:
  ```go
  ttl := subscription.CacheTTL
  if cn.AutoRefreshEnabled && cn.AutoRefreshIntervalMinutes >= repo.MinCustomNodeAutoRefreshMinutes {
      ttl = time.Duration(cn.AutoRefreshIntervalMinutes) * time.Minute
  }
  if cn.CachedContent != "" && time.Since(cn.FetchedAt) < ttl {
      return cn.CachedContent
  }
  ```

## 4. Frontend Changes (`web/src/`)

- `web/src/api/types.ts`: add `auto_refresh_enabled` and `auto_refresh_interval_minutes` to `CustomNode`, `CreateCustomNodeInput`, `UpdateCustomNodeInput`.
- `web/src/utils/customNodeAutoRefresh.ts` (new):
  - `MIN_AUTO_REFRESH_MINUTES = 5`, `MAX_AUTO_REFRESH_MINUTES = 43200`, `DEFAULT_AUTO_REFRESH_MINUTES = 360`.
  - `AUTO_REFRESH_PRESETS`: `30` (30 分钟), `60` (1 小时), `360` (6 小时), `720` (12 小时), `1440` (24 小时).
  - `CUSTOM_AUTO_REFRESH_CHOICE = '__custom__'`.
  - `isAutoRefreshPreset(minutes: number): boolean`.
  - `formatAutoRefreshInterval(minutes: number): string` (e.g., `30 分钟`, `1 小时`, `6 小时`, `24 小时` / `7 天`, `90 分钟`).
- `web/src/components/CustomNodeFormDialog.vue`:
  - For `sourceType === 'subscription'`:
    - Add `定时自动更新` toggle row (`ToggleSwitch`).
    - When enabled, show `更新周期` field with `AppSelect` (presets + `自定义…`); when `自定义…` selected, show `<input type="number" min="1">` + `SegmentedControl` (`分钟` / `小时`) and range hint (`5 分钟 ～ 30 天`).
    - Pre-fill cleanly on edit (matching preset or decomposing into hours if `% 60 === 0` else minutes).
    - Submit `auto_refresh_enabled` and `auto_refresh_interval_minutes` alongside `user_agent` and `insecure_skip_verify`.
- `web/src/pages/CustomNodesPage.vue`:
  - In `.cn-meta-row`: when `item.source_type === 'subscription' && item.auto_refresh_enabled`, render a chip `自动更新 · 每 {{ formatAutoRefreshInterval(item.auto_refresh_interval_minutes) }}`.

## 5. Trade-offs & Edge Cases

- **Content-diff revision bump**: Background refresh only bumps chained servers' `revision` when `fetched.Content != cn.CachedContent`, avoiding hourly sing-box reloads when only traffic counters changed. Manual `POST /refresh` retains its existing explicit bump behavior.
- **In-memory failure backoff**: Keeps `fetched_at` truthful in SQLite (showing last successful cache time), avoids DB schema bloat, and automatically resets on node edits (`updated_at` change) or panel restart.
- **Backward compatibility & rollback**: Purely additive migration `0021` + additive DTO fields. Existing subscriptions remain disabled with 5-minute lazy fetch unless opted in.
