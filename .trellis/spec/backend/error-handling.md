# Error Handling

> Error envelope, validation rules, and the auth boundary.

---

## Overview

All API errors use the contract envelope (docs/api-contract.md is binding):

```json
{"error": {"code": "...", "message": "..."}}
```

Codes: `invalid_request | unauthorized | forbidden | not_found | conflict | payload_too_large | validation | rate_limited | internal`. Helpers in `internal/web/respond.go`.

---

## Validation & Error Matrix

| Condition | Response |
|---|---|
| Malformed JSON body | 400 invalid_request |
| Body > 1 MB | 413 payload_too_large |
| Field validation failure (ranges, enums, negative counters) | 422 validation |
| Resource missing / not owned by caller | 404 not_found |
| Unique conflict (port, name, token) | 409 conflict |
| No/invalid admin session | 401 unauthorized (cookie: HttpOnly, SameSite=Lax, Secure when TLS, Max-Age = session TTL — re-issued by `requireAdmin` on every authenticated response so the browser cookie survives restarts and slides with the DB expiry) |
| No/invalid/rotated agent bearer | 401 unauthorized |
| Agent acting outside its bound server | 401/404 (server_id always derived from credential, body `server_id` NEVER trusted) |
| Login rate-limit lockout | 429 rate_limited |
| Config pull on disabled server | 403 forbidden |

---

## Auth Boundary (invariant)

- `/api/admin/*` + business routes: DB-backed admin session cookie; guard in `requireAdmin`. Login limiter: in-memory per-IP+username lockout.
- `/api/agent/*`: Bearer **agent key** hashed → `agents.key_hash` lookup; guard in `requireAgent`. There is no unauthenticated agent route (the one-time `POST /api/agent/register` flow was removed; the key is auto-issued when a Server is created and can be re-read/reset on the Server detail page via `GET`/`POST /api/servers/:id/agent-key`). The panel derives `server_id` from the key; the agent asserts the `server_id` returned by heartbeat equals its configured `server_id` and exits on mismatch.
- Neither boundary accepts the other's credentials — regression test `TestAdminAndAgentAuthScopesDoNotCross` must keep passing.

---

## Secret Handling

- bcrypt / SHA-256: admin passwords (bcrypt), user token hashes, agent key hash (`agents.key_hash`). Plaintext user tokens are returned exactly once (create/reset/rotate).
- The agent key is **not** one-time: its SHA-256 is stored for auth lookup (`key_hash`) and its plaintext is stored AES-256-GCM-encrypted (`key_enc`, panel `app_key`) so an admin can re-read it at any time; `POST /api/servers/:id/agent-key` resets it and invalidates the previous key immediately. It is auto-issued on `POST /api/servers` (201 body carries `agent_key`).
- AES-256-GCM (`internal/secrets`, key = config `app_key`): recoverable protocol secrets (`nodes.secret_enc` BLOB).
- Shadowsocks per-user passwords are NOT stored: derived `ss-cred-v1` = base64(HMAC-SHA256(identity_key, "ss-cred-v1:"+nodeID+":"+userUUID)) truncated to method key length. The business identity initially equals `app_key` and follows encrypted restores; storage encryption always uses local `app_key`.
- Never log: rendered sing-box payloads, tokens, passwords, decrypted secrets. Request logger records path only, not query strings.

## Forbidden Pattern

```go
// Wrong: trusting client-declared ownership
serverID := req.Body.ServerID
// Correct: derive from credential bound in middleware context
serverID := AgentServerID(r.Context())
```

---

## Scenario: Server create auto-issues Agent Key

### 1. Scope / Trigger
- Trigger: any change to `POST /api/servers` identity behavior or the Server↔Agent credential bootstrap.

### 2. Signatures
- `POST /api/servers {"name": "..."}`.
- Repo: `CreateServerWithAgentKey(ctx, name, status, keyHash string, keyEnc []byte) (int64, error)`.

### 3. Contracts
- Request: `name` (1-128 chars).
- Response `201`: server DTO plus `agent_key` (plaintext). The same value is returned by `GET /api/servers/:id/agent-key`. No server revision bump.
- The key is usable immediately for `Authorization: Bearer <agent_key>` on `/api/agent/*`.

### 4. Validation & Error Matrix
- Invalid `name` → 422 validation.
- Key generation/encryption failure → 500 internal and the server row is rolled back (no key-less residue).
- Repo-direct `CreateServer` (no key) → `GET /api/servers/:id/agent-key` still `409 conflict`.

