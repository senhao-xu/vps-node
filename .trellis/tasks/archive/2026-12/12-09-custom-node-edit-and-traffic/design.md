# Technical Design: 自定义节点支持编辑IP与名称及查看流量信息

## 1. Architecture & Boundaries

```
Upstream Subscription (HTTP)
  ├─ Body (Clash YAML / Base64 links / Plain links)
  └─ Header: Subscription-Userinfo ──► subscription.ParseUserinfo() ──► custom_nodes.cached_userinfo
                                                                            │
Admin UI                                                                    ▼
  ├─ CustomNodesPage.vue ◄── GET /api/custom-nodes (DTO.traffic)
  ├─ CustomNodeNodesDialog.vue
  │    ├─ 流量摘要条 ◄── GET /nodes, POST /refresh (traffic)
  │    └─ 线路编辑 / 恢复 ──► PUT/DELETE /api/custom-nodes/{id}/nodes/{key}
  │                             │
  │                             ▼
  │                       custom_node_entry_overrides (custom_node_id, entry_key)
  │                             │  + bumpServersChainingCustomNode()
  ▼                             ▼
Shared Resolution & Override Pipeline (entry_key computed on ORIGINAL proxy)
  ├─ GET /nodes & POST /refresh ──► SummarizeEntries + apply overrides (returns original_* & has_override)
  ├─ GET /share                 ──► ApplyEntryOverrides (Clash proxies + rewritten share links)
  ├─ GET /{subscribe}/{token}   ──► filter whitelist by ORIGINAL key ──► ApplyEntryOverrides (Clash + General)
  └─ GET /api/agent/config      ──► resolveCustomNodeEntries (map keyed by ORIGINAL key, proxy has overridden server/name)
```

Core invariant: **`entry_key` is ALWAYS computed from the un-overridden source entry.** Overriding `name` or `server` never alters `entry_key`, so `user_custom_node_entries` and `nodes.chain_custom_entry_key` remain stable across edits and refreshes.

## 2. Database Schema & Migration

New migration: `internal/db/migrations/0020_custom_node_traffic_and_overrides.sql` (purely additive, safe inside transaction with `foreign_keys=ON`):

```sql
ALTER TABLE custom_nodes ADD COLUMN cached_userinfo TEXT NOT NULL DEFAULT '';

CREATE TABLE custom_node_entry_overrides (
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    name_override TEXT NOT NULL DEFAULT '',
    server_override TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (custom_node_id, entry_key)
);
```

- `cached_userinfo` stores the canonicalized `Subscription-Userinfo` string produced by `Userinfo.Format()` (max ~100 bytes of digits and fixed keywords) or `''` when absent/invalid. Storing canonical text distinguishes "header absent" (`""`) from "all zeros" (`upload=0; download=0; total=0`) without extra nullable columns or persisting untrusted raw header text.
- `custom_node_entry_overrides` cascades on `custom_nodes` deletion. Empty overrides (`name_override == "" && server_override == ""`) are deleted rather than kept as dead rows.

## 3. Package & Module Contracts

### 3.1 `internal/subscription`

1. **`userinfo.go` (new)**
   - `type Userinfo struct { Upload, Download, Total int64; Expire *int64 }`
   - `ParseUserinfo(raw string) (*Userinfo, bool)`:
     - Splits by `;`, trims whitespace, splits each token on `=`, lowercases key.
     - Parses non-negative values for `upload`, `download`, `total`, `expire`: tries `strconv.ParseInt(v, 10, 64)` first, falls back to finite non-negative `strconv.ParseFloat(v, 64)` truncated to `int64` (covers PHP/Python scientific notation like `1.073741824e+11`).
     - Ignores negative numbers, non-numeric values, and unknown keys.
     - `expire <= 0` or omitted → `Expire = nil`.
     - Returns `(nil, false)` if zero valid recognized keys were parsed.
   - `(u Userinfo) Format() string`: renders `upload=%d; download=%d; total=%d` plus `; expire=%d` when `u.Expire != nil && *u.Expire > 0`.
   - `(u Userinfo) UsedBytes() int64`: `u.Upload + u.Download` (guarded against int64 overflow).

