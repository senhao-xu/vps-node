# API Contract

Single source of truth for Panel Admin API, Panel Agent API, and the Vue frontend. Every later stage must keep this document in sync with the implementation.

## Conventions

- Base URL: Panel origin, e.g. `https://panel.example.com`.
- All request and response bodies are JSON (`Content-Type: application/json`).
- Timestamps use RFC3339 UTC strings such as `2026-09-20T10:00:00Z` unless a field specifies Unix seconds.
- All byte counters are non-negative integers (bytes).
- Unknown fields are ignored; unknown enum values are rejected with `invalid_request`.
- Resource IDs are 64-bit integers serialized as JSON numbers. Live connection IDs and speed task IDs are opaque strings. User, server and node IDs are never reused after deletion; their sequences must account for both live IDs and retained historical IDs.

## Auth Scopes

| Scope  | Mechanism                                              | Applies to      |
| ------ | ------------------------------------------------------ | --------------- |
| admin  | HttpOnly session cookie `panel_session`, SameSite=Lax  | `/api/admin/*`, `/api/users/*`, `/api/groups/*`, `/api/servers/*`, `/api/nodes/*`, `/api/custom-nodes/*`, `/api/connections`, `/api/connections/close`, `/api/visits`, `/api/dashboard`, `/api/events`, `/api/settings` |
| agent  | `Authorization: Bearer <agent_key>`                    | `/api/agent/*`  |

- Admin and Agent APIs share no middleware and no token space.
- Protected requests without credentials return `401` with error code `unauthorized`. Login, first-run setup and the optional public status page allow anonymous requests.
- Admin sessions expire and are refreshed by activity; logout invalidates the session. The `panel_session` cookie is persistent (`Max-Age` = session TTL) and is re-issued on every authenticated response, so it survives browser restarts and slides with the server-side expiry.

## Error Envelope

Every non-2xx response:

```json
{ "error": { "code": "not_found", "message": "user 42 not found" } }
```

| HTTP | code              | Meaning                                   |
| ---- | ----------------- | ----------------------------------------- |
| 400  | `invalid_request` | Malformed body, bad enum, bad pagination  |
| 401  | `unauthorized`    | Missing/invalid session or agent key       |
| 403  | `forbidden`       | Not allowed, including cross-site writes  |
| 404  | `not_found`       | Unknown resource                          |
| 409  | `conflict`        | Unique constraint, duplicate, stale state |
| 409  | `agent_key_unreadable` | GET /api/servers/:id/agent-key: a key exists but cannot be revealed |
| 409  | `server_id_mismatch`   | Heartbeat: the Agent's declared `server_id` is not the key's server |
| 413  | `payload_too_large` | Request over size limit                 |
| 422  | `validation`      | Field-level validation failure            |
| 429  | `rate_limited`    | Too many login or setup attempts          |
| 500  | `internal`        | Unexpected server error                   |

## Pagination

List endpoints accept `?page=` (default 1) and `?page_size=` (default 20, max 100) and return:

```json
{ "items": [], "total": 128, "page": 1, "page_size": 20 }
```

## Enums

- User status: `active`, `disabled`, `expired`.
- Server status: `active`, `disabled`, `offline` (`offline` is computed from heartbeat, not stored by admins).
- Node status: `active`, `disabled`.
- Protocols: `shadowsocks`, `vless`, `trojan`, `vmess`, `naive`, `hysteria2`, `anytls`, `socks`, `http`, `snell`.

A user is **eligible** for a node iff `status = active` AND `expires_at > now` AND (`transfer_enable = 0` OR (`u` + `d`) < `transfer_enable`). Only eligible users authorized on the node's server are included in agent payloads.

---

## GET /api/public/status

The public `/status` page reads this endpoint without a session. It returns `404` while `public_status` is off. When enabled it returns `{at, items}` with the panel's Unix time in seconds and visible, enabled servers only. Each item exposes `name`, `region`, `status`, `uptime` in seconds, `availability` as a 24-hour percentage and `latency_ms` from the latest successful HTTPS probe of an active node in the last day. Availability and latency can be null. The response uses `Cache-Control: no-store`.

# Admin API

## First-run setup

Restrict network access until setup is complete: the first successful caller becomes the administrator. There is no verification code. A configured bootstrap password still creates the first admin at startup and skips web setup.

### GET /api/setup/status

Response `200` (`Cache-Control: no-store`): `{ "required": true }` only if there is no admin and setup has never completed; otherwise `{ "required": false }`. A database error returns `500 internal`, not an invitation to initialize.

### POST /api/setup/initialize

Body: `{ "username": "root", "password": "..." }`. The trimmed username must be 1–128 UTF-8 bytes. Passwords are not trimmed; require at least 8 characters and at most 72 UTF-8 bytes. Blank passwords and known weak defaults (including `change-me`) are rejected. Password confirmation is client-side only.

Response `201`: `{ "admin": { "id": 1, "username": "root" } }` and the same `panel_session` cookie as login. The admin, completion marker and session commit together. Repeated or losing concurrent submissions return `409 conflict` without a cookie. Setup stays closed after logout and restart.

Errors: `400 invalid_request` for malformed JSON or wrong content type, `413 payload_too_large` for bodies over 1 MiB, `422 validation` for invalid credentials, `403 forbidden` for cross-site writes, `429 rate_limited` for excessive attempts from one IP (independent of login), `500 internal` for server failures.

## Auth

### POST /api/admin/login

```json
{ "username": "root", "password": "..." }
```

Response `200`:

```json
{ "admin": { "id": 1, "username": "root" } }
```

Sets `panel_session` cookie. Passwords are stored as hashes; never returned.

### POST /api/admin/logout

Response `200`: `{}`. Invalidates the current session.

### GET /api/admin/me

Response `200`:

```json
{ "admin": { "id": 1, "username": "root" } }
```

## Users

### GET /api/users

Query: `query` (exact match on username, uuid, or token), `status`, `expiry` (`valid`|`expired`), `page`, `page_size`.

Response `200`: paginated list of:

```json
{
  "id": 1001,
  "uuid": "xxxxxxxx-xxxx-...",
  "username": "alice",
  "status": "active",
  "transfer_enable": 1099511627776,
  "u": 100000000000,
  "d": 243597383680,
  "used_bytes": 343597383680,
  "speed_limit": 0,
  "device_limit": 3,
  "online_count": 2,
  "last_online_at": "2026-01-02T00:00:00Z",
  "started_at": "2026-01-01T00:00:00Z",
  "expires_at": "2026-12-01T00:00:00Z",
  "traffic_reset_mode": "monthly_calendar",
  "next_reset_at": "2026-07-01T00:00:00Z",
  "last_reset_at": "2026-06-01T00:00:00Z",
  "reset_count": 5,
  "node_count": 3,
  "group_ids": [1],
  "traffic_source": "custom",
  "created_at": "2026-01-01T00:00:00Z"
}
```

User responses and `status` filters treat active users whose `expires_at` has passed as expired. Disabled accounts retain their disabled status. Extending an expired account's validity restores access subject to its other limits.

`username` is required, globally unique, 1–64 chars from `[A-Za-z0-9_.-]`. `token` is never listed. `transfer_enable = 0` means unlimited. `used_bytes` is a derived convenience equal to `u + d`. `speed_limit` is in Mbps (`0` = unlimited). `device_limit` bounds distinct concurrent source IPs per user (`0` = unlimited). `online_count` reflects the current distinct source IPs reported by agents; `last_online_at` is the most recent report time. `node_count` is the count of effective authorized nodes (`direct ∪ group`). `group_ids` lists the permission group IDs the user belongs to (at most one).

`traffic_source` is `custom` (default; the four traffic fields are the user's own values) or `group` (the four traffic fields are a materialized copy of the owning permission group's template and are refreshed whenever that template changes or the membership moves). Editing any of `transfer_enable`, `speed_limit`, `device_limit` or `traffic_reset_mode` on the user switches the source back to `custom`.

`traffic_reset_mode` schedules automatic traffic resets: `none` (default), `monthly_calendar` (1st of the month 00:00 UTC), `monthly_anniversary` (the `started_at` day-of-month, clamped to shorter months; falls back to the creation day when `started_at` is empty), or `yearly` (January 1st 00:00 UTC). When `next_reset_at` falls due, the panel clears `u`/`d` within about a minute and pushes `next_reset_at` forward (from the sweep instant, so missed periods are not replayed), and increments `reset_count`/`last_reset_at`. The reset bumps the revisions of the user's servers only when it brings a quota-exhausted user back (`transfer_enable > 0` and `u + d >= transfer_enable` before the reset), because that is the only case where the agent user list changes. `reset_count` and `last_reset_at` cover automatic and manual resets alike. Only `active` users are reset automatically; a user reactivated with an overdue schedule is reset on the next sweep. Traffic history (`traffic_records`) is never touched. Agents report traffic in batches, so traffic generated just before a boundary but applied after the reset is counted against the new window (about a minute at most).

### POST /api/users

```json
{
  "username": "alice",
  "transfer_enable": 1099511627776,
  "speed_limit": 0,
  "device_limit": 3,
  "traffic_reset_mode": "monthly_calendar",
  "started_at": "2026-01-01T00:00:00Z",
  "expires_at": "2026-12-01T00:00:00Z",
  "node_ids": [1, 2],
  "group_ids": [1]
}
```

`username` is required: missing/empty or invalid format → `422 validation`; already taken → `409 conflict`. `transfer_enable`, `speed_limit` and `device_limit` default to `0` and must be `>= 0`. `traffic_reset_mode` defaults to `none` (`null` or empty also means `none`); unknown values → `422 validation`. `traffic_source` defaults to `group` when `group_ids` is non-empty and `custom` otherwise; `group` requires exactly one group and cannot be combined with explicit `transfer_enable`/`speed_limit`/`device_limit`/`traffic_reset_mode` (`422 validation`) — a `group`-source user is materialized from the group template in the same transaction. Panel generates `uuid` and `token`. Response `201`: full user DTO plus `token` (the only time the plaintext token is returned).

### GET /api/users/:id

Response `200`: user DTO (no token) plus `remaining_bytes` and `used_percent`.

### PUT /api/users/:id

Partial update; included fields are applied:

```json
{ "username": "alice2", "status": "active", "transfer_enable": 214748364800, "speed_limit": 100, "device_limit": 5, "traffic_reset_mode": "none", "started_at": "...", "expires_at": "..." }
```