### 5. Good/Base/Bad Cases
- Good: server row + agent binding written in one tx; 201 returns the key.
- Base: admin later re-reads or resets the key on the Server detail page.
- Bad: writing the server and the key in separate transactions, leaving a key-less server on partial failure.

### 6. Tests Required
- `TestServerCreateGeneratesAgentKey`: 201 `agent_key` non-empty, `GET` returns the same value, key authenticates `/api/agent/heartbeat`, revision stays 0.
- `TestServerAgentKeyLifecycle` / `TestAgentKeyGetConflictsWithoutStoredKey`: unchanged 409 semantics.

### 7. Wrong vs Correct
#### Wrong
```go
id, _ := repo.CreateServer(ctx, name, active)   // separate tx
repo.UpsertAgentKey(ctx, id, hash, enc)          // failure leaves a key-less server
```

#### Correct
```go
id, _ := repo.CreateServerWithAgentKey(ctx, name, active, hash, enc) // one tx
```

---

## Tests Required

- Auth: login success/failure/lockout, cookie flags + Max-Age (set at login and re-issued on authenticated responses), logout invalidation, reset agent key 401, cross-boundary 401.
- Agent key lifecycle: creation auto-issues a key, explicit reset invalidates the old key (401); missing or unreadable ciphertext returns `409 conflict` without changing authentication.
- `PUT /api/users/:id/custom-nodes` requires both `custom_node_ids` and `custom_node_entries` arrays. Test omitted/null fields → 400 without grant changes; explicit `[]` for entries → unrestricted listed sources.
- Envelope: every 4xx path asserts code + shape; agent payload tests assert unknown JSON fields stay ignored (`decodeJSON`, per the binding `api-contract.md`) and can never influence ownership or telemetry totals.

---

## Scenario: Custom node entries view & subscription refresh

### 1. Scope / Trigger
- Trigger: any change to `GET /api/custom-nodes/{id}/nodes` or `POST /api/custom-nodes/{id}/refresh`, or to `internal/subscription.Summarize` / `SummarizeEntries` / `looseInt`.

### 2. Signatures
- `GET /api/custom-nodes/{id}/nodes` — read-only digest of a custom node's stored content.
- `POST /api/custom-nodes/{id}/refresh` — force-fetch a `subscription` source.
- `subscription.Summarize(links []string, proxies []map[string]any) ([]NodeSummary, []string)` (`internal/subscription/summary.go`).
- `subscription.SummarizeEntries(appKey []byte, links []string, proxies []map[string]any) ([]EntrySummary, []string)` (`internal/subscription/entrykey.go`) — attaches a stable `Key` per entry.

### 3. Contracts
- Response `{source_type, has_cache, fetched_at, entries:[{key,name,type,server,port}], skipped?}`.
- `key` is the per-entry authorization id: `HMAC-SHA256(identity_key)` hex of the entry's canonical connection JSON with the display `name` removed; it survives upstream renames. Unparseable entries have no key and are listed in `skipped`.
- View performs **no network IO**: `subscription` reads `custom_nodes.cached_content` only; a cache miss returns `entries:[]`, `has_cache:false`. `links` parses `content_enc`, so `has_cache:false`, `fetched_at:null` always.
- Refresh ignores the render-path 5-minute `CacheTTL`, calls `subscription.FetchSubscription`, writes the cache + `fetched_at`, then returns the same shape with `has_cache:true`.
- `type` is the Clash proxy type (`ss`/`vless`/`hysteria2`/`anytls`/`http`/`trojan`/`vmess`); `skipped` carries the raw link line or `name`/`proxy #i` for unparseable/incomplete entries.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| Unknown id (view or refresh) | `404 not_found` |
| Refresh a `links` source | `422 validation` |
| Upstream fetch failure (non-2xx/timeout/too large) | `500 internal` + readable message; cache + `fetched_at` untouched |
| No admin session | `401 unauthorized` |

### 5. Good/Base/Bad Cases
- Good: refresh a subscription, `fetched_at` advances, entries reflect the new upstream content.
- Base: view a subscription that was never fetched → empty entries, no upstream request.
- Bad: refresh clears the cache before the fetch succeeds, so a later render loses the stale fallback.

