# Implementation Plan: 自定义节点支持编辑IP与名称及查看流量信息

## Ordered Execution Checklist

### Step 1: Database Migration & Migration Test
- [x] Add [0020_custom_node_traffic_and_overrides.sql](file:///root/vps-node/internal/db/migrations/0020_custom_node_traffic_and_overrides.sql) (`custom_nodes.cached_userinfo` + `custom_node_entry_overrides` table with `ON DELETE CASCADE`).
- [x] Add migration upgrade & idempotency test `internal/db/migration_custom_node_traffic_overrides_test.go` verifying pre-0020 rows default `cached_userinfo = ''`, override CRUD, cascade delete on parent `custom_nodes` removal, and `PRAGMA foreign_key_check`.

### Step 2: `internal/subscription` Pure Logic & Unit Tests
- [x] Create `internal/subscription/userinfo.go` (`Userinfo`, `ParseUserinfo`, `Format`, `UsedBytes`) + `userinfo_test.go` covering standard headers, case-insensitivity, scientific notation/float values, missing/zero expire, negative/garbage tokens, empty header.
- [x] Update `internal/subscription/fetch.go` to add `FetchResult` and `FetchSubscriptionWithMeta` (with `FetchSubscription` delegating to it); extend `fetch_test.go` to verify `Subscription-Userinfo` header capture and absence handling.
- [x] Create `internal/subscription/override.go` (`EntryOverride`, `ApplyEntryOverrides`, `RewriteShareURI`) + `override_test.go` covering round-trip rewriting of `name` and `server` (IPv4, IPv6, domain, CJK/spaces/emoji) across `ss` (SIP002, plain, legacy base64, with `?plugin=`), `vless`, `hysteria2`/`hy2`, `anytls`, `http`/`https`, `socks`/`socks5`, `trojan`, `vmess` (preserving unknown JSON fields), plus Clash proxy map cloning and no-op fast path.

### Step 3: Repository Layer (`internal/repo`)
- [x] Update `internal/repo/custom_nodes.go`:
  - Include `CachedUserinfo` on `CustomNode` and all SELECT/scan paths.
  - Clear `cached_userinfo = ''` on cache invalidation in `UpdateCustomNode`.
  - Update `UpdateCustomNodeCache` signature to accept `userinfo string` and update existing call sites/tests (`custom_nodes_test.go`, `integration_snell_test.go`).
  - Add `CustomNodeEntryOverride`, `ListCustomNodeEntryOverrides`, `ListCustomNodeEntryOverridesByIDs`, `UpsertCustomNodeEntryOverride` (auto-delete when empty), `DeleteCustomNodeEntryOverride`.
- [x] Extend `internal/repo/custom_nodes_test.go` for `cached_userinfo` persistence/invalidation and entry override CRUD + cascade delete.

### Step 4: Web Handlers, Routes & Downstream Propagation (`internal/web`)
- [x] Register `PUT /api/custom-nodes/{id}/nodes/{key}` and `DELETE /api/custom-nodes/{id}/nodes/{key}` in `internal/web/web.go`.
- [x] Update `internal/web/custom_nodes.go`:
  - Add `customNodeTrafficDTO` on `customNodeDTO` and `customNodeEntriesResponse`.
  - Add `OriginalName`, `OriginalServer`, `HasOverride` on `customNodeEntryDTO`.
  - Update `handleCustomNodeRefresh` to use `FetchSubscriptionWithMeta` and persist userinfo.
  - Update `customNodeEntries`, `resolveCustomNodeEntries`, and `handleCustomNodeShare` to load & apply overrides (computing `entry_key` on original entries).
  - Implement `handleCustomNodeEntryOverridePut` (strict validation, IPv6 bracket normalization, normalize-against-original, `bumpServersChainingCustomNode`) and `handleCustomNodeEntryOverrideDelete`.
- [x] Update `internal/web/subscriptions.go`:
  - Update `fetchCustomNodeContent` to use `FetchSubscriptionWithMeta` and persist userinfo.
  - Update `customSourcesForUser` to batch-load overrides and apply them AFTER whitelist filtering (preserving original `entry_key` matching).
- [x] Update `internal/web/agent_config.go`:
  - Pass `ctx` / batch-loaded overrides when resolving external chain exit proxies so sing-box outbounds dial the overridden `server`.
- [x] Add/extend backend tests:
  - `internal/web/custom_nodes_entries_test.go` (traffic capture on refresh, stale retention on refresh failure, cache clear on URL/UA change, links `traffic: null`).
  - `internal/web/custom_nodes_overrides_test.go` (PUT/DELETE validation matrix, IPv6 normalization, reset when matching original, survival across refresh, propagation to `/nodes`, `/share`, public subscription `clash-meta` & `general` with whitelist intact, chain proxy sing-box outbound & revision bump).

### Step 5: Frontend API Types & UI (`web/src`)
- [x] Update `web/src/api/types.ts` and `web/src/api/customNodes.ts`.
- [x] Update `web/src/pages/CustomNodesPage.vue` to render compact traffic progress & expiry on subscription cards.
- [x] Create `web/src/components/CustomNodeEntryEditDialog.vue` for editing one entry's name and IP/server with original value hints, validation, and reset action.
- [x] Update `web/src/components/CustomNodeNodesDialog.vue` to render the traffic summary banner, override indicators/original hints, edit button, and one-click reset action.

### Step 6: Documentation, Spec Sync & Verification
- [x] Update `docs/api-contract.md` with `traffic` fields, entry override fields, and `PUT/DELETE /api/custom-nodes/:id/nodes/:key` endpoints.
- [x] Run full validation suite and check spec compliance (`trellis-check`).
- [x] Review and update `.trellis/spec/` (`backend/error-handling.md` custom-node scenarios, etc.) per Phase 3.3.

## Validation Commands

```bash
go test ./...
go vet ./...
cd web && npm run typecheck && npm run lint && npm run build
```

## Risky Files & Rollback Points

- `internal/subscription/render.go` / `internal/web/subscriptions.go`: must preserve byte-identical legacy output when no overrides exist (`TestRenderClashFilteredWithoutCustomMatchesLegacy`, `TestRenderClashFilteredMergedCustomSources`).
- `internal/subscription/override.go`: URI rewriting across 8+ share link schemes must preserve credentials, query strings, plugins, and unknown VMess fields without introducing encoding bugs.
- `internal/web/agent_config.go`: external chain exit resolution must stay zero-network-IO and keep `entry_key` matched against original upstream parameters.
- Rollback point: each step is cleanly separable; migration `0020` is additive only and never modifies or drops existing data.