2. **`fetch.go` (extend)**
   - Add `type FetchResult struct { Content string; Userinfo *Userinfo }`.
   - Add `FetchSubscriptionWithMeta(ctx, rawURL, userAgent string, insecureSkipVerify bool) (FetchResult, error)`:
     - Same SSRF/timeout/size/redirect/TLS logic as `FetchSubscription`.
     - Calls `ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))` on 2xx response.
   - Keep `FetchSubscription(...) (string, error)` delegating to `FetchSubscriptionWithMeta` so all existing callers and unit tests keep compiling cleanly.

3. **`override.go` (new)**
   - `type EntryOverride struct { Name string; Server string }`
   - `ApplyEntryOverrides(appKey []byte, links []string, proxies []map[string]any, overrides map[string]EntryOverride) ([]string, []map[string]any)`:
     - Fast path: if `len(overrides) == 0`, returns inputs unchanged (preserves byte-identical legacy output).
     - For each link: computes `key, ok := LinkEntryKey(appKey, link)`. If `ok` and `ov, found := overrides[key]` with non-empty `Name` or `Server`, rewrites the link via `RewriteShareURI(link, ov.Name, ov.Server)`. If rewrite fails unexpectedly, keeps original link safely.
     - For each proxy: computes `key, err := EntryKey(appKey, proxy)`. If `err == nil` and `ov, found := overrides[key]` with non-empty `Name` or `Server`, shallow-clones the proxy map and sets `cloned["name"]` / `cloned["server"]`.
   - `RewriteShareURI(raw, nameOverride, serverOverride string) (string, error)`:
     - Pure function supporting every scheme in `ParseShareURI`:
       - `vless`, `hysteria2`, `hy2`, `anytls`, `http`, `https`, `socks`, `socks5`, `trojan`: parse via `url.Parse`; if `serverOverride != ""` extract existing port via `splitHostPort(u.Host)` and set `u.Host = net.JoinHostPort(serverOverride, strconv.Itoa(port))`; if `nameOverride != ""` set `u.Fragment = nameOverride`. Preserve raw userinfo/query/path verbatim.
       - `ss`: split `#fragment`, `?query`; handle both `@host:port` (SIP002 / plain) and legacy full-base64 `method:pass@host:port` forms. Replace host using `net.JoinHostPort` (re-encoding base64 for legacy form) and replace `#` fragment with `url.PathEscape(nameOverride)` while preserving `?query` (SIP002 plugins).
       - `vmess`: base64-decode JSON into `map[string]any` (preserving unknown fields), set `"add"` if `serverOverride != ""`, set `"ps"` if `nameOverride != ""`, marshal JSON, standard base64-encode with `vmess://` prefix.
     - Note on fragment escaping: ensure `ParseShareURI(rewritten)` round-trips `name` and `server` identically for ASCII, CJK, spaces, emoji, IPv4, IPv6, and domain names.

### 3.2 `internal/repo/custom_nodes.go`

- Extend `CustomNode` struct with `CachedUserinfo string`.
- Update `customNodeSelect`, `ListActiveCustomNodesByUser`, `scanCustomNode` to read `cached_userinfo`.
- Update `UpdateCustomNode`: when `contentEnc != nil || invalidateCache`, reset `cached_userinfo = ''` alongside `cached_content = ''`, `fetched_at = 0`.
- Update `UpdateCustomNodeCache(ctx, id int64, content, userinfo string, fetchedAt int64) error` (or add `UpdateCustomNodeCacheWithUserinfo`? Updating `UpdateCustomNodeCache` directly is cleaner since it only has 6 total references across the repo and guarantees no caller forgets `cached_userinfo`).
- Add override CRUD:
  - `type CustomNodeEntryOverride struct { CustomNodeID int64; EntryKey, NameOverride, ServerOverride string; UpdatedAt time.Time }`
  - `ListCustomNodeEntryOverrides(ctx, customNodeID int64) (map[string]CustomNodeEntryOverride, error)`
  - `ListCustomNodeEntryOverridesByIDs(ctx, customNodeIDs []int64) (map[int64]map[string]CustomNodeEntryOverride, error)`
  - `UpsertCustomNodeEntryOverride(ctx, customNodeID int64, entryKey, nameOverride, serverOverride string) error` (deletes row when both overrides are empty)
  - `DeleteCustomNodeEntryOverride(ctx, customNodeID int64, entryKey string) error`