### 6. Tests Required
- View links parses from `content_enc`; view subscription-with-cache makes zero upstream hits; view without cache makes zero upstream hits.
- Refresh success updates `fetched_at` + returns entries; refresh links → `422 validation`; upstream failure keeps the old cache and `fetched_at`; both routes `401` unauthenticated and `404` unknown id.

### 7. Wrong vs Correct
#### Wrong
```go
content, err := subscription.FetchSubscription(ctx, url)
if err != nil { return err }                 // cache already cleared → stale fallback lost
```
#### Correct
```go
content, err := subscription.FetchSubscription(ctx, url)
if err != nil { writeErr(w, errInternal("failed to fetch upstream subscription: "+err.Error())); return }
_ = h.repo.UpdateCustomNodeCache(ctx, cn.ID, content, time.Now().Unix())
```

### Common Mistake: Clash port decoded as `int`
`yaml.v3` decodes an integer `port:` as `int`, not `float64`; `looseInt` must therefore handle `int`/`int64` or valid Clash proxies get classified as `skipped`. Cover port as `int`/`int64`/`float64`/`string` in `summary_test.go`.

---

## Scenario: Custom node upstream fetch options (User-Agent / TLS)

### 1. Scope / Trigger
- Trigger: any change to `custom_nodes.user_agent` / `custom_nodes.insecure_skip_verify`, `subscription.FetchSubscription`, or the custom-node create/update payloads.

### 2. Signatures
- `custom_nodes.user_agent TEXT NOT NULL DEFAULT ''` (migration `0008_custom_nodes_user_agent.sql`).
- `custom_nodes.insecure_skip_verify INTEGER NOT NULL DEFAULT 0` (migration `0009_custom_nodes_insecure_tls.sql`).
- `subscription.DefaultUserAgent = "clash-verge/v2.0.0"`.
- `FetchSubscription(ctx, rawURL, userAgent string, insecureSkipVerify bool) (string, error)` (`internal/subscription/fetch.go`).
- Create/update custom-node payloads accept optional `user_agent` and `insecure_skip_verify`.

### 3. Contracts
- Empty `user_agent` means “use `DefaultUserAgent`”; it is a valid stored value.
- Only `subscription` sources carry a UA; `links` forces empty and never sends one.
- The same UA and TLS flag are used by BOTH upstream fetch paths: render lazy fetch (`fetchCustomNodeContent`) and manual refresh (`POST /api/custom-nodes/{id}/refresh`).
- `insecure_skip_verify=true` selects a client whose `tls.Config.InsecureSkipVerify` is set; `false` (default) uses the system trust store. It is a per-node admin opt-in; `links` forces `false`.
- `customNodeDTO.user_agent` / `insecure_skip_verify` are returned by list / user-custom-nodes / create / update.
- Changing the UA or the TLS flag clears `cached_content`/`fetched_at` (same as changing content), so the next render/refresh re-fetches.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| `user_agent` longer than 255 bytes | `422 validation` |
| `user_agent` contains a control char (`< 0x20` or `0x7f`, incl. CR/LF) | `422 validation` |
| `user_agent` empty | accepted → default UA |
| `user_agent` / `insecure_skip_verify` sent on a `links` source | ignored (stored `""` / `false`) |
| upstream cert not in the trust store and `insecure_skip_verify=false` | fetch fails (rendered as `500 internal` on refresh, stale cache on render) |

### 5. Good/Base/Bad Cases
- Good: a node with `user_agent="Mihomo/1.18.0"` sends that header on refresh and on render; changing it clears the cache.
- Good: a self-signed upstream node with `insecure_skip_verify=true` fetches successfully.
- Base: `user_agent=""` sends `clash-verge/v2.0.0`; `insecure_skip_verify=false` verifies certificates.
- Bad: enabling `insecure_skip_verify` by default or globally — it disables MITM protection for every subscription.

### 6. Tests Required
- `FetchSubscription`: explicit UA is received by the upstream; empty UA sends `DefaultUserAgent`; a self-signed (`httptest.NewTLSServer`) upstream fails without the flag and succeeds with it.
- Web: create/list/update return `user_agent` + `insecure_skip_verify`; refresh + render lazy fetch send the configured UA/TLS flag; UA/TLS change clears cache; `links` ignores both; control-char/overlong UA → `422 validation`.
- Repo: all read paths return both columns; `UpdateCustomNode` clears cache on UA/TLS change and preserves it otherwise.
- DB: migration upgrade on a pre-0008/pre-0009 row defaults `user_agent` to `''` and `insecure_skip_verify` to `0`; migrations are idempotent.

