# Implementation Plan: 自定义节点订阅支持定时自动更新

## Ordered Execution Checklist

### Step 1: Database Migration & Test
- [x] Add `internal/db/migrations/0021_custom_nodes_auto_refresh.sql` (`auto_refresh_enabled`, `auto_refresh_interval_minutes`).
- [x] Update `internal/db/db_test.go` migration count (`21`).
- [x] Add `internal/db/migration_custom_node_auto_refresh_test.go` asserting pre-0021 rows default to `0` / `360`, idempotency, and `PRAGMA foreign_key_check`.

### Step 2: Repository Layer (`internal/repo`)
- [x] Update `internal/repo/custom_nodes.go`:
  - Add min/max/default interval constants.
  - Extend `CustomNode`, `NewCustomNode`, `CreateCustomNode`, `UpdateCustomNode`, SELECT/scan paths.
  - Add `ListAutoRefreshCustomNodes`.
- [x] Extend `internal/repo/custom_nodes_test.go` covering defaults, create/update persistence, no cache invalidation when only auto-refresh changes, and `ListAutoRefreshCustomNodes` filtering (subscription + active + enabled only).

### Step 3: Background Refresher (`internal/janitor` & `cmd/panel`)
- [x] Create `internal/janitor/custom_refresh.go` (`CustomNodeRefresher`, `NewCustomNodeRefresher`, `Run`, `RefreshDue` with failure backoff & content-diff revision bump).
- [x] Add `internal/janitor/custom_refresh_test.go` covering: due never-fetched node, due expired node, not-yet-due skip, disabled/disabled-auto-refresh skip, failure keeps stale cache & backs off until interval elapses or `updated_at` changes, content-change bumps chained server revision while identical content does not.
- [x] Wire `janitor.NewCustomNodeRefresher` into `cmd/panel/main.go`.

### Step 4: Web API & Subscription Render TTL (`internal/web`)
- [x] Update `internal/web/custom_nodes.go` DTOs, create/update request structs, validation (`5..43200`), `links` ignore rule, and non-invalidating update semantics.
- [x] Update `internal/web/subscriptions.go` `fetchCustomNodeContent` to use `auto_refresh_interval_minutes` as TTL when `auto_refresh_enabled` is true, and `subscription.CacheTTL` (5m) otherwise.
- [x] Add `internal/web/custom_node_auto_refresh_test.go` covering create/update/list DTOs, validation matrix (`422`), `links` ignore, cache preservation on toggle/interval edit, and render-path TTL alignment (long interval serves cache past 5m when enabled; disabled keeps 5m lazy fetch).

### Step 5: Frontend Form & Card UI (`web/src`)
- [x] Update `web/src/api/types.ts`.
- [x] Create `web/src/utils/customNodeAutoRefresh.ts` (presets, bounds, formatter).
- [x] Update `web/src/components/CustomNodeFormDialog.vue` with `定时自动更新` toggle, preset dropdown, custom minutes/hours input, validation, and edit prefill.
- [x] Update `web/src/pages/CustomNodesPage.vue` to show auto-refresh interval chip on enabled subscription cards.

### Step 6: Documentation, Spec Sync & Verification
- [x] Update `docs/api-contract.md` and `.trellis/spec/backend/error-handling.md`.
- [x] Run full validation commands (`gofmt`, `go vet`, `go build`, `go test`, `-race`, `npm run typecheck && npm run lint && npm run build`).

## Validation Commands

```bash
gofmt -l internal cmd
go build ./... && go vet ./...
go build -tags with_quic,with_utls ./... && go build -tags embed_ui ./...
go test -count=1 ./internal/db/... ./internal/repo/... ./internal/janitor/... ./internal/subscription/... ./internal/web/...
go test -race -count=1 ./internal/db/... ./internal/repo/... ./internal/janitor/... ./internal/subscription/... ./internal/web/... -run "CustomNode|Subscription|AutoRefresh|Refresher"
cd web && npm run typecheck && npm run lint && npm run build
```

## Risky Files & Rollback Points

- `internal/web/subscriptions.go`: must preserve exact 5-minute TTL behavior when `auto_refresh_enabled == false` so all existing subscription tests remain unaffected.
- `internal/janitor/custom_refresh.go`: must respect context cancellation, avoid hammering failing upstreams, and never log decrypted URLs or upstream payloads.
- Migration `0021` is strictly additive (`ALTER TABLE ADD COLUMN` with defaults).
