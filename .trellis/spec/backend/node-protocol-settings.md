# Node Protocol Settings

> Executable contracts for node settings, Reality key generation, and partial updates.

## 1. Scope / Trigger

- Applies whenever an admin node API, protocol setting, sing-box node renderer, or node form changes.
- Node settings contain both public JSON (`nodes.settings`) and encrypted recoverable secrets (`nodes.secret_enc`); changes must preserve both halves consistently.

## 2. Signatures

- `POST /api/nodes/reality-keypair` generates, but does not persist, a Reality keypair and Short ID.
- `POST /api/nodes` creates a complete protocol configuration plus `rate`/`tags` and transactionally bumps the owning Server revision.
- `PUT /api/nodes/{id}` applies a `rate`/`tags`/settings patch and transactionally bumps the owning Server revision.

## 3. Contracts

Reality generation response:

```json
{
  "private_key": "43-character-base64url",
  "public_key": "43-character-base64url",
  "short_id": "16-lowercase-hex-characters"
}
```

- Keys are X25519 32-byte values encoded with unpadded URL-safe Base64.
- Short ID is eight random bytes encoded as lowercase hexadecimal.
- Generation is admin-only, non-persistent, and does not bump a revision.
- `rate` is a positive number (default `1`); `tags` is at most 20 non-empty strings of at most 32 characters.
- `protocol_settings` is the Xboard-style nested object; private material (`vless` `private_key`, TLS `certificate`/`private_key`, server `password`) is AES-GCM encrypted in `secret_enc` and never appears in generic Node DTOs.
- Validated sections (`reality_settings`, `tls`, `bandwidth`, `obfs`) reject unknown keys and deep-merge leaf by leaf. The reserved free-form sections `tls_settings`, `network_settings`, `multiplex`, `utls` (vless) and `obfs_settings` (shadowsocks) are accepted as arbitrary JSON objects, stored verbatim (a supplied section replaces the stored one as a whole), and are inert: the renderer and subscription code never read them, so they never reach agents or subscription output.
- Update `settings` is a **section-wise patch** while the protocol is unchanged: omitted nested public fields and encrypted secret fields retain their stored values. When `PUT /api/nodes/{id}` changes `protocol`, settings are validated from an empty configuration and the previous protocol's public settings and encrypted secrets are discarded. The update saves `protocol`, settings, secrets, and the server revision in one transaction; the node id and user/chain relationships stay intact.

## 4. Validation & Error Matrix

| Condition | Result |
|---|---|
| `rate` not a positive number, or `tags` malformed | `422 validation` |
| Shadowsocks `cipher` missing or unsupported | `422 validation` |
| VLESS `private_key` missing, malformed, or not 32 decoded bytes | `422 validation` |
| VLESS `reality_settings.server_name` empty | `422 validation` |
| VLESS `reality_settings.short_id` odd-length, non-hex, or over 8 bytes | `422 validation` |
| VLESS `reality_settings.public_key` contradicts the derived public key | `422 validation` |
| Hysteria2 `bandwidth.up`/`bandwidth.down` negative, fractional, or not numeric | `422 validation` |
| Hysteria2 `obfs.password` over 64 chars | `422 validation` |
| Hysteria2 `hop_interval` not `start-end`, out of 1-65535, or start > end | `422 validation` |
| Unknown protocol setting key (top-level, or nested inside a validated section) | `422 validation` |
| `ipv6_enabled` true without `ipv6_address`, or `ipv6_address` over 255 characters | `422 validation` |
| Reserved free-form section (`tls_settings`/`network_settings`/`multiplex`/`utls`/`obfs_settings`) containing arbitrary keys | accepted, stored verbatim, inert |
| Reality generation without admin session | `401 unauthorized` |

## 4.2 AnyTLS

- Fourth protocol (`anytls`), reuses the Hysteria2 TLS-certificate pattern: allowlist is `tls.server_name` (plain) + `certificate`/`private_key` (secret) + reserved `password` (secret) + optional `padding_scheme`; hy2-only fields (`bandwidth`/`obfs`/`hop_interval`) and vless fields are rejected.
- TLS validation is shared with Hysteria2 via `validateTLSMaterial` in `internal/web/node_settings.go` (key pair match, validity window, `VerifyHostname`).
- User UUID is the anytls password; sing-box inbound is `type: anytls` with inline PEM `certificate`/`key` split on `\n` (same shape as hy2).
- Subscriptions: `anytls://<uuid>@host:port?sni=<server_name>[&insecure=1]#<name>` URI, Clash `{type: anytls, password, sni, skip-cert-verify: <tls.allow_insecure>, udp: true}`, template placeholder `__ANYTLS_PROXIES__`.
- Requires sing-box >= 1.12 (embedded library is pinned at v1.14.8).
- Adding a new protocol requires a DB migration that rebuilds `nodes` to widen the `protocol` CHECK.