### 7. Wrong vs Correct
#### Wrong
```go
req.Header.Set("User-Agent", "vps-node-panel")   // hardcoded; ignores the node's stored UA
http.DefaultClient.Do(req)                        // never honors the per-node TLS flag
```
#### Correct
```go
ua := userAgent
if ua == "" { ua = DefaultUserAgent }
req.Header.Set("User-Agent", ua)
client := fetchClient
if insecureSkipVerify { client = insecureFetchClient }
resp, err := client.Do(req)
```

---

## Scenario: Custom node share & content echo

### 1. Scope / Trigger
- Trigger: any change to `GET /api/custom-nodes/{id}/share`, `GET /api/custom-nodes/{id}/content`, or `subscription.RenderCustomProxies` / `subscription.RenderProxiesFragment`.

### 2. Signatures
- `GET /api/custom-nodes/{id}/share` — admin export of one source, no user.
- `GET /api/custom-nodes/{id}/content` — admin echo of one source's decrypted content.
- `subscription.RenderCustomProxies(source CustomSource, onSkip func(sourceID int64, item string, err error)) []map[string]any` — converts one source's links + upstream proxies into Clash proxies; `RenderClashFilteredMerged` calls the shared unexported `renderCustomProxies(source, usedNames, onSkip)` so merged output stays byte-identical while the export uses a fresh name set.
- `subscription.RenderProxiesFragment(proxies []map[string]any) ([]byte, error)` — builds a `proxies:` fragment where each proxy is a single flow-style line (`- {name: ..., ...}`); empty input renders `proxies: []\n`. Known proxy keys use the stable order `name`, `type`, `server`, `port`, `uuid`, `alterId`, `cipher`, `udp`, `flow`, `encryption`, `tls`, `skip-cert-verify`, `servername`, `reality-opts`, `client-fingerprint`, `network`; absent keys are omitted, remaining keys sort lexically, and `reality-opts` orders `public-key` before `short-id` before other lexical keys.

### 3. Contracts
- Share response `{source_type, has_cache, fetched_at, clash, links, skipped?}`.
- `clash` is a YAML `proxies:` fragment built exactly like the Clash subscription renderer (links parsed via `ParseShareURI`, upstream proxies appended, duplicate names suffixed with the source id).
- `links` is the plaintext newline items (**never** base64). A Clash-only upstream yields an empty `links`.
- `subscription` share uses the render-path lazy fetch (`fetchCustomNodeContent`: TTL cache, stale fallback); a failed fetch returns the stale/empty content with `200`, not `500`.
- `skipped` carries the raw link line, or `proxy #i` for a nameless upstream proxy.
- Content response `{content}`: `links` → original link text, `subscription` → original upstream URL.
- Neither list endpoint (`GET /api/custom-nodes`, `GET /api/users/{id}/custom-nodes`) returns content; echo goes through the single-node content route only.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| Unknown id (share or content) | `404 not_found` |
| No admin session | `401 unauthorized` |
| Decrypt failure | `500 internal` |
| No cache / no content | `200` empty-but-successful |

### 5. Good/Base/Bad Cases
- Good: `links` source share returns a proxies fragment plus the plaintext lines; an unparseable line lands in `skipped` without breaking the rest.
- Base: a `links` source that cannot convert any line returns `clash: "proxies: []\n"`, `links: [...]`, `skipped: [...]`.
- Bad: base64-encoding `links` (siblings render base64 for `flag=general`, but the admin export is deliberately plaintext) or routing a custom source through the user-credentialed render path.

### 6. Tests Required
- `internal/web/custom_nodes_share_test.go`: links share (fragment + plaintext + `skipped`); subscription share populates `has_cache` via lazy fetch; base64-links vs Clash-only upstream (`links` empty, `clash` non-empty); content echo for both source types; both routes `401` unauthenticated and `404` unknown id; list has no `content` field.
- `internal/subscription/custom_test.go` gate tests (`TestRenderClashFilteredWithoutCustomMatchesLegacy`, `TestRenderClashFilteredMergedCustomSources`) must keep passing after the extraction.
- `internal/subscription/custom_test.go` must assert the exact stable key order, omission of absent preferred keys, preservation of unknown keys, `reality-opts` ordering, YAML round-trip equivalence, and the empty fragment result.