### 3.3 `internal/web` API & Handlers

#### DTO Changes (strictly additive, backward-compatible)

1. `customNodeTrafficDTO`:
   ```json
   {
     "upload_bytes": 1073741824,
     "download_bytes": 2147483648,
     "used_bytes": 3221225472,
     "total_bytes": 107374182400,
     "expires_at": "2027-01-01T00:00:00Z"
   }
   ```
   (`expires_at` is `null` when upstream omits `expire` or sends `0`.)
2. `customNodeDTO`: adds `"traffic": customNodeTrafficDTO | null`.
3. `customNodeEntriesResponse`: adds `"traffic": customNodeTrafficDTO | null`.
4. `customNodeEntryDTO`:
   ```json
   {
     "key": "<64-hex>",
     "name": "香港优选 01",
     "original_name": "HK-01",
     "type": "vless",
     "server": "1.2.3.4",
     "original_server": "hk.example.com",
     "port": 443,
     "chain_supported": true,
     "has_override": true
   }
   ```

#### New Admin Routes (`internal/web/web.go`, guarded by `requireAdmin`)

- `PUT /api/custom-nodes/{id}/nodes/{key}` (`handleCustomNodeEntryOverridePut`)
  - Request: `{ "name": "...", "server": "..." }` (both optional string fields; trimmed; `""` clears that field).
  - Validation:
    - `id` valid integer + custom node exists (`404 not_found`).
    - `key` valid 64-char lowercase hex (`422 validation`).
    - `name`: max 128 bytes (or runes? match `validateCustomNodeName`: `len(name) > 128`), no control chars (`r < 0x20 || r == 0x7f`) → `422 validation`.
    - `server`: strip surrounding `[` `]` if bracketed IPv6; max 255 bytes; no whitespace or control chars; must not contain `://`, `/`, `?`, `#`; if contains `:`, must parse as valid IPv6 via `netip.ParseAddr` (rejects accidental `host:port` input!) → `422 validation`.
    - Check `key` exists among the custom node's currently resolved entries (`404 not_found` if absent — prevents blind writes against non-existent or uncached entries).
  - Normalization:
    - If `name == original.Name`, store `name_override = ""`.
    - If `server == original.Server`, store `server_override = ""`.
  - Side effects:
    - `UpsertCustomNodeEntryOverride` (auto-deletes row if both empty).
    - `bumpServersChainingCustomNode(ctx, id)` so chained entry servers pick up the new exit IP immediately.
  - Response `200`: updated `customNodeEntryDTO`.

- `DELETE /api/custom-nodes/{id}/nodes/{key}` (`handleCustomNodeEntryOverrideDelete`)
  - Validates `id` exists (`404 not_found`) and `key` format (`422 validation`).
  - Deletes override row (idempotent even if no override existed).
  - Calls `bumpServersChainingCustomNode(ctx, id)`.
  - Response `204 No Content`.

#### Downstream Handler Updates

1. `handleCustomNodeRefresh` (`custom_nodes.go`) & `fetchCustomNodeContent` (`subscriptions.go`):
   - Call `subscription.FetchSubscriptionWithMeta`.
   - Pass formatted userinfo string (or `""`) into `UpdateCustomNodeCache`.
2. `customNodeEntries` (`custom_nodes.go`):
   - Populates `resp.Traffic` from `cn.CachedUserinfo` (only for `subscription` with `hasCache`).
   - Loads `overrides` for `cn.ID` and applies them onto `EntrySummary` to construct `customNodeEntryDTO` (`Name`, `OriginalName`, `Server`, `OriginalServer`, `HasOverride`).
3. `handleCustomNodeShare` (`custom_nodes.go`):
   - Loads `overrides` for `cn.ID` and calls `subscription.ApplyEntryOverrides` before rendering `clash` and returning `links`.