## 4.3 SOCKS5

- Fifth protocol (`socks`), **no protocol settings**: the schema is empty, so `settings` must be `{}` (or omitted) and any supplied key returns `422 validation`; `protocol_settings` stays `{}` and `secret_enc` NULL.
- Credential model A: each user authenticates with sing-box `username = u-<user id>` and `password = <user uuid>`. `singbox.NameForUser(id)` is the single source of the `u-<id>` form, shared by `renderSOCKS` and the subscription renderer; the agent `ConnectionTracker` maps `metadata.User` (the socks username) back to the panel user, so traffic/devices attribute correctly. Relay users keep the `relay-<entry server id>` + `DeriveRelayPassword` convention.
- sing-box inbound: `{type: socks, tag: socks-<id>, listen: "::", listen_port, users:[{username,password}]}`; chain exit outbound mirrors it with `server`/`server_port` + relay `username`/`password` and no TLS.
- Subscriptions: `socks://<base64url("u-<id>:<uuid>")>@host:port#<name>` (SIP002 style) and Clash `{type: socks5, username, password, udp: true}`; template placeholder `__SOCKS_PROXIES__`. The Clash type is `socks5`, unlike the panel/agent protocol string `socks`.
- Adding the protocol required migration `0011_nodes_socks_protocol.sql`, a full `nodes` rebuild widening the `protocol` CHECK to `('shadowsocks','vless','hysteria2','anytls','socks')` and recreating `idx_nodes_server`, the partial unique `idx_nodes_port_active`, and `idx_nodes_chain_node`.
- Subscription rendering signatures take `subscription.User{ID, UUID}` (not a bare UUID string) because socks needs the numeric id while every other protocol uses only the UUID; output for the existing four protocols is byte-identical.

## 4.4 HTTP