### 7. Wrong vs Correct
#### Wrong
```go
body := subscription.RenderGeneralLinksMerged(h.appKey, subscription.User{ID: u.ID, UUID: u.UUID}, nodes, custom, skip) // user-scoped; needs credentials
```
#### Correct
```go
proxies := subscription.RenderCustomProxies(subscription.CustomSource{ID: cn.ID, Name: cn.Name, Links: links, Proxies: proxies}, onSkip)
fragment, _ := subscription.RenderProxiesFragment(proxies)
```

---

## Scenario: Clash subscription YAML layout (one-line flow `proxies`)

### 1. Scope / Trigger
- Trigger: any change to `subscription.marshalClash` / `subscription.assembleClash` / `subscription.subscriptionProxyFields`, the public subscription render path, or anything that re-marshals the assembled Clash Meta document.

### 2. Signatures
- `subscription.marshalClash(config map[string]any, proxies []map[string]any) ([]byte, error)` (`internal/subscription/clashdoc.go`) — the only marshaller of the assembled document; `assembleClash` calls it instead of `yaml.Marshal`.
- `subscription.proxiesFlowSequence(proxies) (*yaml.Node, error)` — block sequence whose items are `FlowStyle` mappings from `orderedProxyMapping(proxy, subscriptionProxyFields)`.
- `subscription.orderedProxyMapping(proxy map[string]any, preferred []string) (*yaml.Node, error)` (`internal/subscription/render.go`) — shared by `RenderProxiesFragment` (pinned field list) and the subscription.

### 3. Contracts
- Document: 2-space indentation (`Encoder.SetIndent(2)`); key order still comes from `yaml.v3`; the parsed document must equal a plain `yaml.Marshal` of the same data (`TestMarshalClashMatchesBlockMarshal`).
- `proxies`: one proxy per line, `  - { name: …, type: … }`. Brace padding is a text pass (`spaceFlowItems`) over exactly the `len(proxies)` lines after the top-level `proxies:` line; an empty list renders `proxies: []`.
- Field order (`subscriptionProxyFields`): `name, type, server, port, uuid, cipher, alterId, password, psk, username, udp, network, flow, encryption, tls, sni, servername, skip-cert-verify, client-fingerprint, reality-opts, obfs, obfs-password, ports`; unknown keys follow alphabetically; `reality-opts` orders `public-key`, `short-id` first.
- Emoji (every rune ≥ U+10000) is emitted literally, including `proxy-groups` name lists. `yaml.v3`'s emitter treats astral runes as non-printable (`is_printable` accepts ≤ 3-byte UTF-8) and escapes them as `\U0001F1ED`, so `marshalClash` masks them with unused private-use placeholders, resets the baked double-quoted `Style` (`Node.Encode` round-trips the escaped text), emits, and substitutes back. Never rewrite `\U000XXXXX` escapes in the marshaled text: values may legitimately contain that literal text.
- Untagged key nodes are re-encoded (`quoteTypeLikeKeys`) so type-like keys (`"123"`, `"true"`) stay strings in flow style, matching what `yaml.Marshal` quoted in block style.
- `RenderProxiesFragment` (admin share) keeps its own field order and bare `{name: …}` lines — pinned by `docs/api-contract.md` and `custom_test.go`; do not unify it as a side effect.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| `proxies` key missing after encoding | `marshalClash` errors (internal invariant, not expected) |
| unencodable value in config/proxies | error from `yaml.v3` (same as before the change) |
| string with invalid UTF-8 | not masked; encoded as `!!binary` by `yaml.v3` (unchanged) |

### 5. Good/Base/Bad Cases
- Good: a hysteria2 node with an emoji-flag name renders `  - { name: 🇭🇰 香港01, type: hysteria2, server: …, port: 443, password: …, sni: …, skip-cert-verify: true, ports: … }`.
- Base: no renderable nodes → `proxies: []`; a value containing the literal text `\U0001F1ED` keeps it verbatim in plain style (`\\U0001F1ED` when quoted).
- Bad: regex-replacing `\U000XXXXX` in the output (corrupts literal text, cannot see scalar boundaries); adding `FlowStyle` to the sequence node (the whole list collapses onto the `proxies:` line).