4. `customSourcesForUser` (`subscriptions.go`):
   - Batch-loads overrides via `ListCustomNodeEntryOverridesByIDs`.
   - Filters whitelist by ORIGINAL `entry_key` first, then calls `subscription.ApplyEntryOverrides` on the kept `source.Links` and `source.Proxies`.
5. `resolveCustomNodeEntries` (`custom_nodes.go`, used by `agent_config.go:chainExits`):
   - Takes `ctx` (or loads overrides via `ListCustomNodeEntryOverridesByIDs` in `chainExits`), resolves original entries so `entry.Key` stays original, then clones & overrides `entry.Proxy["name"]` and `entry.Proxy["server"]`.

### 3.4 Frontend (`web/src/`)

1. **`web/src/api/types.ts`**:
   - Add `CustomNodeTraffic`, `UpdateCustomNodeEntryInput`.
   - Extend `CustomNode` (`traffic: CustomNodeTraffic | null`), `CustomNodeEntries` (`traffic: CustomNodeTraffic | null`), `CustomNodeEntry` (`original_name`, `original_server`, `has_override`).
2. **`web/src/api/customNodes.ts`**:
   - Add `updateCustomNodeEntry(customNodeId, entryKey, input)` (`PUT /api/custom-nodes/${customNodeId}/nodes/${entryKey}`).
   - Add `resetCustomNodeEntry(customNodeId, entryKey)` (`DELETE /api/custom-nodes/${customNodeId}/nodes/${entryKey}`).
3. **`web/src/pages/CustomNodesPage.vue`**:
   - When `item.source_type === 'subscription' && item.traffic`: display a compact `.cn-traffic` block with:
     - Used / Total header (`formatBytes`) + `ProgressBar` (`compact`, auto tone) when `total_bytes > 0`, or Used + `不限流量` badge when `total_bytes === 0`.
     - Sub-meta row: `↑ {upload} · ↓ {download}` and expiry badge/text (`formatDate` + `formatRemaining`, danger color when expired).
4. **`web/src/components/CustomNodeNodesDialog.vue`**:
   - When `isSubscription && result?.has_cache && result?.traffic`: render a summary banner above the table showing upload, download, used/total + `ProgressBar`, and expiry time/remaining.
   - Add `操作` column to `DataTable`:
     - Show `已修改` indicator & muted `原: ...` subtext under overridden `name` or `server`.
     - Row action buttons: `Pencil` (opens `CustomNodeEntryEditDialog`) and `RotateCcw` (when `row.has_override`, resets immediately with toast feedback).
   - Update local `result.entries` in place (updating all rows matching `entry.key` so duplicate-key entries stay consistent).
5. **`web/src/components/CustomNodeEntryEditDialog.vue` (new)**:
   - Stacked `ModalDialog` (`width: 460`) for editing one entry's `name` and `server`.
   - Pre-fills current effective values, shows original upstream values as hints, supports clearing / "恢复默认" button, client-side basic validation + server `ErrorBanner`, `LoadingSpinner` + `is-loading` on submit.

## 4. Trade-offs & Edge Cases

- **Duplicate `entry_key` entries**: Per existing design (`entrykey.go`), two entries with identical connection params differing only by name share one `entry_key`. An override for that key applies uniformly to matching entries; `CustomNodeNodesDialog` updates all matching rows on save/reset.
- **Changing `server` when TLS/SNI exists**: Intentionally only `server` is rewritten; explicit `sni`/`servername` is preserved (essential for CDN / preferred-IP / relay use cases).
- **Host:port mistakenly entered in IP field**: Rejected cleanly with `422 validation` (distinguishing valid IPv6 via `netip.ParseAddr` from `host:port`) so users never accidentally corrupt URIs or sing-box outbounds.
- **General subscription with Clash-only upstream**: Existing behavior is preserved (`source.Links` is empty for Clash-only upstreams; overrides apply to Clash YAML and chain outbounds).
- **Backward compatibility & Rollback**: Migration `0020` only adds one defaulted column and one new table. Existing API fields remain unchanged; new fields are purely additive. Rollback simply stops reading the new column/table without breaking older data.