Optional `username` change follows the same validation as create (format → `422 validation`, taken by another user → `409 conflict`; keeping the user's own value is allowed). Changing `username` does not bump server revisions. `expires_at: null` clears expiry. Setting `expires_at` in the past or `status: "expired"` marks the user expired. Setting `traffic_reset_mode` (same enum as create; `null` resets it to `none`; unknown values → `422 validation`) or changing `started_at` recomputes `next_reset_at` from now — `none` clears it. Re-sending an unchanged mode or `started_at` leaves the schedule untouched, so a due-but-unswept reset is never skipped. Setting `traffic_source` to `"group"` re-materializes the owning group's template immediately (requires exactly one group; combining it with explicit quota/speed/device/reset fields → `422 validation`, switching to it bumps the user's server revisions); setting `"custom"` detaches the user from the template, and so does editing any template-covered field. Response `200`: updated DTO.

### DELETE /api/users/:id

Response `200`: `{}`. Transactionally removes user and `user_nodes` rows. Agent removes runtime config on next sync.

### POST /api/users/:id/reset-token (deprecated)

Legacy user token rotation kept for API/schema backwards compatibility. Subscription links and the public usage page use `user_subscriptions` tokens (`POST /api/users/:id/subscription/rotate`). Response `200`: `{ "token": "new-plaintext-token" }`.

### POST /api/users/:id/reset-traffic

Response `200`: user DTO with `u = 0`, `d = 0`, `reset_count` incremented and `last_reset_at = now`. A `next_reset_at` that is already overdue advances to the next boundary, so the automatic sweep does not clear the counters again; a future schedule is left untouched (a manual reset is a mid-cycle top-up, not a schedule change). Server revisions are bumped only when the user was quota-exhausted, same as an automatic reset.

### POST /api/users/:id/expire-now

Response `200`: user DTO with `expires_at = now` (status becomes `expired`).

### POST /api/users/batch-preview and POST /api/nodes/batch-preview

Both admin routes accept `ids` (up to 500 unique IDs) and `action` (`active`, `disabled` or `delete`). Nodes also accept `rate`. Users also accept `extend`, `reset-traffic` and `group` with an optional `group_id` (null clears membership).

The response includes `impact` with related user, node, server, group and ruleset IDs in `users`, `nodes`, `servers`, `groups` and `rules`. Empty lists may be null. `lost` lists usernames losing their last eligible managed node or active custom source. The preview considers grants before client-specific filtering. `skipped` includes node IDs and reasons, `missing` lists missing IDs and `unchanged` counts matching status or membership. User previews include `used` bytes, `unlimited` (no expiry) and `group_managed` counts.

Top-level `connections` counts matching sessions in available snapshots. `waiting` and `partial` count servers awaiting snapshots or with missing or truncated data. Preview requests activate live reporting and roll back all simulated changes. Confirmed actions use the existing batch routes and current database state.

### POST /api/nodes/batch-status

Accepts `ids` (1–500 distinct node IDs) and `status` (`active` or `disabled`). The response counts only actual status changes in `updated`. Nodes already in the requested state contribute to the preview's `unchanged` count and do not trigger a server revision bump. The response lists conflicts in `skipped` and unknown IDs in `missing_ids`.

### POST /api/users/batch-status

Admin endpoint. Body:

```json
{ "ids": [1001, 1002], "status": "active" }
```

`ids` is required, deduplicated, and capped at 500 distinct entries per request (empty → `422 validation`, more than 500 → `422 validation`); `status` must be `active` or `disabled` (other values, including `expired`, → `400 invalid_request`). In one transaction only existing users whose current status differs from the requested `status` get `status` + `updated_at` updated, and the revision of every server holding an effective grant (direct `user_nodes` ∪ permission group) to such a changed user is bumped exactly once per server, so agents resync on the next poll. Users already in the requested status are left untouched (no write and no revision bump), matching the preview's `users`, `servers` and `unchanged`. `updated` counts the distinct existing users whose status actually changed (so a mixed selection counts only those changed, and an already-matching selection counts `0`). Ids that match no user are ignored and reported. Response `200`:

```json
{ "updated": 2, "missing_ids": [1003] }
```

`missing_ids` is `[]` when every id existed. Eligibility is computed at read time, so disabled users drop out of agent payloads and subscriptions (`403`) with no extra step.

### POST /api/users/batch-delete

Admin endpoint. Body:

```json
{ "ids": [1001, 1002] }
```

Same `ids` validation as batch-status (required, deduplicated, ≤ 500, else `422 validation`). In one transaction this performs exactly what `DELETE /api/users/:id` does per user: effective grants are read first, the users row is deleted (cascading `user_nodes`, `user_groups`, `user_subscriptions`, `online_devices`, `user_custom_nodes`, `user_custom_node_entries`; `traffic_records` are retained), and each affected server's revision is bumped exactly once. Ids that match no user are reported. Response `200`:

```json
{ "deleted": 2, "missing_ids": [1003] }
```

## User ↔ Node Authorization

### GET /api/users/:id/nodes

Response `200`:

```json
{ "node_ids": [1, 2, 5], "group_node_ids": [3], "nodes": [ { "id": 1, "name": "HK-01", "server_id": 1, "protocol": "vless", "port": 443, "status": "active" } ] }
```

`node_ids` are the direct per-user grants (editable via `PUT`). `group_node_ids` are nodes inherited from the user's permission groups (read-only here; edit the group or group membership instead).

### PUT /api/users/:id/nodes

Full-set replacement of **direct** grants (group-inherited grants are untouched):

```json
{ "node_ids": [1, 2, 5] }
```

Response `200`: same shape as GET. Idempotent; duplicates in `node_ids` do not create duplicate relations. Unknown `node_id` → `422 validation`. An unchanged save writes and bumps nothing; any change bumps only the servers owning the added or removed nodes. Devices the user still holds on a node that just lost its **last** grant path are removed and the user's `online_count` is refreshed in the same transaction (see [User Devices](#get-apiusersiddevices)).

### GET /api/nodes/:id/users

Response `200`: `{ "user_ids": [1], "group_user_ids": [2], "users": [ ... ] }`. `user_ids` are direct grants; `group_user_ids` are users reaching the node via a permission group (read-only here).

### PUT /api/nodes/:id/users

Node-dimension diff update of **direct** grants: `{ "user_ids": [1, 3] }`. Response `200`: same shape as GET. Users removed from the node lose their device rows on it in the same transaction unless a group still grants it (see [User Devices](#get-apiusersiddevices)).

## Permission Groups

Permission groups bundle managed nodes and custom-node sources. A user may belong to multiple groups (`user_groups`), and effective authorization across agent config, eligibility, subscriptions, telemetry and counts is `direct ∪ group`.

A group can restrict each granted custom-node source to specific lines (`custom_node_entries`, mirroring the per-user entry whitelist): the absence of whitelist rows for a `(group, source)` pair means **all entries**. At subscription render time a source granted through any group follows the group scope only — the direct per-user whitelist of the same source is ignored. If **any** granting group leaves the source unrestricted (no whitelist rows), the source is fully allowed (the unrestricted grant wins over restricting ones); otherwise the effective whitelist is the **union** of the restricting groups' whitelists. Sources granted only directly keep their direct whitelist. Entry changes never bump server revisions (custom nodes never reach agent config).

### GET /api/groups

Response `200`: `{ "items": [ GroupDTO, ... ] }`, where `GroupDTO` is:

```json
{
  "id": 1,
  "name": "VIP",
  "description": "All HK & JP nodes",
  "node_ids": [1, 2],
  "custom_node_ids": [3],
  "custom_node_entries": [ { "custom_node_id": 3, "entry_keys": ["e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"] } ],
  "transfer_enable": 1099511627776,
  "traffic_reset_mode": "monthly_calendar",
  "speed_limit": 100,
  "device_limit": 3,
  "user_count": 5,
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:00:00Z"
}
```

`custom_node_entries` echoes the per-source entry whitelist; only sources with a **non-empty** whitelist are listed (`entry_keys` sorted), so an absent source means "all entries".

`transfer_enable` / `traffic_reset_mode` / `speed_limit` / `device_limit` are the group's **traffic template** (`0` = unlimited, `none` = no reset). Members whose user `traffic_source` is `group` follow this template: changing any of the four fields re-materializes them in the same transaction (members whose quota-depletion state flipped get their server revisions bumped), and joining/leaving/deleting materializes or rolls them back to the defaults. Members with `traffic_source=custom` are never touched.

### POST /api/groups

```json
{ "name": "VIP", "description": "...", "node_ids": [1, 2], "custom_node_ids": [3], "custom_node_entries": [ { "custom_node_id": 3, "entry_keys": ["e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"] } ], "transfer_enable": 1099511627776, "traffic_reset_mode": "monthly_calendar", "speed_limit": 100, "device_limit": 3 }
```

`name` is required (1–64 chars, unique → `409 conflict`); `description` optional (max 256 chars). Unknown `node_id` or `custom_node_id` → `422 validation`; disabled nodes/sources are allowed for pre-provisioning (runtime read paths filter them). `custom_node_entries` is optional and mirrors the user-side validation: every `custom_node_id` it references must also appear in `custom_node_ids` and every `entry_key` must be a 64-char lowercase hex digest, otherwise `422 validation`; duplicates and blank keys are dropped, and an empty `entry_keys` array means "all entries". The four traffic-template fields default to `0`/`none` and must be `>= 0` with the same reset-mode enum as users; unknown reset modes → `422 validation`. Response `201`: `GroupDTO`.

### GET /api/groups/:id

Response `200`: `GroupDTO`.

### PUT /api/groups/:id

Full update with the same body as create. `node_ids` and `custom_node_ids` must be present in the body (pass `[]` to clear); an omitted field is `400 invalid_request`, matching the other full-set authorization PUTs. `custom_node_entries` stays optional: omitting it clears every entry whitelist (each granted source then means "all entries"), while the grant sets themselves are replaced as usual. The traffic-template fields are part of the full body (`0`/`none` when omitted). If the group has members, every server owning an added or removed **node** gets its revision bumped atomically — entry whitelist changes never bump, while a **traffic-template change** re-materializes every `traffic_source=group` member in the same transaction and bumps the servers of members whose quota-depletion state flipped. Removing a **node** also drops, in the same transaction, members' device rows on it that no other grant path covers (see [User Devices](#get-apiusersiddevices)). Response `200`: `GroupDTO`.

### DELETE /api/groups/:id

Response `204`. Deletes the group (cascading grants and memberships); if it had members, bumps the revisions of servers owning its nodes. Direct per-user grants are untouched. Devices of former members on nodes that no longer have any grant path for them are removed in the same transaction (see [User Devices](#get-apiusersiddevices)).

### GET /api/groups/:id/users

Response `200`: `{ "user_ids": [1, 2], "users": [ UserDTO, ... ] }`.

### PUT /api/groups/:id/users

Group-dimension diff update: `{ "user_ids": [1, 2] }`. Unknown `user_id` → `422 validation`. A user that still belongs to another group cannot be added here (one group per user) → `409 conflict`. Removed members following the group template (`traffic_source=group`) roll back to the defaults in the same transaction, and their device rows on nodes they no longer reach are removed (see [User Devices](#get-apiusersiddevices)). If membership changed, bumps revisions of servers owning the group's nodes. Response `200`: same shape as GET.

### GET /api/users/:id/groups

Response `200`: `{ "group_ids": [1], "groups": [ GroupDTO, ... ] }` (at most one entry since a user belongs to at most one group).

### PUT /api/users/:id/groups

User-dimension full replacement: `{ "group_ids": [1] }` — a user belongs to **at most one** permission group; more than one entry → `422 validation`. Unknown `group_id` → `422 validation`; unknown user → `404 not_found` (checked first). Bumps revisions of the servers owning nodes granted by the groups whose membership actually changed (custom-node-only groups never bump). No-op saves write nothing. A `traffic_source=group` user re-materializes the new group's template on switch, or rolls back to the defaults (`0`/`none`/`custom`) when leaving without a replacement. Devices the user keeps on nodes no longer granted by any path are removed in the same transaction (see [User Devices](#get-apiusersiddevices)). Response `200`: same shape as GET.

## User Devices / Traffic / Visits

### GET /api/users/:id/devices

Response `200`:

```json
{ "items": [ { "node_id": 1, "server_id": 1, "ip": "1.2.3.4", "online": 3, "last_seen_at": "..." } ] }
```

Rows are the current source IPs a user is connected from per `(user, node)`, as last reported by agents. Updated Agents report `online` separately for each `(user, node, IP)`. Older Agents report one count per user/node pair, repeated across its IPs. `online_count` on the user DTO equals the number of **distinct** source IPs across these rows, so one client IP connected through several nodes counts once.

Revocation is immediate: whenever a change to direct grants, group nodes or group memberships leaves a user without any grant path (`direct ∪ group`) to a node they hold a device row on, the panel deletes that row and refreshes the user's `online_count` in the same transaction as the grant change. The device therefore stops counting against `device_limit` and disappears from other servers' `peer_device_ips` without waiting for the next agent snapshot. Rows the user still reaches through another path (a second direct grant or the group) are kept; node disable/deletion and server disable/deletion clear their rows as before.

### GET /api/users/:id/traffic

Query: `from`, `to`, `bucket` (`minute`|`hour`|`day`, default `day`). When `from` and `to` are both provided (span ≤ 2928 buckets), missing buckets inside the range are zero-filled — see [GET /api/dashboard/traffic](#get-apidashboardtraffic).

Response `200`:

```json
{ "total_upload_bytes": 123, "total_download_bytes": 456, "series": [ { "bucket_start": "...", "upload_bytes": 1, "download_bytes": 2 } ] }
```

### GET /api/users/:id/visits

Paginated visited-sites records for one user. Query: `node_id`, `host`, `service`, `from`, `to`, `page`, `page_size`. `service` filters by built-in service key exactly as on [GET /api/visits](#get-apivisits). Response `200`: pagination envelope `{ items, total, page, page_size }` of visit DTOs (see [Visits](#visits)). `404 not_found` when the user does not exist.

## Visits

Visited-sites records are reported by agents (see [POST /api/agent/visits](#post-apiagentvisits)) and retained per the visit settings. All admin visit endpoints return RFC3339 `created_at` and the common pagination envelope.

Visit DTO:

```json
{
  "id": 42,
  "user_id": 1001, "username": "user-1",
  "node_id": 1, "node_name": "HK-SS",
  "server_id": 1, "server_name": "HK",
  "dest_host": "example.com", "dest_port": 443,
  "network": "tcp", "client_ip": "1.2.3.4",
  "upload": 1024, "download": 4096,
  "created_at": "2026-09-22T10:00:00Z"
}
```

`upload`/`download` are the connection's final byte counters: each visit is
generated when the connection closes, so the record carries the bytes
transferred over that connection's lifetime. Connections recorded before this
field existed (or pre-upgrade agents) report `0`, which UIs display as no
traffic.

`service` / `service_key` are optional and present only when `dest_host` is an
IP inside a range of the panel's built-in service table; domains and every
other IP omit both fields:

```json
{ "dest_host": "149.154.167.51", "service": "Telegram", "service_key": "telegram" }
```

`service` is the display name, `service_key` the stable key. Keys and names:
`telegram` (Telegram), `google` (Google), `netflix` (Netflix), `facebook`
(Meta (Facebook)), `twitter` (X (Twitter)), `cloudflare` (Cloudflare CDN) and
`private` (内网: private, loopback, link-local, ULA and CGNAT ranges). The
label names the network that announces the IP, not a website — a CDN or cloud
IP is attributed to the network operator. The table is embedded in the panel
binary, never fetched at runtime, and an IP is matched by its longest prefix.

### GET /api/visits

Global visited-sites list. Query: `user_id`, `server_id`, `node_id`, `host` (case-insensitive substring), `client_ip` (substring), `service`, `from`, `to`, `page`, `page_size`. Response `200`: pagination envelope of visit DTOs, newest first.

`service=<service_key>` keeps only the records whose `dest_host` lies inside that service's ranges (see the Visit DTO above). It is ANDed with every other filter, an unknown key → `400 invalid_request`, and a scope that holds no record of the service returns an empty page (`items: []`, `total: 0`) rather than the unfiltered list. All three visit list endpoints — this one, `GET /api/users/:id/visits` and `GET /api/servers/:id/visits` — apply it identically.

### GET /api/visits/top

Most-visited hosts aggregated per UTC day over the last `days` (default `7`, clamped to `1..365`), for `user_id`/`server_id`/`node_id`/`host` filters. `limit` (default `20`, clamped to `1..200`) caps the rows. `metric` selects the ranking: `hits` (default) orders by connection count, `traffic` orders by `upload + download` bytes; any other value → `400 invalid_request`. Response `200`: pagination envelope whose `items` are `{ "dest_host": "example.com", "hits": 12, "upload": 1024, "download": 4096, "total": 5120 }` ordered by the selected metric descending then host ascending; `total` (`upload + download`) is always present regardless of the metric.

Rows whose `dest_host` is an IP inside a built-in service range (see the Visit DTO) are merged into one row per service, alongside the unlisted IPs and domains that keep one row each:

```json
{ "dest_host": "service:telegram", "service": "Telegram", "service_key": "telegram", "hosts": ["149.154.167.51", "91.108.16.1", "2001:b28:f23d::5"], "hits": 30, "upload": 2048, "download": 8192, "total": 10240 }
```

`dest_host` of a merged row is the placeholder `service:<service_key>`, a stable key distinct from any hostname or IP — display `service` instead. `hosts` lists the member IPs in rank order (by the selected metric descending, ties by `dest_host` ascending); `hits`, `upload`, `download` and `total` are the sums over the members. Merged and plain rows are ranked together by the selected metric descending, ties broken by `dest_host` ascending, and `limit` caps the result.

The merge is approximate: it only combines the top 200 aggregated rows (the repository limit) before `limit` is applied, so an IP of the service that ranks below that cut-off is not folded into the merged row. This endpoint does not filter by `service`: a known key has no effect on the ranking, and an unknown key → `400 invalid_request`.

## Live connections

### GET /api/connections

Optional positive `server_id`, `node_id` and `user_id` filters restrict the response. Reading starts or renews a 15-second request for detail on the relevant online servers. The response contains `items` plus counts of servers `waiting` for a snapshot, `unavailable` for live reporting and `truncated` at 1,000 entries. Sessions include `id`, `server_id`, `server`, `node_id`, `node`, `user_id`, `username`, `ip`, `network`, `host`, `port`, `started`, `active`, `upload`, `download` and `closing`. Times are Unix seconds and byte counters are cumulative for that connection. The host and port are hidden when visit collection is disabled.

### POST /api/connections/close

Send `{"items":[{"server_id":1,"id":"<session ID>"}]}` with 1–10,000 selections. The panel queues only IDs in a recent snapshot from that server. The `202` response contains `queued`. Each command expires after 15 seconds. Clients may reconnect with new IDs.

## Servers

### GET /api/servers

Response `200`: paginated list of:

```json
{
  "id": 1,
  "name": "HK-01",
  "notes": "provider note",
  "public_visible": true,
  "offline_notify": false,
  "ip": "103.21.244.18",
  "ipv6": "2001:db8::1",
  "observed_ip": "103.21.244.18",
  "region": "HK",
  "price_cents": 3500,
  "price_currency": "USD",
  "traffic_limit_bytes": 1073741824000,
  "traffic_used_bytes": 50358493184,
  "traffic_accounting": "max",
  "traffic_reset_day": 1,
  "monthly_upload_bytes": 123456,
  "monthly_download_bytes": 654321,
  "monthly_used_bytes": 654321,
  "billing_cycle": "monthly",
  "expires_at": "2026-12-31T23:59:59Z",
  "sort_order": 1,
  "status": "active",
  "cpu_percent": 23.5,
  "memory_percent": 52.1,
  "disk_percent": 41.0,
  "uptime_seconds": 123456,
  "agent_version": "v1.2.2",
  "panel_version": "v1.2.3",
  "agent_outdated": false,
  "last_seen_at": "...",
  "last_apply_error": "",
  "node_count": 4,
  "online_users": 32,
  "created_at": "..."
}
```

Server DTOs include `revision`, nullable `applied_revision`, `config_generation_mismatch`, `last_sync_at` (Unix seconds or zero), `last_sync_error`, `agent_stopped` and `config_status`. States are `unknown`, `offline`, `pending`, `applied`, `sync_error`, `apply_error` and `disabled`. A disabled server with `agent_stopped: true` has acknowledged the stop. Recent live reports add `activity` with `tcp`, `udp` and optional `network` carrying `tx` and `rx` in bytes/s and one-minute `load`.

`panel_version` is the serving panel's build version (injected at build time); `"dev"` or an empty string means the version is unknown. It is present on every server DTO (list, detail, create, update).

`agent_outdated` is true when the server's Agent runs other Agent code than this panel build. Both binaries embed a digest of the Agent code (`deploy/agent-digest.sh`: everything compiled into panel-agent plus `go.mod`/`go.sum`) and the Agent reports it as heartbeat `digest`; the panel compares the two instead of the version strings, so an Agent image that was not rebuilt for a panel-only release is not outdated although its `agent_version` differs from `panel_version`. Agents that do not report a digest are compared by build version, as before. The flag is `false` for a panel with an unknown build version (`"dev"`/empty) and until the Agent's first heartbeat in the current panel process.

List/detail `agent_update` (optional): `{ "eligible": false, "reason": "已有更新任务", "state": "downloading" }`. `reason`, `state` and `error` are optional; states are `queued`, `downloading`, `restarting`, `success`, `failed`, `rolled_back`, `cancelled`. `eligible` requires a live, enabled server with a capable Agent that runs other Agent code than the panel (same rule as `agent_outdated`), an available signed bundle for its architecture, and no pending task. Build identifiers are compared exactly, not by version order.

### POST /api/servers/agent-updates

Admin only. `{ "ids": [1, 2], "target_version": "v1.2.3" }` confirms the panel build displayed at submission. `202 { "queued": 1, "skipped": 1 }` counts distinct IDs. Unknown/ineligible servers are skipped. `422` for an empty target or anything other than 1–500 distinct positive IDs, `409` if the target changed or none are eligible. Up to five active tasks per panel, ten minutes per wave. Failure cancels that submission's undispatched tasks. The in-memory queue and latest status are not backed up; panel restart or restore clears them. No config revision change. Disabling/removing the server or rotating its key invalidates pending work; this cannot revoke an already downloaded program.

### POST /api/servers

```json
{ "name": "HK-01", "ip": "103.21.244.18", "region": "HK", "price_cents": 3500, "price_currency": "USD", "traffic_limit_bytes": 1073741824000, "expires_at": "2026-12-31T23:59:59Z" }
```

Server creation and updates accept `hy2_backend` with values `auto` (default), `nftables`, `iptables`, or `manual`. Changing it bumps the server revision. Manual mode leaves forwarding to the administrator for all nodes on this server. Server responses and the server reference in node details include the backend and optional `hy2_status` from the latest heartbeat. Server details also return the expected `hy2_rules` when present.

All inventory fields are optional. Empty IP, IPv6 and region mean unspecified; zero traffic limit means unlimited; empty expiry means no expiry. Price is stored in minor currency units. `billing_cycle` is one of `monthly`, `quarterly`, `semiannual`, `yearly`, or `one_time`. `traffic_accounting` is `max` or `sum`, and `traffic_reset_day` is `1..31` with short months clamped to their last day. `traffic_used_bytes` is a read-only lifetime counter. Monthly fields are computed from durable daily totals in the active UTC billing window. Detailed traffic retention and row caps do not reduce these totals. Upgrade backfills available history; traffic already purged before the upgrade cannot be recovered. Lists are ordered by `sort_order`, then id. `public_visible` controls inclusion on the public page and `offline_notify` opts the server into configured offline notifications. `last_apply_error` is the most recent config-apply failure message reported by the agent's heartbeat; empty string means the last apply succeeded.

Response `201`: server DTO plus `agent_key`, the plaintext Agent Key issued automatically on creation. `status` starts as `active`. The key uses the same mechanism as `POST /api/servers/:id/agent-key/reset` and can be read back via `GET /api/servers/:id/agent-key`. No server revision is bumped (identity is not runtime config).

### PUT /api/servers/order

Body: `{ "ids": [2, 1, 3] }`, containing every current server id exactly once in the desired order. Response `200`: `{}`. Invalid or duplicate ids return `422 validation`.

### GET /api/servers/:id

Response `200`: server DTO plus `revision`, `agent: { id, version, last_seen_at, connected_at }`, `nodes: [node DTO]` and `public_ip_refreshed_at`. The DTO also carries `panel_version` (see [GET /api/servers](#get-apiservers)).

`public_ip_refreshed_at` is an RFC3339 UTC timestamp with nanosecond precision (e.g. `2026-09-20T10:00:00.123456789Z`), or `null` until the agent reports a completed on-demand refresh (see [POST /api/servers/:id/public-ip/refresh](#post-apiserversidpublic-iprefresh)) in the current panel process. It is kept in panel memory and returns to `null` after a panel restart. Detail only: the list endpoint does not include it.

The Agent's `connected_at` records the first observed heartbeat in its current continuous session. A process change or gap exceeding the offline threshold starts a new session. The value is null before the first sample.

### GET /api/servers/:id/monitor

`range` accepts `1h`, `24h` (default) and `7d`, using 1-minute, 10-minute and hourly averages respectively. Returns `from`, `to`, `points`, `availability` and `outages`. A point includes `at`, `cpu`, `memory`, `disk`, `load`, `tx`, `rx`, `tcp` and `udp`. Optional metrics may be null. A heartbeat covers the following offline threshold. Availability is the covered percentage of the observed window and is null before any measurable interval. Outages use `start` and `end` in Unix seconds. Local samples have seven-day retention.

### GET /api/servers/:id/visits

Paginated visited-sites records for all nodes of one server. Query: `user_id`, `node_id`, `host`, `service`, `from`, `to`, `page`, `page_size`. `service` filters by built-in service key exactly as on [GET /api/visits](#get-apivisits). Response `200`: pagination envelope of visit DTOs. `404 not_found` when the server does not exist.

### GET /api/servers/:id/traffic

Traffic totals and bucketed series for one server (same shape and query as [GET /api/users/:id/traffic](#get-apiusersidtraffic), restricted to records reported by that server's agent). `404 not_found` when the server does not exist.

### PUT /api/servers/:id

```json
{ "name": "HK-01", "status": "active" }
```

Response `200`: server DTO. Setting `status: "disabled"` makes the config endpoint return `403 forbidden`. Updated Agents stop the proxy, clear managed forwarding and continue heartbeats. Re-enabling the server triggers a full config poll.

`PUT /api/servers/:id` also accepts partial updates to `notes`, `public_visible`, `offline_notify`, `ip`, `ipv6`, `region`, `traffic_accounting`, `traffic_reset_day`, `price_cents`, `price_currency`, `billing_cycle`, `traffic_limit_bytes`, and `expires_at` (RFC3339; empty string clears it). Inventory changes are persisted with the server and returned in list/detail responses.

### DELETE /api/servers/:id

Response `200`: `{}`. Panel marks the server deleted, removes agent, nodes, `user_nodes` referencing its nodes and its online devices; affected users’ online counts are refreshed in the same transaction. Traffic records are retained until retention cleanup. Nodes on other servers chaining into this server's nodes are unlinked (`chain_node_id` cleared) and their servers' revisions are bumped.

### GET /api/servers/:id/agent-key

Returns the long-lived Agent Key of the server. Response `200`: `{ "agent_key": "<plaintext>" }`. The key is stored as a SHA-256 hash for authentication and encrypted with the panel `app_key` for reveal. Reading never rotates the key. Two `409` responses are distinguished by code, because they call for different actions:

- `409 conflict` — the server has no agent binding yet. This is the **only** response that means "no key"; a client may offer a first-time generate.
- `409 agent_key_unreadable` — a key exists (it keeps authenticating) but cannot be decrypted for display. Only a reset replaces it; a first-time generate is refused with `409 conflict`.

Any other failure (`5xx`, transport error) says nothing about whether a key exists and must not be treated as "no key". `404 not_found` when the server does not exist.

### POST /api/servers/:id/agent-key

Issues the server's **first** Agent Key. No request body. Response `200`: `{ "agent_key": "<plaintext>" }`. If the server already holds a key the panel answers `409 conflict` and keeps it: this endpoint never replaces a live key, so a client that could not read the key (or two concurrent first-time generates) cannot invalidate a running Agent. The existence check is part of the write, so concurrent calls succeed exactly once. No server revision is bumped (identity is not runtime config). `404 not_found` when the server does not exist.

### POST /api/servers/:id/agent-key/reset

Replaces the server's Agent Key, issuing the first one when none exists. No request body. Response `200`: `{ "agent_key": "<plaintext>" }`. The previous key is invalid immediately, so the Agent's config must be updated after a reset; clients confirm the action explicitly. The panel also drops the in-memory reports (live sessions, hopping, update progress) of the Agent that used the old key. No server revision is bumped. `404 not_found` when the server does not exist.

Clients that predate the reset endpoint called `POST /api/servers/:id/agent-key` to reset; against this panel such a call is refused with `409 conflict` and the existing key stays valid. Panels from before the split answered plain `409 conflict` for an undecryptable key as well; they still expose the server's `agent` row whenever a key exists, so a client can treat "409 conflict without an agent row" as the only sign that no key was generated.

### POST /api/servers/:id/public-ip/refresh

Queues an on-demand refresh of the server's observed public addresses: the agent re-probes its public IPv4 and IPv6 and reports them with an immediate heartbeat, instead of waiting for its probe cache to expire. No request body. Response `202`: `{ "queued": true }`.

The request is held in panel memory and delivered exactly once, in the response to the agent's next heartbeat (see `refresh_public_ip` under [POST /api/agent/heartbeat](#post-apiagentheartbeat)). It stays queued until delivered, so an offline agent performs the refresh on its first heartbeat after reconnecting. While a request is waiting, further requests return `409 conflict`; `404 not_found` when the server does not exist. Only `observed_ip` / `observed_ipv6` change: the admin-managed `ip` / `ipv6` fields and `server_revision` are never touched, and a failed re-probe keeps the last confirmed addresses. Agents that predate the field ignore the instruction and their heartbeat is unaffected. Queued requests are lost when the panel restarts; request again.

### POST /api/servers/:id/detections/:type/run

Queues a detection run for the server's agent. `type` is `ip`, `unlock`, `back_route`, or `sni`.

```json
{ "params": { "source": "ip.net.coffee" } }
```

`params` is optional. For `ip` runs `params.source` must be one of `ip.net.coffee` (the default when omitted), `ip-api.com`, `ippure.com`, or `ip2location.io`; any other value → `422 validation`, unknown keys are ignored. For `unlock` and `back_route` runs there are no parameters: an empty body or `{}`/`{"params":{}}` is accepted and any extra keys inside `params` are ignored without validation. For `sni` runs `params.hosts` is an optional array of 1–32 candidate domain names (plain hostnames, no schemes/ports/wildcards/IPs; duplicates are folded, invalid values → `422 validation`); when omitted the panel builds the pool from the region-keyed candidate table using the server's latest detected IP country, falling back to the global pool when no country is known.

Response `201`: `{ "id": 42, "type": "ip", "state": "pending", "error": "", "params": { "source": "ip.net.coffee" }, "requested_at": "...", "started_at": null, "finished_at": null }`. Creating a run bumps the server's `detection_epoch` so the agent picks the run up within one heartbeat cycle; it never bumps `server_revision` (detections are not runtime config). Disabled servers may still run detections (detection is read-only probing). Errors: `404 not_found` when the server does not exist; `409 conflict` when the same type already has an unfinished (`pending`/`running`) run.

### GET /api/servers/:id/detections

Detection overview for one server: the recent runs plus the latest stored snapshots per type. Response `200`:

```json
{
  "epoch": 7,
  "runs": [
    { "id": 42, "type": "ip", "state": "completed", "error": "", "params": { "source": "ip.net.coffee" }, "requested_at": "...", "started_at": "...", "finished_at": "..." }
  ],
  "ip": [
    { "source": "ip.net.coffee", "ip": "203.0.113.7", "asn": "AS4837", "as_org": "CHINA UNICOM Backbone", "country": "CN", "city": "Shanghai", "ip_type": "isp", "native": "native", "latitude": 31.22, "longitude": 121.45, "detected_at": "..." }
  ],
  "unlock": [
    { "platform": "netflix", "status": "true", "region": "US", "detected_at": "..." }
  ],
  "back_route": [
    { "city": "shanghai", "telecom": "CN2 GIA", "unicom": "9929", "mobile": "CMIN2", "detected_at": "..." }
  ],
  "sni": [
    { "host": "www.sony.jp", "status": "ok", "tls_version": "TLSv1.3", "alpn": "h2", "http_status": 200, "redirect_host": "", "cdn": "Akamai", "notes": "", "rtt_ms": 23.4, "detected_at": "..." }
  ]
}
```

- `runs` holds the 10 most recent runs, newest first; `state` is `pending` | `running` | `completed` | `failed`.
- `ip` holds one snapshot per data source (ordered by source name); `ip_version` is always `v4` today and omitted from the snapshot shape.
- `unlock` holds one snapshot per platform (ordered by platform name). `platform` is one of `netflix`, `disney`, `youtube_premium`, `chatgpt`, `claude`, `gemini`; `status` is `true` (available) | `false` (unavailable) | `reject` (restricted, e.g. original-content-only) | `unknown` (probe failed); `region` is a country code or empty (the agent uppercases it where the upstream source reports lowercase). `detected_at` is an RFC3339 timestamp or `null` when no probe has been recorded.
- `back_route` holds one snapshot per city in the fixed order `shanghai`, `beijing`, `guangzhou`; `city` is one of those three values, and `telecom`/`unicom`/`mobile` are the detected line types (`CN2 GIA`/`CN2 GT`/`CTGGIA`/`163`, `9929`/`4837`/`10099`, `CMIN2`/`CMI Basic`/`CMI`), `未知` when a mobile hop in the shared CMI/CMIN2 prefix range has no resolved ASN, `回程不可见` when the probe ran clean but no hop of that carrier's network was visible, or `检测失败` when every target IP for that carrier failed at the tool level.
- `sni` holds one snapshot per probed REALITY target host (ordered `ok` → `warn` → `fail`, then by ascending `rtt_ms`); `status` is `ok` | `warn` | `fail`, `cdn` one of `Direct` | `CF` | `Akamai` | `Fastly` | `CloudFront` | `EntCDN` (empty when the HTTP stage did not run), `redirect_host` non-empty only for cross-host redirects, `notes` explains a `warn`/`fail` verdict, and `detected_at` is an RFC3339 timestamp or `null`. The ranked `ok` entries are recommended REALITY `server_name` values for this server.
- `404 not_found` when the server does not exist. Requires an admin session.

## Nodes

### GET /api/nodes

Query (all optional, combinable): `server_id` (exact match), `protocol` (`shadowsocks|vless|trojan|vmess|naive|hysteria2|anytls|socks|http|snell`), `status` (`active|disabled`), `q` (case-insensitive substring match on node name), plus `page` / `page_size`. Invalid enum values return `400 invalid_request`. Paginated node DTOs:

```json
{ "id": 1, "server_id": 1, "address": "hk01.example.com", "ipv6_enabled": false, "ipv6_address": "", "name": "HK-SS", "protocol": "shadowsocks", "sni": "", "port": 8388, "rate": 1, "tags": [], "status": "active", "server": { "id": 1, "name": "HK-1", "ip": "103.21.244.18", "ipv6": "2001:db8::1", "observed_ip": "103.21.244.18" }, "routing_ruleset": { "id": 1, "name": "cn-direct-ai-warp", "enabled": true }, "created_at": "..." }
```

Every node DTO carries `server: { id, name, ip, ipv6, observed_ip }` referencing its owning server. The address fields let the admin node list label the server's configured or observed IPv4/IPv6 families even when the node connection address is a domain. `address` is the user-facing connection host used to render subscriptions. `sni` is the safe display value extracted from `reality_settings.server_name`, `tls_settings.server_name` or `tls.server_name` without exposing protocol secrets. `rate` is the traffic multiplier (default `1`) and `tags` is a string array. `ipv6_enabled` (default `false`) advertises an extra IPv6 entry in subscriptions and `ipv6_address` is its connection host (an IPv6 literal or a domain resolving to AAAA); when empty or disabled the subscription renders only `address`. `routing_ruleset` is the display-only reference to the node's **effective traffic-split policy** (see Routing Rulesets): the first enabled ruleset in position order containing the node. It is omitted when the node belongs to no enabled ruleset (direct routing). Nodes no longer carry per-node exit fields — exits live entirely in routing rulesets. Nodes are transparent to subscriptions (only the node itself is rendered).

Protocol secrets are never exposed.

### POST /api/nodes

```json
{ "server_id": 1, "address": "hk01.example.com", "ipv6_enabled": true, "ipv6_address": "2001:db8::1", "name": "HK-SS", "protocol": "shadowsocks", "sni": "", "port": 8388, "rate": 1.5, "tags": ["hk"], "settings": { "cipher": "2022-blake3-aes-128-gcm" } }
```

`address` is required (1-255 characters). Node names are not unique per server (a copied node keeps its source name), but `port` must be unique among the server's `active` nodes; a duplicate active port returns `409 conflict`. `rate` is an optional positive traffic multiplier (default `1`); `tags` is an optional array of at most 20 non-empty strings of at most 32 characters. Invalid values return `422 validation`. `ipv6_enabled` is optional (default `false`); `ipv6_address` accepts a host of at most 255 characters (IPv6 literal or domain, mirroring `address`), and enabling it without an address returns `422 validation`.

Panel validates `settings` against a per-protocol allowlist. Unknown fields in validated sections return `422 validation`. The panel stores public fields in `nodes.protocol_settings` and encrypts private material. Only public fields appear in the response. VLESS `multiplex` and `utls` and Shadowsocks `obfs_settings` are reserved JSON objects.

For VLESS, Trojan and VMess, `network` defaults to `tcp`. WebSocket (`ws`) and VLESS `httpupgrade` accept `network_settings.path` (default `/`) and optional `network_settings.host`. A path starts with `/` and contains up to 1024 bytes without spaces, query strings, fragments or percent escapes. For `grpc`, supply `network_settings.service_name` (1–128 ASCII letters, digits, underscores, dots or hyphens). Certificate-based TLS requires a matching PEM `certificate` and `private_key` covering the configured server name.

- `shadowsocks`: required `cipher` (one of `2022-blake3-aes-128-gcm`, `2022-blake3-aes-256-gcm`); optional `obfs`, `obfs_settings`, `plugin`, `plugin_opts`; optional secret `password` (server password, otherwise derived).
- `vless` selects its security layer with integer `tls`. The default `2` enables Reality and requires a 32-byte base64url X25519 `private_key` plus `reality_settings.server_name`. Optional fields include `reality_settings.server_port` (default 443), `short_id` (up to 16 hex digits in pairs) and `allow_insecure`. Panel derives `reality_settings.public_key` and rejects a conflicting key. Mode `1` uses the PEM pair, `tls_settings.server_name` and optional `tls_settings.allow_insecure`. Mode `0` uses plaintext. TCP with Reality uses Vision automatically. TCP with certificate TLS accepts optional `flow: "xtls-rprx-vision"`. All other combinations require an empty or omitted flow.
- `trojan` requires the PEM pair and `tls.server_name`. Optional `tls.allow_insecure` controls client certificate verification. Each user's UUID is their password.
- `vmess` uses the user UUID, `alterId: 0` and `cipher: auto`. Omit TLS for plaintext or supply the PEM pair and `tls.server_name` with optional `tls.allow_insecure`.
- `naive` requires the PEM pair and `tls.server_name`. Choose `network: "tcp"` for HTTPS (default) or `"udp"` for QUIC. Clients must trust the certificate. Each user authenticates with `u-<user id>` and their UUID as password. General subscriptions and previews use `naive+https://` or `naive+quic://`. Clash Meta exports skip NaiveProxy entries. Upgrade the entry Agent before using a NaiveProxy chain exit. Its share links use `network: tcp|udp` in parsed proxy mappings.
- `hysteria2`: required secret `certificate`/`private_key` (matching PEM pair covering `tls.server_name`) and `tls.server_name`; optional secret `password`, `version` (integer, must be `2`), `bandwidth{up,down}` (non-negative integers), `obfs{open,type,password}` (`type` empty or `salamander`, `password` at most 64 characters), `tls.allow_insecure`, `hop_interval` (a `start-end` port range within 1–65535), and `hop_mode`. Existing ranges default to `manual` and publish immediately. For Agent-managed forwarding use `custom` with a range, or `auto` with an empty range to allocate 1000 ports. Retain the assigned range on edits. Send `{"hop_mode":"manual","hop_interval":""}` to disable hopping. Conflicts with active ranges or node ports return `409`. Subscriptions and share links use the primary port until the Agent confirms the matching managed rule.
- `anytls`: required secret `certificate`/`private_key` (matching PEM pair covering `tls.server_name`) and `tls.server_name`; optional secret `password`, `tls.allow_insecure`, and `padding_scheme` (string or array of strings).
- `socks`: no protocol settings — `settings` must be `{}` (or omitted) and any supplied key returns `422 validation`. Each authorized user authenticates on the inbound with `username = u-<user id>` and `password = <user uuid>`; the sing-box inbound type is `socks` and the shared link scheme/Clash type are `socks` / `socks5`.
- `http`: optional TLS — a plaintext HTTP proxy accepts `{}` (or omitted); supplying TLS requires `tls.server_name` together with the secret `certificate`/`private_key` (matching PEM pair covering `tls.server_name`, validated exactly like hysteria2/anytls), plus optional `tls.allow_insecure` (client-side only). Supplying only a server name, only part of the pair, or a mismatched pair returns `422 validation`. Each authorized user authenticates with `username = u-<user id>` and `password = <user uuid>`; the sing-box inbound / Clash proxy type are both `http`. Once TLS is enabled it cannot be reverted to plaintext through the UI (blank secret fields keep the stored value).
- `snell`: Snell **v6 only, multi-user always on**. Required secret `psk` (12-255 characters, AES-GCM encrypted at rest, never echoed); optional plain `mode` (`default|unshaped|unsafe-raw`, default `default`, only rendered when non-default). No TLS/obfs fields. The sing-box inbound renders `version: 6`, the `psk`, and a named `users` array — each authorized user as `{name: "u-<user id>", userkey: "<user uuid>"}` and one relay pseudo user `{name: "relay-<entry server id>", userkey: <derived>}` per chaining entry server (traffic attribution uses `users[].name`; an inbound with no users at all degrades to shared-psk mode). The chain-exit outbound mirrors `psk`/`mode` with the derived `userkey` and carries no TLS. Client compatibility: mihomo needs a recent core (v6 `userkey`); Surge/Stash cannot use multi-user snell; sing-box-family clients work. Subscriptions render `snell://<psk>@host:port?version=6&mode=<mode>&userkey=<user uuid>#<name>` (`userkey` is a panel extension, not a standard parameter) and Clash `{type: snell, psk, version: 6, userkey, mode, udp: true}`; template placeholder `__SNELL_PROXIES__`.

Response `201`: node DTO.

Managed SS2022 ChaCha is rejected because the embedded runtime does not support its multi-user mode. Existing managed ChaCha nodes require an explicit cipher correction; secrets are never silently changed. External/custom-node ChaCha conversion remains supported.

### POST /api/nodes/reality-keypair

Admin-only generation of a Reality X25519 keypair and eight-byte Short ID. The operation is non-persistent and does not bump any server revision. Response `200`:

```json
{
  "private_key": "base64url-without-padding",
  "public_key": "base64url-without-padding",
  "short_id": "0123456789abcdef"
}
```

Submit the private key through `POST /api/nodes` when creating a VLESS Reality node. The derived public key appears in the node detail under `settings.reality_settings.public_key`.

### GET /api/nodes/:id

Response `200`: node DTO plus `user_count`, `online_users`, `server: { id, name }`, and `settings` — the node's public `protocol_settings` object (`{}` when unset). `settings` echoes only public configuration; secret material (vless `private_key`, TLS `certificate`/`private_key`, server `password`) is encrypted at rest and never echoed. Note that hysteria2 `obfs.password` is a public setting and is included. List endpoints (`GET /api/nodes`, user-scoped node lists) never include `settings`.

### GET /api/nodes/:id/traffic

Accepts the same time and bucket parameters as `GET /api/dashboard/traffic` and returns the traffic series for this node across all users.

### GET, POST, PUT /api/nodes/:id/health

Admin GET returns the node's health policy and last result. POST queues an immediate check. PUT replaces the policy, for example `{"interval_minutes":5,"fail_after":3,"recover_after":2,"auto_hide":true,"notify":true}`. The interval ranges from 0 (manual only, default) to 1440 minutes. Thresholds range from 1 to 20. Automatic subscription removal requires periodic checks. Notifications use the panel's configured channel.

The panel checks the primary public endpoint using TCP, TLS or QUIC. Consecutive failed checks set `down` and consecutive successes clear it. Only `auto_hide && down` excludes a node from new subscriptions. `streak` is negative for failures. `checked_at` and `due` use Unix seconds, with 0 for unset and 1 for immediately queued. `loss` is an optional IPv4 ICMP percentage, independent of availability. `week` and `month` give sample success percentages for 7 and 30 days. `history` contains up to 100 recent samples. Node lists include a `health` summary when configured. Monitoring state is local to this panel.

Removing a certificate from the vault detaches its `cert_id` reference. Nodes retain their local certificate, private key, health state and subscription visibility.

### GET, POST, PUT /api/nodes/:id/speed

GET reads the current test. POST queues an immediate test on an enabled node with a live Agent. Duplicate requests return `409`. PUT saves `{"interval_hours":6}`. Valid values are 0 (manual only) through 168. All return `state` (`idle`, `queued`, `running`, `timeout` or `done`), `interval_hours`, `next_at`, `started_at`, `finished_at` in Unix seconds (zero when unset) and the optional latest `result`. A manual request expires after five minutes in the queue. A claimed task expires after 60 seconds.

The result contains `id`, average `latency_ms` for successful HTTPS probes, `failures` out of five, `bytes_per_second` for a 4 MiB download and optional `error`. HTTPS uses the live inbound's routing policy to reach Cloudflare. Optional `icmp_lost` counts lost replies out of five direct IPv4 ICMP probes to 1.1.1.1. The Agent omits this field if it cannot send the probes.

### PUT /api/nodes/:id

Partial update of `address`, `ipv6_enabled`, `ipv6_address`, `name`, `protocol`, `port`, `rate`, `tags`, `settings`, `status`. Omitted `protocol` keeps the current protocol. Changing it validates `settings` as a fresh configuration for the new protocol and discards all settings and encrypted secrets from the old protocol; required new-protocol fields must be supplied. The node id, user assignments, and routing ruleset bindings are retained (bindings live in routing rulesets and are managed there, not here). When the protocol is unchanged, settings are merged section by section; omitted public fields and secrets remain unchanged, and `certificate`/`private_key` must be replaced as a pair. Changing VLESS security mode clears the previous security settings and secrets. Provide the credentials for the new mode in the same request. A Reality VLESS node (`tls` `2` or omitted) rejects `tls_settings` with `422 validation`. Changing transport clears previous transport options and flow. For VMess, send `{"tls":{"server_name":""}}` without a PEM pair to disable TLS. A supplied object section (`tls_settings` in TLS mode, `network_settings`/`multiplex`/`utls`/`obfs_settings`) replaces its stored value as a whole. Response `200`: node DTO. Changes bump the owning server revision plus every server owning a node bound to an enabled ruleset that references this node as a managed exit (its outbound re-renders). Enabling a node whose port is already used by an active node on the same server returns `409 conflict`.

### POST /api/nodes/:id/copy

Duplicates a node verbatim onto the same server: name, address, `ipv6_enabled`, `ipv6_address`, port, protocol, `protocol_settings` and encrypted secrets are copied as-is. The copy starts `disabled` so it may temporarily reuse the source port; enabling it later requires freeing the port (enforced by the partial unique index on `(server_id, port)` for active nodes). Response `201`: the new node DTO. Bumps the server revision.

### GET /api/nodes/:id/share

Read-only preview of one node's share link(s) for a chosen user. Query: `user_id` (required, an existing user id; missing or unknown → `422 validation`). Response `200`: `{ "node_id": 1, "user_id": 2, "authorized": true, "links": ["ss://...", "vless://..."] }`. `links` are built with the user's credentials exactly as the general subscription renderer does (per-user SS password derivation, user UUID for vless/vmess/trojan/hysteria2/anytls, `u-<id>` + UUID for socks/http/naive, psk + user UUID userkey for snell), and include the IPv6 variant when the node advertises one. `authorized` reports whether the user is currently authorized on the node, so the UI can warn about a link that would not connect (the preview is still returned). A node missing required TLS settings or using an unsupported protocol returns `422 validation`. This endpoint never echoes stored secret material beyond the derived credentials.

### DELETE /api/nodes/:id

Response `200`: `{}`. Removes `user_nodes` for this node (routing ruleset bindings cascade with it); bumps server revision so agents drop the service. A node that is still referenced as a managed routing exit cannot be deleted: `DELETE` returns `409 conflict`; retarget the referencing rulesets first.

## Routing Rulesets

Standalone ordered traffic-split policies (分流规则). Each ruleset binds inbound nodes and routes their traffic through ordered rules; a node's **effective policy** is the first enabled ruleset in position order containing it, and unbound nodes route directly (`route.final = direct`). Rule exits resolve to five target kinds: `direct`, a `managed` node (relay-credentialed protocol-client outbound), a `custom` line (pre-built outbound from a custom node source's stored content — no network IO), the server's own `warp` tunnel (the account bound to the traffic's server via `/api/warp-accounts`; no per-exit account parameter), or `reject` (rule-level only: the node refuses matching connections; the rule renders `action: reject` and no outbound or endpoint, so a reject rule is never an exit target — it does not enter the exit projection, cycle detection, reference protection, or the exit-node revision bump surface). `default_exit` accepts the four egress kinds only, never `reject`. WARP unavailability (no bound account, paused, revoked, corrupt) fail-closes WARP-targeted rules with `action: reject` — never a direct fallback — while direct rules stay active. Unresolvable managed/custom targets skip their rules so the next rule, the default exit, or `direct` takes over. A stored custom line that is present but cannot be converted (for example NaiveProxy with certificate verification disabled) fail-closes its matching rules and default route with `action: reject`. Ordering is unchanged: rules are evaluated top-down and the first matching rule wins, so a reject rule placed after a broader rule that already matches the same traffic never takes effect. Rendered configs keep the standard sing-box shape; the renderer contract version is `singbox-render-v4`.

### GET /api/routing-rulesets

Response `200`: `{ "items": [ruleset] }`, ordered by `position`, then `id`:

```json
{
  "id": 1, "name": "cn-direct-ai-warp", "enabled": true, "position": 0,
  "node_ids": [3, 7],
  "default_exit": { "type": "warp" },
  "rules": [
    { "exit": { "type": "reject" }, "rule_sets": [], "domains_suffix": ["ads.example.com"], "geoip": [], "ip_cidr": [], "ip_is_private": false },
    { "exit": { "type": "managed", "node_id": 5 }, "rule_sets": ["openai"], "domains_suffix": [], "geoip": [], "ip_cidr": [], "ip_is_private": false },
    { "exit": { "type": "custom", "custom_node_id": 2, "entry_key": "<64-hex>" }, "rule_sets": ["netflix"], "domains_suffix": ["example.com"], "geoip": [], "ip_cidr": ["10.0.0.0/8"], "ip_is_private": true }
  ],
  "created_at": "...", "updated_at": "..."
}
```

Matchers (`rule_sets` geosite presets, `geoip` country codes, `domains_suffix`, `ip_cidr`, `ip_is_private`) are OR-ed within a rule and validated against the same allowlists the former per-node egress policy used (12 geosite + 6 geoip presets; at most 32 rules; at least one matcher per rule; lower-cased presets; masked CIDRs). `default_exit` supports the four egress kinds `direct`, `managed`, `custom` and `warp`; a `default_exit` of `{"type":"reject"}` returns `422 validation`. Rule exits additionally accept `reject`, which carries no target fields — `{"type":"reject","node_id":…}`, `custom_node_id` or `entry_key` return `422 validation` — and follows the same matcher constraints as every other rule. Unknown presets/fields, malformed domains or CIDRs and matcher-less rules return `422 validation`.

### POST /api/routing-rulesets

Body: `{ "name", "enabled"?, "node_ids"?, "default_exit", "rules"? }`. `name` is required (1-128 characters); `node_ids` entries must reference existing nodes (disabled nodes are allowed — pre-provisioning); exit targets are validated for existence and status (`managed` node and `custom` source must exist and be `active`, `422 validation` otherwise). A ruleset that would close a routing loop (its managed exits reach one of its own bound nodes through enabled rulesets, any depth) returns `422 validation`. Response `201`: the ruleset DTO. Creation bumps the bound nodes' servers and the managed exit targets' servers (relay pseudo users appear on the exit inbounds).

### GET /api/routing-rulesets/:id

Response `200`: the ruleset DTO. Unknown id → `404 not_found`.

### PUT /api/routing-rulesets/:id

Full replace of `name`, `enabled`, `node_ids`, `default_exit`, `rules` (same validation as create; cycle checks re-run in the write transaction). Response `200`: the DTO. Bumps the union of the old and new bound servers and managed exit target servers.

### PUT /api/routing-rulesets/order

Body: `{ "ids": [<ruleset id>] }` — list order assigns positions. Ordering decides which ruleset wins for nodes bound to several, so every bound node's server is bumped. Empty list → `422 validation`; unknown id → `404 not_found`.

### DELETE /api/routing-rulesets/:id

Response `200`: `{}`. Bindings cascade (the nodes fall back to direct) and the affected servers are bumped. Deleting a ruleset never dangles references: exits point from rulesets at nodes/sources, never the other way.

## WARP Accounts

Admin-managed Cloudflare WARP (WireGuard) tunnel accounts, bound at the **server level**: one server holds at most one account (partial unique index; binding a second returns `409 conflict`), so a machine never runs two tunnels with the same credentials concurrently (Cloudflare kicks competing sessions). Routing rulesets exit through the account bound to the traffic's own server (see Routing Rulesets). Tunnel secrets (`private_key`, `access_token`, `license_key`) are AES-GCM encrypted at rest in `secret_enc` and never echoed; every other field is public. Deleting a server releases its account back to the pool unbound.

### GET /api/warp-accounts

Response `200`: `{ "items": [account] }`, ordered by id:

```json
{ "id": 1, "name": "warp-exit-1", "device_id": "", "reserved": "1,2,3", "address_v4": "172.16.0.2/32", "address_v6": "2606:4700:110:8b36::1/128", "peer_public_key": "bmXOC+…", "endpoint": "engage.cloudflareclient.com", "endpoint_port": 2408, "status": "active", "has_license": false, "server_id": null, "probe": null, "probe_run": null, "created_at": "...", "updated_at": "..." }
```

`reserved` is the comma-separated Cloudflare `client_id` bytes (rendered into the wireguard peer's `reserved` array; empty means the profile carried none and the tunnel may not connect). `server_id` is the server the account is bound to (null = free pool account). `has_license` reports a stored WARP+ license key without revealing it.

### POST /api/warp-accounts/register

Registers a Cloudflare WARP device on the admin's click (an anonymous device registration, the same call the 1.1.1.1 app makes — clicking the button surfaces acceptance of [Cloudflare's application terms](https://www.cloudflare.com/application/terms/)). Body: `{ "name": "warp-exit-1", "server_id": 1, "license_key": "…" }` (`name` and `server_id` required — the account is born bound to its machine; unknown server → `422 validation`, a server that already holds an account → `409 conflict`).

Flow: the panel generates a wireguard key pair, registers the device (HTTP 429 from `/reg` is retried twice with 3s/9s backoff, then `422 validation` names the rate limit), attaches the license key when supplied, and stores the account. The registration request constants (API version path, user agent, `CF-Client-Version` header) rotate across Cloudflare app releases; they default to the last wgcf-compatible values and can be overridden via the `warp_api_params` setting (JSON `{"api_version":…,"user_agent":…,"cf_client_version":…}`). Requests imitate the Android app with wgcf v2.3.0's TLS 1.2 ClientHello spec (the build that stopped Cloudflare from answering 429 to ordinary Go ClientHellos).

Response `201`: the account DTO, plus `license_error` (non-empty when the WARP+ key was refused — the account persists as free tier and the reason surfaces here). Errors: `422 validation` for a malformed name; Cloudflare API failures pass through as their status with the API's message (secrets never appear in it).

### POST /api/warp-accounts

Manual creation (the wgcf-import path, and the fallback when live registration is rate-limited).

Body (explicit fields win over parsed profile values):

```json
{ "name": "warp-exit-1", "server_id": 1, "profile": "[Interface]\nPrivateKey = …\n…", "private_key": "…", "access_token": "…", "license_key": "…", "client_id": "base64", "reserved": "1,2,3", "address_v4": "172.16.0.2/32", "address_v6": "2606:4700:110:8b36::1/128", "peer_public_key": "…", "endpoint": "engage.cloudflareclient.com", "endpoint_port": 2408 }
```

`name` is required (1-128 characters) and `server_id` is required (the machine the tunnel runs on; unknown → `422 validation`, occupied → `409 conflict`). `profile`, when non-empty, is parsed as a wgcf profile — either `wgcf-profile.conf` (WireGuard INI; carries no `client_id`) or `wgcf-identity.json` (carries `client_id`, from which the reserved bytes are derived). `private_key` (base64 of 32 bytes) is required and validated; `peer_public_key` likewise when present; `reserved` is comma-separated bytes 0-255; `address_v4`/`address_v6` must be CIDR form; `endpoint` must be a hostname or IP; `endpoint_port` defaults to 2408 for parsed profiles and 0 (rendered as 2408) otherwise. Response `201`: the account DTO.

### PUT /api/warp-accounts/:id

Partial update of `name`, `device_id`, `private_key`, `access_token`, `license_key`, `client_id`, `reserved`, `address_v4`, `address_v6`, `peer_public_key`, `endpoint`, `endpoint_port`, `status` (`active` | `paused` | `revoked`), `server_id` (tri-state: omitted keeps the binding, `null` releases back to the pool, a positive id rebinds — occupied server → `409 conflict`). Omitted secret fields keep their stored values. Response `200`: the account DTO. Any change bumps the bound (old and new, on rebind) server revisions (the tunnel reaches agents through rendered configs). `status: paused` fail-closes WARP-targeted traffic by design.

### DELETE /api/warp-accounts/:id

Response `200`: `{}`. Deletion **cascades**: a bound account needs no release step — the row is removed and the server it was bound to is bumped in the same transaction, so that agent's next config drops the tunnel and WARP-targeted rules on that machine fail-close (`action: reject`, never a direct fallback). Unknown id → `404 not_found`.

### GET /api/warp-settings

Registration request constants (the `/reg` path segment and app headers Cloudflare rotates across releases). Response `200`: `{ "params": { "api_version": "v0a5641", "user_agent": "1.1.1.1/6.38.9-5641 (Android 16.0.0)", "cf_client_version": "a-6.38.9-5641" }, "defaults": {...}, "customised": false, "api_url": "...", "tos_url": "...", "rate_limit_note": "..." }`. `params` always carries the effective (fallback-filled) values; `customised` tells whether an override is stored.

### PUT /api/warp-settings

Stores an override (settings key `warp_api_params`). Body `{ "api_version": "…", "user_agent": "…", "cf_client_version": "…" }`; empty fields fall back to defaults, and an all-empty body resets to the built-in values. `api_version` must match `^v[0-9a-z]{2,20}$`; header values must be printable ASCII, 1-200 characters → otherwise `422 validation`. Response `200`: `{ "params": {...} }`.

## Custom Nodes

Admin-managed external nodes merged into subscription output. They never carry
traffic/device statistics. Individual lines may also serve as a routing ruleset's **custom exit**
(the rule carries `{type: "custom", custom_node_id, entry_key}`): the entry agent dials the external
server directly with the line's own credentials, so no relay user is injected and the exit hop is
outside panel accounting. Adding/updating/removing such a reference keeps the source's own content
untouched; while a ruleset references it, source deletion returns `409 conflict`, source `PUT` bumps
every server bound to the referencing ruleset and source `refresh` bumps them when the upstream content
actually changed (write + bump share one transaction).

### GET /api/custom-nodes

Response `200`:

```json
{ "items": [ { "id": 1, "name": "airport-A", "source_type": "links", "user_agent": "", "insecure_skip_verify": false, "auto_refresh_enabled": false, "auto_refresh_interval_minutes": 360, "status": "active", "has_cache": false, "fetched_at": null, "traffic": null, "created_at": "...", "updated_at": "..." } ] }
```

`content` is never echoed by the list; use `GET /api/custom-nodes/:id/content` to prefill the edit form. `has_cache` / `fetched_at` describe the cached upstream payload for
`subscription`-type entries (refreshed with a 5-minute TTL at render time when `auto_refresh_enabled=false`, or aligned to `auto_refresh_interval_minutes` and proactively refreshed by the background worker when `auto_refresh_enabled=true`; a failed fetch falls
back to the last cache, otherwise the entry is skipped). `traffic` carries the upstream
`Subscription-Userinfo` summary (`{ "upload_bytes", "download_bytes", "used_bytes", "total_bytes", "expires_at" }`) captured alongside the cached payload for `subscription` sources, or `null` when absent/unparseable or for `links` sources (`total_bytes=0` means unlimited; `expires_at=null` means no expiry). `user_agent` is the upstream request
header for `subscription` entries; an empty value means the built-in default
(`clash-verge/v2.0.0`). `insecure_skip_verify` disables TLS certificate verification for the
upstream fetch (self-signed upstreams). `auto_refresh_enabled` (default `false`) and `auto_refresh_interval_minutes` (range `5`–`43200`, default `360`) configure background auto-refresh for active `subscription` entries. For `links` entries, `user_agent` is always `""`, `insecure_skip_verify` and `auto_refresh_enabled` are `false`, and `auto_refresh_interval_minutes` is `360`.

### POST /api/custom-nodes

```json
{ "name": "airport-A", "source_type": "links", "content": "ss://...\nvless://..." }
```

`source_type` is `links` (one share URI per line; supported schemes `ss`/`vless`/`hysteria2`/`anytls`/`http`/`https`/`trojan`/`vmess`/`naive+https`/`naive+quic`) or `subscription` (an `http(s)` URL, fetched server-side with a 5s timeout, 1 MiB cap and at most 3 redirects). `subscription` entries may set `user_agent` (empty/omitted = default `clash-verge/v2.0.0`), `insecure_skip_verify` (boolean, default `false`; disables TLS verification for self-signed upstreams), `auto_refresh_enabled` (boolean, default `false`), and `auto_refresh_interval_minutes` (integer `5`–`43200`, omitted = default `360`); `links` entries ignore all four. Response `201`: the custom node DTO plus an optional `warnings` array listing lines that could not be converted to a Clash proxy (unparseable lines are still stored and pass through `flag=general` unchanged). Duplicate `name` → `409 conflict`; empty/invalid content, invalid `user_agent`, or out-of-range `auto_refresh_interval_minutes` → `422 validation`.

### PUT /api/custom-nodes/:id

Partial update of `name`, `content` (omit to keep; `source_type` is immutable), `status` and — for `subscription` sources — `user_agent` (empty string restores the default; omitting keeps the stored value), `insecure_skip_verify` (omit to keep), `auto_refresh_enabled` (omit to keep), and `auto_refresh_interval_minutes` (integer `5`–`43200`; omit to keep). Changing the content, the `user_agent` or `insecure_skip_verify` invalidates the fetch cache (including cached `traffic`); changing `auto_refresh_enabled` or `auto_refresh_interval_minutes` preserves the existing cache. Response `200`: the DTO plus optional `warnings`. Duplicate `name` → `409 conflict`; out-of-range `auto_refresh_interval_minutes` → `422 validation`. The update bumps the revision of every server whose nodes reference this source as their external chain exit, so their agent configs re-render.

### DELETE /api/custom-nodes/:id

Response `204`. Also removes every user authorization referencing it. If any node uses this
source as its external chain exit (`chain_custom_node_id`), deletion returns `409 conflict` with a
message naming the referencing entry nodes, which must be unlinked first.

### GET /api/custom-nodes/:id/nodes

Parses the custom node's own stored content into a display digest with per-entry overrides applied. It never performs network
IO: `subscription` sources are read from the fetch cache only, so a cache miss returns an empty
list with `has_cache=false` and `traffic=null` rather than fetching upstream. Unknown id → `404 not_found`.

```json
{ "source_type": "subscription", "has_cache": true, "fetched_at": "2026-09-28T10:00:00Z", "traffic": { "upload_bytes": 1024, "download_bytes": 2048, "used_bytes": 3072, "total_bytes": 10737418240, "expires_at": "2027-01-01T00:00:00Z" }, "entries": [ { "key": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "name": "HK-Opt", "original_name": "HK-1", "type": "vless", "server": "1.2.3.4", "original_server": "hk.example.com", "port": 443, "chain_supported": true, "has_override": true } ], "skipped": ["foo://unsupported"] }
```

`type` is the parsed proxy type (`ss`/`vless`/`hysteria2`/`anytls`/`http`/`trojan`/`vmess`/`naive`/`snell`). `chain_supported`
reports whether the complete entry can be converted into a sing-box outbound, including its transport and TLS options; unsupported entries are still renderable in subscriptions
but cannot be chosen as a routing custom exit and are greyed out by the ruleset form. `name` and
`server` report the effective values after any admin override, while `original_name` and
`original_server` carry the un-overridden source values and `has_override` reports whether an
override row is active for this `key`. Entries
that cannot be parsed or lack `name`/`type`/`server`/`port` are listed in `skipped` (the raw
link line, or the proxy name / `proxy #i`) without affecting the others. For `links` sources
`has_cache` is always `false`, `fetched_at` is `null` and `traffic` is `null` (the links are parsed from
`content_enc`, no cache is involved).

`key` is a stable per-entry identifier used for per-user entry authorization, external chain exits, and per-entry overrides: an
`HMAC-SHA256(identity_key)` hex digest of the entry's original canonical connection parameters with the
display `name` removed, so authorizations, chain bindings, and overrides survive upstream renames and local edits. Unparseable entries have
no `key` and cannot be authorized or overridden individually; two entries with identical connection
parameters (only `name` differs) share one `key`.

Saving a default exit or rule that references a known custom entry with `chain_supported=false`
returns `422 validation`, including NaiveProxy links that disable certificate verification or
use an unsupported transport. An already-stored custom exit that is known to be unconvertible
renders `action: reject` for its matching rules and default route. Missing or uncached entries
retain the existing fallback behavior.

### PUT /api/custom-nodes/:id/nodes/:key

Sets or updates the admin display-name and/or server (IP/hostname) override for one parsed entry
(applies to both `subscription` and `links` sources).

```json
{ "name": "HK-Opt", "server": "1.2.3.4" }
```

Both `name` and `server` are optional strings (trimmed). Leaving a field empty or setting it equal
to the original upstream value clears that field's override; clearing both deletes the override row.
`name` must be at most 128 characters with no control characters. `server` must be at most 255 bytes and
a valid IPv4, IPv6 (bracketed `[::1]` is normalized to `::1`; zone identifiers are rejected) or
hostname without scheme, port, whitespace, or path. Invalid `key` (not 64-char lowercase hex) or
invalid field → `422 validation`; unknown custom node id or `key` not present in the source's
current entries → `404 not_found`. Overrides survive upstream refreshes and take effect across
`GET /nodes`, `GET /share` (both Clash and rewritten V2 links), public user subscriptions
(`clash-meta` and `general`), and external chain sing-box outbounds without altering `key`.
Bumps the revision of every server whose nodes chain through this custom node. Response `200`:
updated entry DTO.

### DELETE /api/custom-nodes/:id/nodes/:key

Removes any override for `(id, key)` (idempotent) and bumps the revision of every server whose
nodes chain through this custom node. Invalid `key` → `422 validation`; unknown custom node id →
`404 not_found`. Response `204`.

### GET /api/custom-nodes/:id/share

Read-only export of one custom node's content for administrators, without choosing a user.
Response `200`:

```json
{ "source_type": "links", "has_cache": false, "fetched_at": null, "clash": "proxies:\n    - {name: HK-1, type: ss, server: 1.2.3.4, port: 8388, cipher: aes-128-gcm, password: pw, udp: true}\n", "links": ["ss://...", "vless://..."], "skipped": ["garbage line"] }
```

`clash` is a YAML `proxies:` fragment built exactly like the Clash subscription renderer
(share links parsed into proxies, upstream proxies appended as-is, duplicate names suffixed with
the source id); an empty render is `proxies: []\n`. `links` is the plaintext newline items
(never base64-encoded). `subscription` sources are fetched through the render-path lazy fetch:
within the 5-minute TTL the cache is reused, a stale cache triggers an upstream fetch, and a
failed fetch falls back to the stale cache; `has_cache` / `fetched_at` follow
`GET /api/custom-nodes/:id/nodes`. Items that cannot be converted are listed in `skipped` (the raw
link line, or `proxy #i` for an upstream proxy without a name). No cache and no content renders an
empty but successful response. Unknown id → `404 not_found`; no admin session → `401 unauthorized`.

### GET /api/custom-nodes/:id/content

Echoes the decrypted stored content of one custom node for the edit form. Response `200`:

```json
{ "content": "ss://...\nvless://..." }
```

For `links` sources `content` is the original link text; for `subscription` sources it is the
original upstream URL. The list endpoint never returns `content`. Unknown id → `404 not_found`;
no admin session → `401 unauthorized`; a decrypt failure → `500 internal`.

### POST /api/custom-nodes/:id/refresh

Only valid for `subscription` sources: ignores the render-path 5-minute cache TTL, force-fetches
the upstream URL, writes the cache + `fetched_at` + parsed `Subscription-Userinfo` (`traffic`) and returns the same shape as
`GET /api/custom-nodes/:id/nodes` with `has_cache=true`. On success it bumps the revision of every
server whose nodes reference this source as their external chain exit **when the fetched content
differs from the cached one** — cache write and revision bump share one transaction with the
render-path lazy fetch and the background auto-refresh, so the first writer wins and an in-flight
stale fetch never clobbers a fresher cache or a concurrent admin edit. An empty or whitespace-only
upstream payload is treated as a fetch failure (the previous cache is kept). `links` sources →
`422 validation`. Unknown id → `404 not_found`. An upstream failure returns `500 internal` with a
readable message and leaves the previous cache, `traffic` and `fetched_at` untouched (and bumps no revision).

### GET /api/users/:id/custom-nodes

Response `200`:

```json
{ "custom_node_ids": [1], "custom_nodes": [ { "id": 1, "name": "airport-A", "source_type": "links", "user_agent": "", "insecure_skip_verify": false, "status": "active", "has_cache": false, "fetched_at": null, "created_at": "...", "updated_at": "..." } ], "custom_node_entries": [ { "custom_node_id": 1, "entry_keys": ["e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"] } ], "group_custom_node_ids": [2], "group_custom_node_entries": [ { "custom_node_id": 2, "entry_keys": ["0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"] } ] }
```

`custom_node_entries` carries the per-source **entry whitelist** (the list of entry `key`s
authorized for the user). An empty whitelist means “all entries of that source”. The array is
always present but only contains sources with a **non-empty** whitelist; `entry_keys` are
sorted. `group_custom_node_ids` lists custom-node sources inherited from the user's permission
groups. `group_custom_node_entries` (read-only) is the entry scope those groups impose — the
union of the restricting groups' whitelists, with sources that any granting group leaves
unrestricted omitted (= all entries). It is managed in the permission group, not here.

### PUT /api/users/:id/custom-nodes

Full-set replacement:

```json
{ "custom_node_ids": [1, 3], "custom_node_entries": [ { "custom_node_id": 1, "entry_keys": ["e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"] } ] }
```

Both `custom_node_ids` and `custom_node_entries` must be arrays. Missing or null fields return
`400 invalid_request` without changing any grant. Send `custom_node_entries: []` explicitly
to authorize all entries of the listed sources. Each `custom_node_id` in
`custom_node_entries` must appear in `custom_node_ids`, and each `entry_key` must be a 64-char
lowercase hex digest; violations → `422 validation`. Duplicates and blank entries are dropped,
and an empty `entry_keys` array means “all entries”. Idempotent; duplicates do not create
duplicate relations; unknown `custom_node_id` → `422 validation`. Because custom nodes never
reach agent config, this does **not** bump any server revision. Response `200`: same shape as GET.

Entries whose `entry_key` no longer exists in the source (upstream content changed) are kept
but inert: the render filters each source's entries down to the intersection of the whitelist
and the currently parsed entries. Unparseable `links` lines cannot be whitelisted and are
dropped while a whitelist is active. For a source granted through any permission group the
group scope decides (see [Permission Groups](#permission-groups)); the direct whitelist above
stays stored but is ignored at render time, and `group_custom_node_entries` reflects that scope.

## Dashboard

### GET /api/dashboard

Response `200`:

```json
{
  "users_total": 1280,
  "users_online": 123,
  "servers_total": 18,
  "servers_online": 17,
  "nodes_total": 64,
  "nodes_online": 60,
  "connections_current": 345,
  "groups_total": 5,
  "traffic_today_bytes": 98765432100,
  "devices_current": 456
}
```

`nodes_online` counts enabled nodes on online servers with an empty `last_apply_error`. `connections_current` sums TCP and UDP counts from live reports received within 15 seconds. `users_online` = distinct users with a current device report. `devices_current` = online devices, counted as distinct `(user_id, source IP)` pairs so one client IP connected through several of a user's nodes counts once (the same basis as each user's `online_count`). `servers_online` = servers with heartbeat within the offline threshold. Heartbeat is the only liveness source; traffic/device reports never mark a server online.

### GET /api/events (SSE)

Admin-only Server-Sent Events stream that pushes dashboard snapshots in real time. Auth is the same `panel_session` cookie as every admin route; a browser `EventSource` same-origin GET passes the CSRF check (GET requests are exempt from the origin check). Response `200` with `Content-Type: text/event-stream`.

Event stream protocol:

- `event: snapshot` — `data:` carries the exact JSON payload of [GET /api/dashboard](#get-apidashboard). One is sent immediately on connect, then every 15 seconds, and immediately (within a 1-second coalescing window) whenever an agent heartbeat flips a server's effective status between online and offline.
- `: ping` keepalive comments are written on the same 15-second cadence to defeat proxy idle timeouts.
- Response headers include `Cache-Control: no-cache` and `X-Accel-Buffering: no`; the panel refreshes write deadlines per frame, so its 60s server write timeout never cuts a healthy stream. The server detects client disconnects and releases resources immediately.

When the concurrent stream cap (8 per panel process) is exhausted, the connection is rejected with `503` and the standard error envelope (`"code": "unavailable"`) before any bytes are streamed.

Client contract: connect once per admin session and feed `snapshot` payloads into the same state path as the polling response. On any stream error the client closes the `EventSource` and falls back to 30s `GET /api/dashboard` polling (a single reconnect attempt after 60s is allowed). The dashboard stays fully correct with polling alone; SSE only removes latency and poll load.

### GET /api/dashboard/user-traffic?range=today|total

Per-user traffic overview with per-node drill-down. `range` defaults to `today`; any other value → `400 invalid_request`.

Response `200`:

```json
{
  "range": "today",
  "items": [
    {
      "user_id": 1001,
      "username": "alice",
      "status": "active",
      "transfer_enable": 107374182400,
      "upload_bytes": 100,
      "download_bytes": 200,
      "total_bytes": 300,
      "nodes": [
        {
          "node_id": 3,
          "node_name": "hy2-443",
          "server_id": 1,
          "server_name": "HK01",
          "upload_bytes": 60,
          "download_bytes": 120,
          "total_bytes": 180
        }
      ]
    }
  ]
}
```

`items` contains every user (zero-traffic users appear with zeroed counters and `nodes: []`), sorted by `total_bytes` descending then `user_id` ascending.

- `range=today`: user totals and node details both come from `traffic_records` with `created_at >=` today 00:00 UTC (same basis as `traffic_today_bytes`).
- `range=total`: user `total_bytes` is `users.u + users.d` (same basis as the user list, reset together with traffic reset), while `upload_bytes`/`download_bytes` and node details come from all retained `traffic_records`. Node details are bounded by retention and unaffected by traffic reset, so their sum may differ from `total_bytes` — this is an accepted discrepancy.

### GET /api/dashboard/traffic

Site-wide traffic totals and bucketed series. Query: `from`, `to` (RFC3339, optional), `bucket` (`minute`|`hour`|`day`, default `day`). Response `200`: the same `traffic_series` shape as [GET /api/users/:id/traffic](#get-apiusersidtraffic), aggregated over all servers.

When `from` and `to` are both provided and the aligned span fits within 2928 buckets, missing buckets inside `from..to` are zero-filled (RFC3339 UTC `bucket_start`, aligned to the epoch) so charts render a continuous baseline even without data; otherwise only observed buckets are returned. Totals are always the plain sum of matching records and are unaffected by zero-filling.

## Settings

### GET /api/settings

Response `200`:

```json
{
  "retention_aggregate_days": 90,
  "retention_visit_days": 30,
  "retention_visit_aggregate_days": 90,
  "collection_visits": true,
  "public_status": false,
  "server_offline_after_seconds": 60
}
```

### PUT /api/settings

Partial update of the same fields. Response `200`: settings DTO.

`public_status` controls anonymous access to `/api/public/status`. Restoring a backup resets it to false and clears local monitoring samples, test schedules and results.

`collection_visits` is the global visited-sites collection switch (default `true`); when
disabled the panel stops storing new visits and answers agent visit reports with
`accepted: false`. `retention_visit_days` (default `30`) bounds raw `visit_records`;
`retention_visit_aggregate_days` (default `90`) bounds the `visit_daily_domains` aggregate and
`visit_batches` markers. Both must be `1..3650`. The defaults apply only while no value is
stored: a deployment that saved the settings page before the `retention_visit_days` default
changed from `7` to `30` keeps its stored value until an administrator changes it.

Settings additionally include `subscribe_urls`, `subscribe_path`, `subscribe_name`, and
`clash_meta_template`. `subscribe_urls` is a comma-separated list of HTTP(S) origins;
`subscribe_path` is a safe single path segment. `subscribe_name` (≤64 chars, no line breaks)
sets the subscription display name via `profile-title` and `content-disposition` response
headers; empty leaves naming to the client. The Clash Meta template is restricted and cannot
contain generated proxies, proxy providers, listeners, controllers, authentication, or
credentials.

## Full backups

All routes require a same-origin administrator session and return `Cache-Control: no-store`. Export, preview, cancellation, restore and deletion share one exclusive lock. Listing and downloading safety backups can run concurrently. Preserve the exact nonblank Unicode backup password, including surrounding spaces. On export it must differ from the administrator password. Limits are 1 MiB per JSON request, 1 GiB per encrypted file, 2 GiB of decompressed data, 8 MiB per encoded record and 15 minutes per request.

### POST /api/backups/export

JSON `{ "password": "<backup password>", "admin_password": "<current admin password>", "include_history": true }`. Returns `200 application/octet-stream`, attachment `vps-node-YYYYMMDD-HHMMSS.vnbak`. Format v2 compresses the snapshot with gzip before age scrypt encryption. It includes credentials, identity key, grants, counters, batch markers and business settings. Excluded data includes raw SQLite, administrator records, sessions, installation settings, active jobs, online state and upstream caches. The identity key initially equals the application's encryption key, including externally supplied keys. Treat the file and passphrase as root secrets.

`include_history` defaults to `true`. Setting it to `false` omits traffic details, visits, visit aggregates, detection runs and detection results. It preserves each server's daily traffic totals from its current UTC billing boundary, along with user counters and lifetime server totals.

### POST /api/backups/preview

Multipart fields `file`, `password`. The panel stages the encrypted upload and validates v1 (uncompressed) or v2 (gzip) against the current database schema. `200` returns `format_version`, `panel_version` (source build), `created_at` (RFC3339), `counts` (row counts keyed by business table), `digest` (hex SHA-256 of the encrypted file), `confirmation` (opaque random token), `expires_at` (RFC3339). Only the latest successful preview is valid, bound to that admin session for ten minutes. A panel restart invalidates it.

### DELETE /api/backups/preview?confirmation=<token>

Discards the matching staged file for this session. Returns `204` even if the preview has already expired.

### POST /api/backups/restore

JSON `{ "password": "<backup password>", "admin_password": "<current admin password>", "confirmation": "<preview token>" }`. After successful administrator reauthentication the panel consumes the confirmation, verifies the staged file digest and opens the snapshot. It writes and verifies a full pre-restore copy under `backups/` using the supplied **backup** password, then atomically replaces business data and rotates the Agent configuration generation. Returns `200 { "safety_backup": "<server path>" }`. Target administrator, sessions, setup state and local storage key remain local. The panel wraps the imported identity key locally and preserves previously issued credentials. Reconnect SSE and refresh UI state after success.

### Safety backups

- `GET /api/backups/safety` returns `200 { "items": [{ "name": "before-restore-….vnbak", "size": 1234, "created_at": "2026-12-01T00:00:00Z" }] }` in descending modification time. Size is in bytes.
- `GET /api/backups/safety/{name}` downloads the encrypted attachment as `200 application/octet-stream`. Use the filename returned by the list endpoint.
- `DELETE /api/backups/safety/{name}` removes the file and returns `204`. A missing file returns `404` on download or deletion.

Errors use the standard envelope: `400` malformed request, `401` missing/expired session, `403` origin or admin reauthentication failure, `409` busy or stale/mismatched confirmation, `413` size limit, `422` invalid passphrase or unsupported/corrupt backup, `429` repeated admin verification failures, `500` storage or safety copy failure. During the exclusive restore window ordinary requests can return `503 unavailable`; health checks remain available.

## Subscriptions

### GET /api/users/:id/subscription/access

Returns the admin-only paginated access history for resolved subscription credentials. Each item includes Unix time `at`, recognized `client`, masked `subnet` (IPv4 /24 or IPv6 /48), `format`, `method`, HTTP `status` and emitted `nodes` count (zero for HEAD, 304 or failed requests). The response includes `last_at`, `recent` (last minute) and `frequent` (at least 30 requests). Set `alert_rules.subscription_burst` to enable notifications. Local history follows the visit detail retention period.

### Subscription credentials

`GET /api/users/:id/subscription` returns `{ "configured": false, "url": null }` until an
administrator explicitly creates a subscription. `POST` creates it and
`POST /api/users/:id/subscription/rotate` replaces it; both return the configured URL.
Subscription URLs use a separate encrypted, hash-authenticated bearer credential and never
change the user's business token. The URL token is a 22-character URL-safe Base64 string
(16 bytes of entropy); rotation generates a fresh one, while previously issued longer tokens
remain resolvable until rotated.

The public endpoint is `GET /{subscribe_path}/:token`; the dispatcher reads the validated
current `subscribe_path` setting on every request, so a saved path takes effect immediately.
The default endpoint is `/s/:token`. It supports
`flag=general` for standard Base64-encoded protocol links and `flag=clash-meta` for YAML.
Matching Clash/Mihomo user agents select Clash Meta automatically. Invalid credentials return
`404`; unavailable users return `403`. Responses contain only eligible authorized nodes.

Successful responses carry a strong `ETag` (quoted SHA-256 of the rendered body) and honor
`If-None-Match` (RFC 7232 weak comparison, `*` and comma lists accepted) with `304 Not
Modified` and an empty body. `304` responses still carry the fresh `Subscription-Userinfo`
quota header and `ETag` (Go's HTTP server additionally strips entity headers such as
`Content-Type` from wire-level `304` responses, per RFC 7232). The rendered body is cached
in memory per `(token, resolved format)` — general and Clash clients never share an entry.
Every subscription-visible content change (node create/update/delete, user↔node grant or
revoke, group grant or membership change, custom source create/update/delete or upstream
refresh that actually changed its content, server status change or delete, Clash template
edit) bumps a process-global content epoch that is part of the cache key, so changes appear
in the output immediately; the ~25–30s entry TTL is only a safety net for missed paths and
is never the reason a client waits. The `Subscription-Userinfo`
header is always recomputed from the database on every request, including cache hits and
`304`s, because traffic quotas change with each ingest. Error responses (`400`, `403`, `404`,
render failures) are never cached.

A node with `ipv6_enabled` and a non-empty `ipv6_address` different from `address` renders a
second entry named `{name}-v6` whose host is `ipv6_address`. Both entries share the same
listener port, credentials and inbound, so
traffic and visit logs stay attributed to that node (the visit `client_ip` distinguishes the
families).

Subscriptions and share links advertise managed HY2 hopping only for confirmed address
families. A primary IP literal uses its own family. A primary hostname requires both IPv4
and IPv6 confirmation because clients may resolve it to either family. The separate
`ipv6_address` entry uses IPv6 confirmation even when its host is a domain. Manual ranges
are published immediately.

Protocol credentials: a `socks` node renders `socks://<base64url("u-<user id>:<user uuid>")>@host:port#<name>`
under `flag=general` and `{ type: socks5, username: "u-<user id>", password: "<user uuid>", udp: true }`
under `flag=clash-meta`. An `http` node renders `http://u-<user id>:<user uuid>@host:port#<name>` (plain
userinfo, optionally `?tls=1&sni=...&allowInsecure=1` when TLS is configured) under `flag=general` and
`{ type: http, username: "u-<user id>", password: "<user uuid>", udp: true, tls?: true, sni?, skip-cert-verify? }`
under `flag=clash-meta`. A `snell` node renders `snell://<psk>@host:port?version=6&mode=<mode>&userkey=<user uuid>#<name>`
(`userkey` is a panel extension, not a standard snell URI parameter) under `flag=general` and
`{ type: snell, psk, version: 6, userkey: "<user uuid>", mode, udp: true }` under `flag=clash-meta`. Clash Meta templates may group managed proxies with the placeholders
`__ALL_PROXIES__`, `__SHADOWSOCKS_PROXIES__`, `__VLESS_PROXIES__`, `__TROJAN_PROXIES__`, `__VMESS_PROXIES__`, `__HYSTERIA2_PROXIES__`,
`__ANYTLS_PROXIES__`, `__SOCKS_PROXIES__`, `__HTTP_PROXIES__` and `__SNELL_PROXIES__`, each expanding to that protocol's proxy names for the
current user.

After all managed nodes, the output appends the user's authorized active custom nodes in
`custom_nodes.id` order. `flag=general` passes `links`-type lines through verbatim and re-encodes
subscription-sourced Clash proxies as share links (inverting the parse rules below; unsupported
types such as snell/tuic/wireguard are skipped); `flag=clash-meta` converts links to proxies and
drops the ones that cannot be parsed, while upstream proxies are merged verbatim. Names that
collide with a managed node or an earlier custom node get a ` <id>` suffix so Clash proxy names
stay unique.

---

## GET /install-agent.sh

Public static shell-script endpoint, embedded in both panel build variants; content type is `text/x-shellscript; charset=utf-8`. It contains no credentials. The one-line command shown by the UI pipes it straight into a shell and passes `PANEL_URL`, `SERVER_ID` and `AGENT_KEY` as environment variables in front of `sh`, so the credentials never appear in process arguments:

```sh
curl -fsSL https://panel.example.com/install-agent.sh | PANEL_URL=https://panel.example.com SERVER_ID=1 AGENT_KEY=<agent key> sh
```

Fresh installations require these values. Existing configurations are preserved during upgrades, so the same command reinstalls or upgrades an Agent. The whole program sits in a function that is only called on the last line of the script, so a download that is cut short runs nothing instead of part of the installer. Default binaries come from the project's GitHub Release assets; `PANEL_DOWNLOAD_BASE` overrides the asset directory and `PANEL_VERSION` selects a pinned release.

---

# Agent API

All Agent endpoints require `Authorization: Bearer <agent_key>`. The agent's `server_id` is **always derived from the key server-side**; request bodies never carry a trusted `server_id`. The agent is stateless: no bootstrap/register endpoint exists, and all resume state is returned by the panel.

Production traffic must use HTTPS with certificate verification.

## POST /api/agent/heartbeat

```json
{ "version": "1.0.0", "digest": "<64 hex characters>", "server_id": 1, "cpu_percent": 23, "memory_percent": 52, "disk_percent": 41, "uptime_seconds": 123456, "last_apply_error": "", "public_ip": "", "public_ipv6": "", "public_ipv6_probe_failed": false, "public_ip_refreshed": false }
```

`server_id` is an optional extension field carrying the server the Agent is configured to serve. It never selects the server — the key does — but when it disagrees with the key's server the Agent is running with another server's key, and the panel answers `409 server_id_mismatch` **before recording anything**: no `last_seen_at`, metrics, version, observed addresses, live session or hopping report of the key's server move. Updated Agents declare the field and treat the code as fatal (they exit instead of retrying); Agents that predate it omit the field and are accepted as before, still checking the response's `server_id` on their side. Older panels ignore the field.

`digest` is an optional extension field: the SHA-256 digest of the Agent code the binary was built from (`deploy/agent-digest.sh`, injected at build time). It identifies Agent code independently of the version string, so the panel can tell an Agent that merely carries another build version from one that runs other code. Missing, malformed or non-hex values count as not reported and fall back to comparing `version` with the panel build version; older panels ignore the field.

`last_apply_error` is an optional extension field: when non-empty it carries the most recent config-apply failure message (see Config below). The panel stores it on the server row (truncated to 1024 bytes) and exposes it as `last_apply_error` on the server DTO; a later heartbeat with an empty value clears it.

`public_ip` is an optional extension field: when non-empty it carries the agent's self-detected outbound public IP (HTTP probe against a configurable endpoint, or a static config override). The panel adopts it for the server's `observed_ip` only when it parses as a public IP; invalid or private values are silently ignored and the panel falls back to its connection-derived resolution (forwarding headers from private peers, then the peer address). Display-only: it never participates in authentication or ownership decisions.

`public_ipv6` is the IPv6 counterpart: when non-empty it carries the agent's self-detected outbound public IPv6 (probe against an IPv6-only endpoint, or static override). The panel adopts it for `servers.observed_ipv6` only when it parses as a public IPv6 (v4 or v4-mapped values are rejected); invalid or private values are silently ignored. It never overwrites the admin-managed `servers.ipv6` inventory field.

An empty `public_ipv6` without `public_ipv6_probe_failed` is a definitive report that the host has no IPv6 route: it clears `servers.observed_ipv6`. `public_ipv6_probe_failed` (optional extension field) marks an inconclusive lookup instead — the host has an IPv6 route but the probe endpoint could not confirm an address (timeout, error, or an unusable answer). While it is set, an empty `public_ipv6` leaves `servers.observed_ipv6` untouched, and a non-empty `public_ipv6` (the agent keeps reporting its last confirmed address alongside the flag) is still adopted. Agents that do not send the field behave as before: an empty `public_ipv6` clears the column.

`public_ip_refreshed` (optional extension field) is `true` when the `public_ip` / `public_ipv6` of this heartbeat come from a forced re-probe triggered by `refresh_public_ip`. The panel records the time as the server's `public_ip_refreshed_at` (see [GET /api/servers/:id](#get-apiserversid)); older panels ignore the field.

Response `200`:

```json
{ "ok": true, "server_id": 1, "server_revision": 1024, "heartbeat_interval_seconds": 30, "traffic_seq": 12, "device_seq": 4, "visit_seq": 30, "detection_epoch": 7, "panel_version": "v1.2.3", "expected_agent_digest": "<64 hex characters>", "refresh_public_ip": true }
```

`expected_agent_digest` is an optional extension field with the Agent code digest of the panel build (empty on builds without one). Agents that know their own `digest` log a warning only when the two differ — not merely because `panel_version` differs from their version, which is the normal state of an Agent image that was not rebuilt for a panel-only release. Without it, or without their own digest, they fall back to comparing versions. Older agents ignore the field.

At startup the agent waits for a successful heartbeat before fetching configuration. It declares its configured ID as `server_id` and the panel refuses a mismatch up front (`409 server_id_mismatch`); against an older panel the agent still verifies that the credential-derived `server_id` in the response matches its configured ID, and exits on mismatch. The panel returns the highest sequence number for each stream in `traffic_seq`, `device_seq` and `visit_seq`. The agent adopts `max(local, resume)` so a restarted agent resumes above every recorded sequence.

`refresh_public_ip` is an optional extension field: it is present (as `true`) only while an administrator has queued an on-demand public IP refresh for this server (see [POST /api/servers/:id/public-ip/refresh](#post-apiserversidpublic-iprefresh)). The agent drops its cached public IPv4 / IPv6 probe results, re-probes both families and sends an immediate heartbeat carrying the new addresses and `public_ip_refreshed: true`. Each queued request is delivered exactly once and removed with this response. Agents that do not know the field ignore it, and their heartbeat is unaffected.

`detection_epoch` is the per-server detection request counter (bumped whenever a detection run is queued for this server). It is an optional extension field: agents without detection capability ignore it (a missing value means `0`), and older panels simply omit it. When the reported epoch exceeds the agent's applied detection epoch, the agent pulls `GET /api/agent/detections/pending` within one heartbeat cycle.

`panel_version` is an optional extension field carrying the panel's build version (`"dev"`/empty means unknown). Agents use it for the version-based drift warning only when `expected_agent_digest` or their own digest is missing, and then log a single warning whenever it differs and has changed since the previous heartbeat; the field is informational and never gates any behavior.

Panel stores `last_seen_at`, metrics and version, and marks the server online. A server is `offline` when `now - last_seen_at > server_offline_after_seconds` (configurable, default 60s).

Optional Docker heartbeat request extensions: `update_arch` (`amd64`/`arm64`) and `update_status: {task_id,state}`. Old clients omit them. Only the matching authenticated server and current task can advance the status. A response can include `update: {task_id,manifest:{version,arch,size,sha256,signature}}`. The ID is 32 hex characters. Redelivery before download is idempotent. The Agent verifies the signed target against `panel_version` and its own architecture; the standalone version field is never a command. It reports `success` only after a successful heartbeat and startup configuration apply (for revision zero with no configuration, an authenticated `current` response suffices). Failed downloads report `failed`; failed trials report `rolled_back` from the restored program.

Additional heartbeat fields include a per-process `instance`, `stopped`, `activity`, `applied_revision`, `applied_generation`, `last_sync_at` and `last_sync_error`. The response provides `disabled`, `generation` and `live`. A disabled server keeps the heartbeat channel open.

## POST /api/agent/live

When `live` is true the Agent sends `generation`, `tcp`, `udp`, optional `network`, `busy` and optional test `result` every four seconds. A generation mismatch returns `409`. The response includes `watch`, `targets`, optional `close` IDs and optionally one `test` with `id` and inbound `tag`. Only the assigned server can complete the task. The Agent uses fixed measurement destinations.

While `watch` is true, include `connections` with the newest 1,000 sessions, or an empty array to clear a snapshot. Each entry uses the fields of `GET /api/connections` except the names, `server_id` and `closing`, which the panel supplies. Include destinations only when both `targets` and local visit collection are enabled. Activity totals cover all sessions.

## GET /api/agent/update/{taskID}

Agent bearer required. Only the current assigned task in its download phase can retrieve `200 application/gzip` (no HTTP content encoding); disabled/inactive server → `403`, missing or foreign task → `404`. The body is a single gzip member, not an archive. The expanded executable size and SHA-256 must match the Ed25519-signed manifest. Both compressed and expanded data are bounded at 128 MiB. Never follow redirects or accept server-supplied commands, filesystem paths or download URLs.

## GET /api/agent/config?version=<applied-revision>

The Agent reports optional `hy2_status` on heartbeat with `backend`, `ipv4`, `ipv6`, optional `error`, and applied `rules`. Each rule contains integer `node_id`, `start`, `end` and `port` (the HY2 listener). The panel keeps reports in memory for three minutes. A full response includes `hy2_forwarding` alongside `config` with the selected backend and desired rules. An empty rule list clears managed redirects. A `current` response carries only the backend hint for bootstrapping empty servers.

Returns the server-scoped rendered configuration. The panel reconciles natural expiry before comparing revisions. Crossing a user’s quota bumps every authorized server revision in the traffic transaction.

For positive revisions, send the optional `generation` query parameter with the value from the last successfully applied configuration. Use `generation=` for an empty or previously absent generation. Each restore creates a fresh generation that survives panel restarts. Older clients that omit the parameter use only the numeric revision.

- Matching revision and generation (or revision zero on an empty server) return `200` with `{ "status": "current", "revision": 1024, "hy2_forwarding": { "backend": "auto" } }`.
- A change to either value returns `200` with the full configuration.

```json
{
  "status": "updated",
  "revision": 1024,
  "generation": "",
  "renderer_version": "singbox-render-v4",
  "hy2_forwarding": { "backend": "auto" },
  "config": { "singbox": { } },
  "users": [
    {
      "id": 1001,
      "uuid": "xxxxxxxx",
      "status": "active",
      "transfer_enable": 107374182400,
      "u": 20401094656,
      "d": 0,
      "speed_limit": 100,
      "device_limit": 3,
      "expires_at": "2026-12-01T00:00:00Z",
      "nodes": [ { "id": 1, "protocol": "vless", "port": 443, "credential": { } } ]
    }
  ]
}
```

`config.singbox` is the complete, rendered sing-box configuration for the server. `renderer_version` identifies the rendering contract (see `internal/singbox.ContractVersion`) so agents can detect renderer changes. `credential` contains protocol-derived secrets (already generated/decrypted by Panel). For `socks` nodes the credential is `{ "contract": "socks-v1", "username": "u-<user id>", "password": "<user uuid>" }`, for `http` nodes `{ "contract": "http-v1", "username": "u-<user id>", "password": "<user uuid>" }`, and for `snell` nodes `{ "contract": "snell-v1", "userkey": "<user uuid>" }`, matching the inbound user the agent must authenticate. `device_limit` and `speed_limit` are copied from the user row so the embedded runtime can enforce them. Only eligible users on the server's nodes are included; expired/disabled/over-transfer users are absent, which instructs the agent to remove them locally.

HTTP/SOCKS nodes with no eligible users and no relay credentials omit their inbound and corresponding chain route/outbound, preventing anonymous access. Relay-only entry points still require relay authentication.

Chained nodes (see `POST /api/nodes` `chain_node_id`) render one extra outbound per chained entry node (`tag: chain-<node id>`, a full protocol client of the exit node, credentials derived from the panel app key) plus a `route.rules` entry mapping the entry inbound tag to that outbound; `route.final` stays `direct`. Exit-side inbounds carry an additional pseudo user named `relay-<entry server id>` with the same derived credential; agents never map that name to a panel user, so relay traffic is neither attributed nor reported.

External chain exits (`chain_custom_node_id` + `chain_custom_entry_key`) render the same `tag: chain-<node id>` outbound and `route.rules` entry, but the outbound is a protocol client built from the selected custom-node line's own credentials (`ss`/`vless`/`trojan`/`vmess`/`naive`/`hysteria2`/`anytls`/`snell`/`socks5`/`http`) — no relay user exists on the external server. Config building performs no network IO: `subscription` sources are read from the stored fetch cache, and any unresolvable entry (missing/changed key, disabled source, empty cache, unsupported type) simply renders no chain outbound for that node, leaving it direct. A node whose `chain_node_id` is set ignores `chain_custom_node_id` (they cannot both be set through the API).

Agent applies the config by loading it into the embedded sing-box instance. On a failed replacement start it rebuilds the last successful service with its immutable config and credentials, preserving traffic and visit counters. Existing connections can be interrupted during restoration; restoration failures are reported alongside the apply error. It keeps polling with its applied `version` on failure, reporting via heartbeat extension field `last_apply_error`.

## POST /api/agent/traffic

Idempotent batch ingestion. Body:

```json
{
  "batch_seq": 42,
  "records": [
    { "user_id": 1001, "node_id": 1, "u": 12345678, "d": 98765432, "recorded_at": "2026-09-20T10:00:00Z" }
  ]
}
```

Rules:

- `batch_seq` is a monotonically increasing integer per agent; `(agent_id, batch_seq)` is the idempotency key.
- Bounded size: max 1000 records per request → otherwise `413 payload_too_large`.
- Counters (`u`, `d`) must be non-negative → otherwise `422 validation`.
- `recorded_at` must be within an acceptance window (e.g. ±24h) → otherwise `422 validation`.
- Each record is scaled by the owning node's `rate` (default `1`) before it is stored in `traffic_records` and added to `users.u`/`users.d`, so reported totals and per-node drill-downs share the same multiplier.

Response `200`:

```json
{ "accepted": true, "batch_seq": 42, "records": 1 }
```

The panel writes `users.u`/`users.d`, `traffic_records` and the batch marker in one transaction. It retains the highest accepted sequence for each agent across cleanup. A replay returns the original acknowledgement while the marker exists. A lower sequence whose marker has expired returns `accepted: true` and `records: 0`. Both responses leave usage unchanged.

## POST /api/agent/devices

Idempotent device snapshot report for the agent's server. Body:

```json
{
  "batch_seq": 17,
  "recorded_at": "2026-09-20T10:20:00Z",
  "devices": [
    { "user_id": 1001, "node_id": 1, "ips": ["1.2.3.4"], "online": 2 },
    { "user_id": 1001, "node_id": 1, "ips": ["5.6.7.8"], "online": 1 }
  ]
}
```

Response `200`:

```json
{ "accepted": true, "batch_seq": 17, "devices": 2 }
```

`devices` is the complete current set for the agent's server. Before ingestion, the panel rejects the entire batch with `422 validation` if a node belongs to another server or a user lacks an effective grant on that node. In the write transaction, the panel rechecks each device's server and grant (direct or via a permission group) and requires an `active` node. It skips individual rows that fail these checks, including late reports for disabled nodes. It prunes older rows for the server and refreshes affected users' `online_count`. Reports of positive activity can still advance `last_online_at` even when a device row is skipped.

A snapshot larger than the per-request cap may be split into several requests provided every request carries the same `recorded_at`; a batch with a later `recorded_at` prunes devices absent from the new snapshot. Updated Agents send one source address in `ips` per entry and its own connection count in `online`. Legacy multi-IP entries store their shared count on each IP row. Duplicate `batch_seq` is a no-op returning the original count. `devices` in the response is the number of `(user, node, ip)` rows inserted or refreshed by that batch.

A snapshot for a **disabled** server never restores device rows or `online_count`: disabling a server clears both, and a report that was already in flight (or sent by an Agent that has not applied the stop yet) is recorded as a batch marker, with `devices: 0`, and may still advance `last_online_at`. The status is read inside the write transaction, so the check serializes with the disable.

## POST /api/agent/visits

Idempotent visited-sites batch for the agent's server. Body:

```json
{
  "batch_seq": 9,
  "records": [
    { "user_id": 1001, "node_id": 1, "dest_host": "example.com", "dest_port": 443, "network": "tcp", "client_ip": "1.2.3.4", "upload": 1024, "download": 4096, "recorded_at": "2026-09-22T10:00:00Z" }
  ]
}
```

Each record is one accepted connection's destination, collected in-process from the embedded sing-box tracker's `metadata.Destination` (the client-requested host; no sniffing is enabled). `dest_host` is the requested domain or IP (1-253 characters, lowercased); `dest_port` is `0-65535`; `network` is `tcp`, `udp`, or empty; `client_ip` is at most 64 characters. `upload`/`download` are the connection's accumulated byte counters and must be `>= 0`; records are generated when the connection closes, so each carries the bytes transferred over its lifetime. Records whose destination is empty are dropped on the agent and never reported.

Rules:

- `batch_seq` is a monotonically increasing integer per agent; `(agent_id, batch_seq)` is the idempotency key.
- Bounded size: max 1000 records per request → otherwise `413 payload_too_large`.
- `user_id`/`node_id` must be `>= 1` and belong to the agent's server (`node` in the server's nodes, user authorized on that node) → otherwise `422 validation` and the whole batch is rejected.
- `recorded_at` must be RFC3339 within an acceptance window (e.g. ±24h) → otherwise `422 validation`.
- `dest_host`, `dest_port`, and `network` are validated as above → otherwise `422 validation`.
- When `collection_visits` is disabled, the panel stores nothing and returns `200 { "accepted": false, "batch_seq": ..., "records": 0 }` so the agent does not retry forever.

Response `200`:

```json
{ "accepted": true, "batch_seq": 9, "records": 1 }
```

A duplicate `batch_seq` returns the previously accepted count without re-storing; `visit_records`, the `visit_daily_domains` daily aggregate (hits, upload, and download byte accumulation), and the `visit_batches` marker are written in one transaction.

The agent splits oversized visit batches (`413`) and batches rejected for invalid records (`422 validation`) to isolate individual failures. For endpoint errors such as `401`, `403` or `404`, it keeps the batch in memory and retries the same payload and sequence number on the next reporting cycle.

A split (or a traffic re-queue) is only safe when the panel certainly did not store the rejected sequence. Once any attempt of a batch failed with an unknown outcome (lost ACK, transport failure, `5xx`) — whether in the current reporting cycle, an earlier one, or the client's own automatic retry — the batch is *uncertain*: the panel may already hold it under that sequence. The agent keeps replaying the same sequence (idempotent; an acknowledged replay settles it), but a `413`/`422` for such a batch — e.g. from an intermediary proxy — is not acted on. Only a heartbeat **started after** the uncertainty counts as confirmation: its `visit_seq` / `traffic_seq` at or above the batch's sequence means the panel stored it (the replay is dropped); below it the rejection is real and the batch is split / its deltas re-queued as usual. A heartbeat that started earlier is never used, because it may have read its sequence before the panel committed the batch. Endpoint errors (`401`, `403`, `404`) keep their plain frozen-replay behaviour.

## GET /api/agent/detections/pending

Returns the detection runs of the agent's own server that still need execution (state `pending` or `running`).

Response `200`:

```json
{ "epoch": 7, "runs": [ { "id": 42, "type": "ip", "params": { "source": "ip.net.coffee" } } ] }
```

`epoch` is the server's current `detection_epoch`; `params` mirrors the run's parameter object (absent/`{}` when the run was queued without parameters). The agent does not acknowledge receipt — reporting results implicitly consumes a run, and the agent records `epoch` as its applied detection epoch after fetching. A run whose `type` is unknown to the agent is reported back as a failed run (`ok: false`) instead of being retried forever.

## POST /api/agent/detection-results

Reports the outcome of one detection run. Body:

```json
{
  "run_id": 42,
  "type": "ip",
  "ok": true,
  "error": "",
  "started_at": "2026-12-07T10:00:00Z",
  "finished_at": "2026-12-07T10:00:05Z",
  "results": [
    { "source": "ip.net.coffee", "ip_version": "v4", "ip": "203.0.113.7", "asn": "AS4837", "as_org": "CHINA UNICOM Backbone", "country": "CN", "city": "Shanghai", "ip_type": "isp", "native": "native", "latitude": 31.22, "longitude": 121.45 }
  ]
}
```

Rules:

- `run_id` must reference a detection run of the agent's own server → otherwise `404 not_found`.
- `type` must be a known detection type (`ip`, `unlock`, `back_route`, `sni`) → otherwise `422 validation`.
- `started_at`/`finished_at` must be RFC3339 within an acceptance window (±24h) → otherwise `422 validation`.
- `results` carries at most 64 snapshot items → beyond that `413 payload_too_large` (the 1 MB body cap applies as everywhere else).
  - Each `ip` result item carries `source`, `ip_version` (`v4`), `ip`, `asn`, `as_org`, `country` (uppercase code), `city`, `ip_type` (`isp` | `hosting` | `mobile` | `proxy` | empty), `native` (`native` | `broadcast` | empty), `latitude`, `longitude`.
  - Each `unlock` result item carries `platform` (`netflix` | `disney` | `youtube_premium` | `chatgpt` | `claude` | `gemini`), `status` (`true` | `false` | `reject` | `unknown`; any other value → `422 validation`), `region` (country code or empty). `unknown` means the individual platform probe failed and must never fail the whole run.
  - Each `back_route` result item carries `city` (`shanghai` | `beijing` | `guangzhou`; any other value → `422 validation`), `telecom`, `unicom`, `mobile` — free-form line-type strings of at most 32 characters (e.g. `CN2 GIA`, `9929`, `CMIN2`, `未知` when a mobile hop in the shared CMI/CMIN2 prefix range has no resolved ASN, `回程不可见` when the probe ran clean but the carrier's network was never visible, or `检测失败` when every target IP for that carrier failed at the tool level; one carrier failing never fails the whole run).
  - Each `sni` result item carries `host` (a valid domain name; other values → `422 validation`), `status` (`ok` | `warn` | `fail`; any other value → `422 validation`), `tls_version` (e.g. `TLSv1.3`), `alpn` (e.g. `h2`), `http_status` (0 when the HTTP stage failed or was skipped), `redirect_host` (the cross-host redirect target or empty), `cdn` (`Direct` | `CF` | `Akamai` | `Fastly` | `CloudFront` | `EntCDN` | empty), `notes` (free-form probe remarks, at most 256 characters) and `rtt_ms` (non-negative handshake RTT in milliseconds). One host failing never fails the whole run.
- A run already in a terminal state (`completed`/`failed`) is a no-op: the panel answers `200 { "accepted": false, "run_state": "<terminal state>" }` and changes nothing.
- A failed report (`ok: false`) transitions the run to `failed` with `error` set and stores no snapshots.
- Snapshots and the run state transition are written in one transaction. Detection reporting never touches `last_seen_at`, server status or `server_revisions` (heartbeat stays the only liveness source).

Response `200`:

```json
{ "accepted": true, "run_state": "completed" }
```

---

# Ownership Rules (binding for all stages)

1. Agent `server_id` is derived exclusively from the agent key. Body-supplied `server_id` values never affect authorization; the heartbeat's declared `server_id` is only compared against the key's server to refuse a misconfigured Agent before it records anything (`409 server_id_mismatch`).
2. Every `user_id` or `node_id` referenced in an agent payload is validated to belong to the agent's server; violations reject the whole batch atomically.
3. Admin endpoints require an admin session; agent endpoints require an agent bearer key. Neither accepts the other's credentials.
4. Plaintext secrets (user token, protocol secrets) appear in responses only once, at creation/rotation; thereafter only hashes or ciphertext are stored and never returned or logged. The Agent Key is the exception: it is stored hashed (`key_hash`) and encrypted (`key_enc`) for authentication and admin reveal, and is only returned by the agent-key endpoints.
5. Server revision increments monotonically on any admin change affecting a server's config (user eligibility, user_nodes, node CRUD, server status).
6. Heartbeat is the only liveness source. Traffic/device reports must not affect server online status.
7. Deletion semantics: user deletion cascades `user_nodes` and its online devices; server deletion cascades agent, nodes, authorizations and online devices; traffic records and visit records survive until retention cleanup.