### 6. Tests Required
- `internal/subscription/clashdoc_test.go`: one-line-per-proxy layout with exact ordered lines (`TestRenderClashProxiesAreSingleFlowLines`), literal emoji + literal `\U0001F1ED` text (`TestRenderClashEmitsAstralRunesLiterally`), parse-equality against block-style marshal including type-like keys, private-use collisions and multiline strings (`TestMarshalClashMatchesBlockMarshal`), empty/sparse lists (`TestMarshalClashEmptyAndSparseProxies`).
- `internal/subscription/custom_test.go` fragment assertions must pass untouched (byte-identical share fragment).

### 7. Wrong vs Correct
#### Wrong
```go
config["proxies"] = proxies
return yaml.Marshal(config) // block style, alphabetized keys, emoji escaped as "\U0001F1ED"
```
#### Correct
```go
config["proxy-groups"] = groups
return marshalClash(config, proxies) // one flow line per proxy, literal emoji, 2-space indent
```

---

## Scenario: Custom node upstream traffic (`Subscription-Userinfo`) & per-entry overrides

### 1. Scope / Trigger
- Trigger: any change to `custom_nodes.cached_userinfo`, `custom_node_entry_overrides` (migration `0020_custom_node_traffic_and_overrides.sql`), `subscription.ParseUserinfo` / `FetchSubscriptionWithMeta` / `ApplyEntryOverrides` / `RewriteShareURI`, or `PUT`/`DELETE /api/custom-nodes/{id}/nodes/{key}`.

### 2. Signatures
- DB:
  - `custom_nodes.cached_userinfo TEXT NOT NULL DEFAULT ''`
  - `custom_node_entry_overrides(custom_node_id, entry_key, name_override, server_override, updated_at)` PK `(custom_node_id, entry_key)` with `ON DELETE CASCADE`.
- Subscription package:
  - `subscription.ParseUserinfo(raw string) (*Userinfo, bool)` (`internal/subscription/userinfo.go`)
  - `subscription.FetchSubscriptionWithMeta(ctx, rawURL, userAgent string, insecureSkipVerify bool) (FetchResult, error)` (`internal/subscription/fetch.go`)
  - `subscription.ApplyEntryOverrides(appKey []byte, links []string, proxies []map[string]any, overrides map[string]EntryOverride) ([]string, []map[string]any)` & `subscription.RewriteShareURI(raw, nameOverride, serverOverride string) (string, error)` (`internal/subscription/override.go`)
- Repo:
  - `UpdateCustomNodeCache(ctx, id int64, content, userinfo string, fetchedAt int64) error`
  - `ListCustomNodeEntryOverrides(ctx, customNodeID int64)` / `ListCustomNodeEntryOverridesByIDs(ctx, customNodeIDs []int64)`
  - `UpsertCustomNodeEntryOverride(ctx, customNodeID int64, entryKey, nameOverride, serverOverride string) error` (auto-deletes row when both are empty)
  - `DeleteCustomNodeEntryOverride(ctx, customNodeID int64, entryKey string) error`
- Web routes:
  - `PUT /api/custom-nodes/{id}/nodes/{key}` — set/update per-entry `name` and/or `server` override.
  - `DELETE /api/custom-nodes/{id}/nodes/{key}` — remove override (`204`).

### 3. Contracts
- **Traffic metadata**:
  - Captured from the case-insensitive `Subscription-Userinfo` header on BOTH manual refresh (`handleCustomNodeRefresh`) and render-path lazy fetch (`fetchCustomNodeContent`), canonicalized via `Userinfo.Format()` before writing `cached_userinfo` (unrecognized/invalid header stores `""`).
  - Exposed as `traffic: {upload_bytes, download_bytes, used_bytes, total_bytes, expires_at} | null` on `customNodeDTO` and `customNodeEntriesResponse`. Always `null` for `links` sources or uncached `subscription` sources.
  - Failed upstream refresh keeps prior `cached_content`, `cached_userinfo`, and `fetched_at`; cache invalidation on URL/UA/TLS edit clears `cached_userinfo` alongside `cached_content`/`fetched_at`.