- Sixth protocol (`http`), **optional TLS**. Settings schema: optional `tls.server_name` / `tls.allow_insecure` (plain) + secret `certificate` / `private_key` (PEM). An all-empty settings object is a valid plaintext HTTP proxy; a node that requests TLS (non-empty `tls.server_name` or a cert/key) must carry the complete, matching pair and is validated by the shared `validateTLSMaterial` in `internal/web/node_settings.go` (pair match, validity window, `VerifyHostname`). `certificate`/`private_key` are the same `certSet != keySet` pair check as hysteria2/anytls.
- Credential model A, same as socks: `username = u-<id>` (`singbox.NameForUser`) and `password = <user uuid>`; the agent `ConnectionTracker` maps `metadata.User` back to the panel user. Agent credential contract `http-v1` (`agentCredential` in `internal/web/agent_config.go`).
- sing-box inbound `{type:http, tag:http-<id>, listen:"::", listen_port, users:[...]}` plus `tls:{enabled, server_name, certificate:[...], key:[...]}` **only** when server_name + certificate + private_key are all present (same inline-PEM split-on-`\n` shape as anytls); otherwise the inbound is plaintext. Relay users use `relay-<entry server id>` + `DeriveRelayPassword`.
- Chain exit: `renderHTTPOutbound` emits `{type:http, server, server_port, username: relay-<sid>, password: derived}` and attaches `tls` (`{enabled, server_name, certificate|insecure}`) **only** when the exit is a TLS proxy. It must NOT use `chainTLS` (which always enables TLS for hy2/anytls).
- Custom-line converter: `singbox.ProxyToOutbound` maps Clash `type:http` (`httpProxyOutbound`) and `OutboundSupported("http") == true` so an `http` line can be a chain exit (`chain_supported=true`). `ParseShareURI` parses `http`/`https` via `parseHTTPURI`, which guards against subscription URLs by requiring an explicit port and an empty path (bare `/` allowed); `https` or `?tls=1` sets `tls:true`.
- Subscriptions: general `http://u-<id>:<uuid>@host:port[?tls=1&sni=..&allowInsecure=1]#<name>` (plaintext userinfo via `url.UserPassword`, NOT socks' base64url); Clash `{type:http, username, password, udp:true, tls?/sni?/skip-cert-verify?}`; template placeholder `__HTTP_PROXIES__`. Panel/agent/Clash/sing-box all use the protocol string `http` (no `socks` vs `socks5` split).
- Migration `0013_nodes_http_protocol.sql` widens the `nodes.protocol` CHECK to include `http`, rebuilding `nodes` with all 0012 columns (`chain_node_id`, `chain_custom_node_id`, `chain_custom_entry_key`) and recreating `idx_nodes_server`, `idx_nodes_port_active`, `idx_nodes_chain_node`, `idx_nodes_chain_custom_node`.
- UI limitation (same as every protocol): once TLS secrets are stored they cannot be cleared through the form — blank secret fields keep the stored value, so a TLS node cannot be reverted to plaintext from the UI.

## 4.5 Snell

- Seventh protocol (`snell`), **v6-only, multi-user always** (product decision: multi-user is the only mode with per-user traffic attribution; v6 is the only version whose userkey both mihomo (newer cores) and sing-box clients send — a v5 multi-user server is reachable by sing-box clients only, and single-psk loses attribution). No TLS, no obfs (v6 replaces obfs with PSK-derived traffic shaping).
- Settings schema: secret `psk` (required, **12–255 bytes** — sing-box v6 refuses to start otherwise) + plain `mode` (`default|unshaped|unsafe-raw`, optional, default `default`; rendered **only when non-default**, and mirrored verbatim on the chain-exit outbound because v6 mode must match on both ends).
- sing-box inbound: `{type:snell, tag:snell-<id>, listen:"::", listen_port, version:6, psk, users:[...], mode?}`. Multi-user auth is a map lookup on the client-sent userkey (`sing-snell MultiService.authenticate`); sing-box sets `metadata.User = users[].name` and leaves it unset when name is empty (`protocol/snell/inbound.go`) — so `name` is **always** `u-<id>` / `relay-<sid>`. Duplicate userkeys are rejected at startup; user UUIDs (36 chars) and derived relay keys (32 hex) are disjoint and unique by construction. A snell node with no eligible users/relays is skipped by `Render` like socks/http (fail-closed), so sing-box's psk-only open degradation is unreachable from rendered configs.
- Credential model A: `userkey = <user uuid>`; relay user key `DeriveRelayUserkey(appKey, exitNodeID, entryServerID)` = hex(HMAC `relay-cred-v1:userkey:<exit>:<sid>`[:16]) — distinct HMAC domain from `:password:`/`:uuid:` so the three relay credential spaces never collide. Agent credential contract `snell-v1` (`{"contract":"snell-v1","userkey":<uuid>}` in `agentCredential`); a missing case there breaks the whole agent config build, not just snell nodes.
- Chain exit: `renderSnellOutbound` emits `{type:snell, tag:chain-<entryNodeID>, server, server_port, version:6, psk:<exit psk>, userkey:derived, mode:<exit mode>}` — never TLS. Custom-line converter: `OutboundSupported("snell")`; Clash `type:snell` maps psk/version (default 4, accepts 4/6, others error → chain falls back to direct per spec §10)/userkey/mode/reuse, and v4 `obfs-opts` → `obfs_mode`/`obfs_host`.
- Subscriptions: general `snell://<psk>@host:port?version=6&mode=<mode>&userkey=<uuid>#<name>` (the `userkey` query param is a panel extension — no standard snell link format exists); Clash `{type:snell, psk, version:6, userkey, mode, udp:true}`; template placeholder `__SNELL_PROXIES__`; IPv6 `-v6` expansion inherits automatically. **psk necessarily ships in subscriptions** — sing-box multi-user requires every client to hold the server psk (transport key) plus its own userkey (identity). Client compat: sing-box ✓, mihomo newer cores ✓, Surge/Stash ✗ (no userkey support) — surfaced as a form hint.
- Protocol-string addition checklist (verified against `grep '"anytls"'`): repo constants (`repo.ProtocolSnell`), `validProtocols` + hint text, settings schema + `validateProtocolSettings` case, `agentCredential` contract, sing-box constants + inbound/outbound dispatch switches, `OutboundSupported` + converter, subscription renderProxy/URI/placeholder, frontend types/labels/form/filter, `docs/api-contract.md`, migration CHECK, e2e. `ParseShareURI` has no snell branch by design (no standard link format).
- DB convention with no production data: edit the `nodes.protocol` CHECK **in place in every migration that rebuilds `nodes`** — currently 0011, 0013 and **0016 (`entity_identity`), which is the final writer; editing only earlier rebuilds is dead code**. Migration tests that used `snell` as the rejected-protocol sample now use `trojan`.

## 4.1 Extended Hysteria2 Settings (obfs / hop)

Both are **plain settings** (never `secretFields`) and optional everywhere (create + patch):

- `obfs` section `{open, type, password}`: `password` 1-64 chars, `type` empty or `salamander`; when enabled with a password it renders `"obfs": {"type":"salamander","password":...}` in the sing-box inbound and adds `obfs=salamander&obfs-password=` (URI) / `obfs`+`obfs-password` (Clash) to subscriptions.
- `hop_interval`: `start-end` string, 1-65535, start<=end. **Subscription-only** (`mport` URI param, `ports` Clash field) — must never enter the sing-box inbound; server-side NAT redirect is the admin's job.
- VLESS flow is hardcoded to `xtls-rprx-vision`, the Reality handshake target is `reality_settings.server_name:server_port` (default `443`), and `public_key` is derived from `private_key`; configurable client `flow`/`dest` were considered and rejected as unnecessary surface area.
- List/user-side `nodeDTO`s never echo settings; only the admin detail endpoint (`GET /api/nodes/{id}`) echoes public `protocol_settings` as `settings` (secrets never). The edit form therefore shows stored public values as-is and submits them back; secret fields stay "blank = keep current", and there is still no way to clear a once-set field via the UI.


## 5. Good/Base/Bad Cases

- Good: generate a keypair, submit its private key with `reality_settings.server_name`, then copy the public key before closing the form.
- Base: create Hysteria2 with no bandwidth settings; both limits are optional.
- Good update: submit only `reality_settings.short_id`; existing `reality_settings.server_name` and encrypted `private_key` remain unchanged.
- Bad: replace public settings with only the submitted map or clear `secret_enc` when an update omits secret fields.

## 6. Tests Required

- Decode the generated private key, derive its X25519 public key, and assert it equals the response public key.
- Assert generated Short ID decodes to exactly eight bytes.
- Assert generation requires admin authentication and changes neither storage nor Server revision.
- Assert malformed VLESS keys, missing `reality_settings.server_name`, malformed Short IDs, invalid `rate`/`tags`, and invalid Hysteria2 bandwidth return `422 validation`.
- Assert a partial VLESS update retains the encrypted private key and omitted public settings.
- Use valid generated X25519 keys in Web, Agent, and E2E fixtures; placeholder strings are intentionally rejected.

## 7. Wrong vs Correct

### Wrong

```go
plain := parsed
secretFields := map[string]any{}
```

This turns an update into replacement and silently deletes omitted settings and secrets.

### Correct

```go
plain := decodeStoredSettings(currentSettings)
secretFields := decryptStoredSecrets(currentSecret)
mergeValidatedFields(plain, secretFields, parsed)
```

Start from stored values, merge only allowlisted supplied fields, validate the complete result, then persist it.

## 8. Shared nodeDTO Population

- `nodeDTO` is serialized by every node-returning path: `GET /api/nodes`, `GET /api/servers/{id}`, `GET /api/users/{id}/nodes`, and the create/update node responses.
- When a field is added to `nodeDTO` (e.g. `server: {id, name}`), EVERY query path that feeds it must populate it: `ListNodesPage`, `ListNodesByServer`, `ListNodesByIDs`, plus the create/update handlers. A path that skips population emits a zero-value object and silently violates the contract.
- Prefer one shared SELECT helper (join `servers`, shared row scanner) across node list queries instead of per-method inline SQL.
- Regression pattern: handler test asserts the field is present and non-zero for each endpoint family.
- Exception: `nodeDTO.server_status` (`omitempty`) is a **node-list-only** computed field, populated solely by `handleNodeList` from the joined server's effective status (`effectiveServerStatus`). Other paths leave it empty on purpose (they have no server context or already expose the server); do not "fix" the zero value by adding it to every query.

## 9. Optional IPv6 Entry

- `nodes.ipv6_enabled` (INTEGER 0/1) + `nodes.ipv6_address` (TEXT) are a **client-facing** pair: `ipv6_address` mirrors `address` (IPv6 literal or domain, 1-255 chars, never resolved by the panel), and they only affect subscription output, never the sing-box inbound, so no agent/kernel change is involved and traffic stays merged per node (`Pair{UserID, NodeID}`); visit logs distinguish families via `client_ip`.
- `internal/subscription.expandIPv6` is the single place that duplicates a node into `[primary, "{name}-v6"]`; it skips the extra entry when the address is empty or equals `address`. Both `RenderGeneral*` and `RenderClash*` iterate `expandNodes`, so a new subscription format must do the same or it silently drops the IPv6 entry.
- The Clash proxy name must stay unique per rendered entry — the `-v6` suffix is what keeps `expandGroups` correct.
- Adding a column to `nodes` needs `ALTER TABLE ... ADD COLUMN` (no table rebuild) plus an update to every explicit column list: `nodeSelect`, `nodeSelectWithServer`, `insertNodeExec`, `UpdateNodeSpec`, `UpdateNodeAndBump` (both UPDATE branches), `scanNode`, `scanNodeWithServerName`, and `ListSubscriptionNodes`. Missing one shows up as a Scan column-count error or a zero-value field, never as a loud failure.

## 10. Chain Exit Rendering (singbox-render-v2)

- `nodes.chain_node_id` (nullable self-FK) makes a node an **entry** whose inbound traffic is forwarded through a protocol-client outbound to the referenced **exit** node (any server). `Render(appKey, nodes, chains...)` emits one outbound `tag: chain-<entryNodeID>` plus `route.rules: [{inbound:[<entry tag>], outbound:"chain-<id>"}]`; `route.final` stays `direct`, and with no chains the payload is byte-equivalent to v1.
- Relay credentials are **derived, never stored**: exit-side inbounds carry one pseudo user `relay-<entry server id>` per (exit node, entry server) pair; the matching client credential is `DeriveRelaySSPassword` / `DeriveRelayUUID` / `DeriveRelayPassword`. One name per entry server means multiple entries into the same exit never overwrite each other.
- Relay users are deliberately absent from the config's `users` payload, so the agent `ConnectionTracker` (`Table.userID`) never maps them and relay traffic is neither attributed nor reported; entry-side per-user traffic/device counting is unchanged.
- Reality exit: derive the client public key with `singbox.RealityPublicKey` (x25519 stdlib). Shadowsocks 2022 exit: client password must be `CombineSSClientPassword(cipher, serverKey, userKey)`. Hysteria2/AnyTLS exit: pin the stored certificate when present, else set `tls.insecure`.
- **Every Reality client outbound must carry `tls.utls`** (`{enabled:true, fingerprint}` — `renderVLESSOutbound` hardcodes `chrome`; the custom-line `v2rayTLS` path uses the proxy's `client-fingerprint` or `chrome`). It is nested under `tls`, not top-level (sing-box `option.OutboundTLSOptions.UTLS`). sing-box refuses to build a reality client without it: `build sing-box instance: initialize outbound[i]: uTLS is required by reality client`. Schema `Validate` does NOT catch this (it only unmarshals options); the regression guard starts the runtime — `TestEmbeddedSingBoxRuntimeStartsRealityChain` in `internal/e2e` (tagged `integration && with_quic && with_utls`).
- A chain change touches **both** ends: `CreateNodeAndBump` / `UpdateNodeAndBump` / `DeleteNodeAndBump` must bump the owning server, the old and new exit servers, and every server whose nodes chain through the changed node; `DeleteServerCascade` unlinks external entries and bumps them. Cycle detection (`ValidateNodeChain`, self + any depth) is authoritative in the repo; the handler maps it to `422 validation`. Deleting a referenced exit node returns `409 conflict` naming the entries.

### External (custom-entry) chain exit

- `nodes.chain_custom_node_id` (nullable FK to `custom_nodes`) + `nodes.chain_custom_entry_key` (64-hex entry digest, `''` when unset) select a **single line** inside a custom node source as the chain exit. They are mutually exclusive with `chain_node_id` **at the application layer only** (a dual non-null pair returns `422`; the API clears the other target when one is set). The renderer prefers `chain_node_id` if a row somehow carries both.
- The API validates only source existence + `active` status and the key's 64-hex shape — the entry itself is resolved at config-build time and may be absent. `customNodeEntryDTO.chain_supported = singbox.OutboundSupported(type)` drives the form's grey-out.
- `chainExits` resolves the line with **no network IO**: `links` decrypts `content_enc` + `SplitLinkLines`, `subscription` reads `cached_content` via `NormalizeFetchedContent` (empty cache → unavailable). `subscription.ResolveEntries` + `EntryKey` map the stored key to a Clash proxy, then `singbox.ProxyToOutbound` builds the outbound; the `ChainExit.Outbound` field is used verbatim (Render injects `tag: chain-<entryNodeID>` and the route rule, cloning the map). Any miss/parse/conversion failure skips the chain (direct fallback) and never fails config build.
- No relay user is injected on the external server (it is not a panel agent), so this path never touches `injectRelayUsers`; entry-side attribution is unchanged and the exit hop has no panel accounting.
- Revision semantics: a node create/update/delete bumps only the entry node's own server for an external target (there is no managed exit server). A custom-node `PUT` / `POST .../refresh` bumps every server in `ListServersChainingCustomNode`; deleting a source referenced by `ListNodesByCustomChainTarget` returns `409 conflict` naming the entry nodes. `Outbound == nil` keeps the managed/legacy paths byte-identical.