- **Per-entry overrides**:
  - **Core invariant**: `entry_key` is ALWAYS derived from the un-overridden source entry. Overrides never change `entry_key`, so `user_custom_node_entries` whitelists and `nodes.chain_custom_entry_key` bindings survive edits and upstream refreshes.
  - Applies uniformly to both `subscription` and `links` sources across `GET /nodes`, `POST /refresh`, `GET /share` (Clash + rewritten V2 links), public subscriptions (`flag=clash-meta` + `flag=general`, applied **after** original-key whitelist filtering), and external chain sing-box outbounds (`agent_config.go`).
  - `customNodeEntryDTO` returns effective `name` / `server`, original `original_name` / `original_server`, and `has_override`.
  - Setting a field empty or equal to the original value clears that field's override; clearing both deletes the override row. Both `PUT` and `DELETE` call `bumpServersChainingCustomNode`.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| Unauthenticated `PUT`/`DELETE` override | `401 unauthorized` |
| Unknown custom node id, or `key` not present in source's current entries (`PUT`) | `404 not_found` |
| `key` not 64-char lowercase hex | `422 validation` |
| `name` > 128 bytes or contains control char (`< 0x20` or `0x7f`) | `422 validation` |
| `server` > 255 bytes, contains whitespace/control/scheme/path/query/fragment/port (`host:port`), invalid bracketed host, or IPv6 zone (`%eth0`) | `422 validation` |
| Bracketed IPv6 (`[2001:db8::1]`) | accepted → normalized to bare `2001:db8::1` |
| Missing/unparseable `Subscription-Userinfo` header | accepted → `traffic: null` |

### 5. Good/Base/Bad Cases
- Good: overriding `server` to a preferred IPv4/IPv6 while leaving `name` untouched leaves `name_override = ""`, so subsequent upstream renames still appear while the IP override stays pinned and chain servers bump revision.
- Base: empty overrides take the zero-allocation fast path in `ApplyEntryOverrides`, preserving byte-identical subscription output.
- Bad: computing `entry_key` AFTER applying overrides (breaks whitelists and chain exits on every IP edit) or applying overrides BEFORE whitelist filtering in `customSourcesForUser`.

### 6. Tests Required
- `internal/db/migration_custom_node_traffic_overrides_test.go`: upgrade from pre-0020, idempotency, cascade delete, `PRAGMA foreign_key_check`.
- `internal/subscription/userinfo_test.go` & `fetch_test.go`: standard/case-insensitive/scientific-notation/all-zero/invalid headers and header capture on fetch.
- `internal/subscription/override_test.go`: round-trip `RewriteShareURI` → `ParseShareURI` across all supported schemes (`ss` SIP002/plain/legacy, `vless`, `hysteria2`/`hy2`, `anytls`, `http`/`https`, `socks`/`socks5`, `trojan`, `vmess` preserving unknown fields), IPv6, special fragment chars, and non-mutating Clash proxy cloning.
- `internal/repo/custom_nodes_test.go`: `cached_userinfo` store/invalidation and override upsert/auto-delete/batch-list/cascade.
- `internal/web/custom_nodes_entries_test.go` & `custom_nodes_overrides_test.go`: refresh + lazy-fetch traffic capture, failure retention, invalidation clear, validation matrix, survival across refresh, propagation to `/nodes`, `/share`, `clash-meta`/`general` public subscriptions with whitelist intact, and chain outbound + revision bump.

### 7. Wrong vs Correct
#### Wrong
```go
// Applying overrides before whitelist filtering breaks whitelist matching when server changes:
source.Links, source.Proxies = subscription.ApplyEntryOverrides(h.appKey, source.Links, source.Proxies, overrides)
source.Links = filterAllowedLinks(h.appKey, source.Links, allowed)
```
#### Correct
```go
// Filter by ORIGINAL entry_key first, then apply display/server overrides:
source.Links = filterAllowedLinks(h.appKey, source.Links, allowed)
source.Proxies = filterAllowedProxies(h.appKey, source.Proxies, allowed)
source.Links, source.Proxies = subscription.ApplyEntryOverrides(h.appKey, source.Links, source.Proxies, overrides)
```

---

## Scenario: Custom node subscription background auto-refresh

### 1. Scope / Trigger
- Trigger: any change to `custom_nodes.auto_refresh_enabled` / `custom_nodes.auto_refresh_interval_minutes` (migration `0021_custom_nodes_auto_refresh.sql`), `janitor.CustomNodeRefresher`, `repo.UpdateCustomNodeParams` / `ListAutoRefreshCustomNodes`, or `fetchCustomNodeContent` TTL resolution.

### 2. Signatures
- DB:
  - `custom_nodes.auto_refresh_enabled INTEGER NOT NULL DEFAULT 0`
  - `custom_nodes.auto_refresh_interval_minutes INTEGER NOT NULL DEFAULT 360`
- Repo (`internal/repo/custom_nodes.go`):
  - Bounds: `MinCustomNodeAutoRefreshMinutes = 5`, `MaxCustomNodeAutoRefreshMinutes = 43200`, `DefaultCustomNodeAutoRefreshMinutes = 360`.
  - `UpdateCustomNode(ctx, id int64, p UpdateCustomNodeParams) error`
  - `ListAutoRefreshCustomNodes(ctx) ([]CustomNode, error)` (`source_type='subscription' AND status='active' AND auto_refresh_enabled=1`).
- Worker (`internal/janitor/custom_refresh.go`, started from `cmd/panel/main.go`):
  - `NewCustomNodeRefresher(store, appKey, tickInterval, logger)` + `Run(ctx)` + `RefreshDue(ctx)`.

### 3. Contracts
- `POST /api/custom-nodes` & `PUT /api/custom-nodes/{id}` accept optional `auto_refresh_enabled` (bool) and `auto_refresh_interval_minutes` (int `5`–`43200`); `links` sources ignore both and store `false` / `360`.
- Changing `auto_refresh_enabled` or `auto_refresh_interval_minutes` **never** invalidates `cached_content` / `cached_userinfo` / `fetched_at`.
- Render-path TTL alignment (`fetchCustomNodeContent`): when `auto_refresh_enabled=true`, cache freshness uses `auto_refresh_interval_minutes` instead of the default 5-minute `subscription.CacheTTL`; when `false`, preserves the 5-minute lazy fetch.
- Background worker refreshes due active subscription sources, writes `cached_content` + `cached_userinfo` + `fetched_at`, and bumps chained servers' revisions **only when `fetched.Content != cn.CachedContent`**.
- Failed background fetches preserve stale cache/`fetched_at` and record an in-memory backoff keyed by `(id, updated_at)` for the configured interval; editing the node advances `updated_at` and clears the backoff immediately.

### 4. Validation & Error Matrix
| Condition | Result |
|---|---|
| `auto_refresh_interval_minutes < 5` or `> 43200` on `subscription` create/update | `422 validation` |
| `auto_refresh_enabled` / `auto_refresh_interval_minutes` on `links` source | ignored (`false` / `360`) |
| Upstream failure during background tick | logged (redacted), stale cache untouched, backed off for interval |

### 5. Good/Base/Bad Cases
- Good: subscription with `auto_refresh_enabled=true, interval=60` refreshes in background every 60m, serves cache for subscriber pulls within 60m, and only bumps chained server revision when content actually changes.
- Base: legacy/default subscription with `auto_refresh_enabled=false` keeps the exact 5-minute render-path lazy fetch.
- Bad: invalidating cache when toggling auto-refresh, bumping chained server revisions on every unchanged tick, or retrying a broken upstream every minute without backoff.

### 6. Tests Required
- `internal/db/migration_custom_node_auto_refresh_test.go`: pre-0021 upgrade defaults to `(0, 360)` and idempotent re-run.
- `internal/repo/custom_nodes_test.go` (`TestCustomNodeAutoRefreshRepo`): defaults, `ListAutoRefreshCustomNodes` filter, cache preservation on update.
- `internal/janitor/custom_refresh_test.go`: due/not-due/disabled/off filtering, content-diff revision bump vs unchanged no-bump, failure stale-cache retention + backoff + edit reset.
- `internal/web/custom_node_auto_refresh_test.go`: CRUD DTOs, `422` bounds, `links` ignore, cache preservation, and render-path TTL alignment (60m enabled vs 5m disabled).

### 7. Wrong vs Correct
#### Wrong
```go
// Unconditionally bumping server revisions on every background refresh tick:
_ = r.repo.UpdateCustomNodeCache(ctx, cn.ID, fetched.Content, userinfo, now.Unix())
bumpAllChainingServers(ctx, cn.ID) // reloads sing-box even when upstream YAML did not change
```
#### Correct
```go
changed := fetched.Content != cn.CachedContent
_ = r.repo.UpdateCustomNodeCache(ctx, cn.ID, fetched.Content, userinfo, now.Unix())
if changed {
    bumpAllChainingServers(ctx, cn.ID)
}
```
