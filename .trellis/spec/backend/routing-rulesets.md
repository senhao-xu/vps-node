# Routing Rulesets (分流规则)

> Exit-type contract, projection-table invariants, and render shape for `/api/routing-rulesets`.

---

## Scenario: Changing the ruleset exit enum, matcher set, or projection table

### 1. Scope / Trigger

- Trigger: adding/removing an exit type, changing what `default_exit` accepts, touching `routing_ruleset_exits`, or changing how rules render into sing-box.
- Cross-layer: panel parser → repo projection → renderer → agent payload → frontend union → `docs/api-contract.md`.

### 2. Signatures

- Storage (migration `0033_routing_rules.sql`):
  - `routing_rulesets(id, name, enabled, position, default_exit JSON, rules JSON, created_at, updated_at)`
  - `routing_ruleset_nodes(ruleset_id, node_id)` — many-to-many, no `UNIQUE(node_id)`
  - `routing_ruleset_exits(ruleset_id, rule_index, exit_type, node_id, custom_node_id, entry_key)` with `CHECK (exit_type IN ('direct','managed','custom','warp'))`; `rule_index = -1` is the default exit, `0..n-1` are rule slots
- Domain (`internal/singbox/routing.go`): `ExitType` = `direct | managed | custom | warp | reject`; `ExitTarget{Type, NodeID, CustomNodeID, EntryKey}`; `RuleSetRule{Exit, DomainsSuffix, RuleSets, GeoIP, IPCIDR, IPIsPrivate}`; `ParseExitTarget`, `ParseRuleSetRules`.
- Save path: `Handler.buildRuleSetPayload` → `Handler.validateRuleSetExitTarget` → `repo.CreateRuleSetAndBump` / `UpdateRuleSetAndBump` (`internal/web/routing.go`, `internal/repo/routing.go`).
- Render path: `Handler.routingConfig` (`internal/web/agent_config.go`) → `singbox.Render` (`internal/singbox/singbox.go`); contract version `singbox-render-v4`.
- API (admin session + same-origin): `GET/POST /api/routing-rulesets`, `GET/PUT/DELETE /api/routing-rulesets/{id}`, `PUT /api/routing-rulesets/order` (register `/order` before `/{id}`).

### 3. Contracts

- Exit JSON shape (shared by `default_exit` and `rules[].exit`): `{"type", "node_id"?, "custom_node_id"?, "entry_key"?}`. `direct`, `warp`, `reject` carry no target fields; `managed` needs `node_id >= 1`; `custom` needs `custom_node_id >= 1` and a 64-char lowercase-hex `entry_key`.
- `reject` is **rule-level only**. `default_exit` accepts `direct | managed | custom | warp`.
- Effective policy: a node's policy is the first enabled ruleset in `position, id` order containing it; unbound nodes stay `route.final = direct`.
- Rule order: rules render in stored order, first match wins. No exit type is reordered or prioritized.
- Matchers (OR-ed, at least one per rule, ≤32 rules): `domains_suffix` (≤256, domain shape), `rule_sets` (12 geosite presets), `geoip` (6 codes), `ip_cidr` (≤256, `netip.ParsePrefix`, bare IPs rejected), `ip_is_private` (bool).
- Projection rows: written for `direct` / `warp` (null targets), `managed` (`node_id`), `custom` (`custom_node_id` + `entry_key`). **`reject` writes no row**, so `rule_index` may have gaps. Every reader of the table filters by `node_id` / `custom_node_id` or joins `nodes` / `custom_nodes`; the JSON columns stay the source of truth for rendering.
- Render: `reject` → `{"action":"reject"}` plus `inbound` and matchers, never an `outbound` key and never an outbound/endpoint of its own. `warp` unavailable → `action: reject` (fail-close). Unresolved `managed` / `custom` → the rule is skipped (next rule / default / direct).
- Agent: no change. `action: reject` is already part of the v4 payload (WARP fail-close), and the embedded sing-box (v1.14.x) has no `block` outbound — `reject` is the only block primitive.
- Domain matchers do not require the `dns` block; `geoip` / `ip_cidr` / `ip_is_private` do (`ruleNeedsDNS`).
- No sniff action is rendered: domain matchers only hit when the client hands the destination domain to the node.

### 4. Validation & Error Matrix

| Condition | Result |
|---|---|
| Unknown exit type, unknown field, target fields on `direct` / `warp` / `reject` | `422 validation` |
| `default_exit` of type `reject` (create or update) | `422 validation` — `default_exit must not be "reject"` |
| Matcher-less rule, >32 rules, unknown preset, malformed domain / CIDR | `422 validation` |
| `managed` target missing or disabled; `custom` source missing or disabled | `422 validation` |
| Managed exits form a cycle back into a bound node | `422 validation` (`ErrChainCycle`) |
| `name` not 1–128 chars; `node_ids` >200, non-positive, or unknown node | `422 validation` |
| Delete a node still referenced as a managed exit | `409 conflict` |
| Stored `default_exit: {"type":"reject"}` (only via a hand-edited row) | Renderer skips the catch-all (degrades to direct); saving still returns 422 |

### 5. Good/Base/Bad Cases

- Good: `{"exit":{"type":"reject"},"domains_suffix":["ads.example.com"]}` renders `{"inbound":["vless-3"],"domain_suffix":["ads.example.com"],"action":"reject"}`, adds no outbound, bumps only the bound nodes' servers, and protects no node from deletion.
- Base: a ruleset whose rules all exit `direct` adds no `route.rules`; an unbound node renders `{"final":"direct"}`.
- Bad: a query or test that assumes one projection row per rule slot (e.g. `COUNT(*) = len(rules) + 1`) — reject slots have no row.
- Bad: expecting a `domains_suffix` reject rule to catch a client that resolved locally and sends only an IP — there is no sniff action; use `ip_cidr` / `geoip`.

### 6. Tests Required

- `internal/singbox/routing_test.go` — parse matrix per exit type (valid + each target-field violation + unknown type message); render assertions: `action == "reject"`, no `outbound` key, matchers and order preserved, no extra outbound/endpoint, reject default exit renders no catch-all.
- `internal/repo/routing_test.go` — projection rows per exit type (none for reject, no dangling rows after update), bump surface (bound servers only for reject), cycle edges (reject adds none), reference protection.
- `internal/web/routing_http_test.go` — lifecycle through HTTP plus `/api/agent/config` assertions; 422 matrix for default-exit reject and target-carrying reject.
- `internal/e2e/integration_*_test.go` (`//go:build integration`) — the rendered payload is accepted by `kernelsingbox.Validate`.
- `web/tests/regressions.test.mjs` — option lists **and** the template bindings that consume them (source-level `assert.match`); see the frontend component guidelines.

### 7. Wrong vs Correct

#### Wrong

```go
// internal/repo/routing.go — insertRuleSetExitExec
default:
    return ErrInvalidRuleSetPayload   // a new exit type is rejected at save with a vague 422

// internal/singbox/singbox.go — Render.resolve
default:
    return nil, false                 // a new exit type silently drops its rules
```

#### Correct

Handle every exit type in all four backend places, then mirror it in the contract and the frontend:

```go
// ParseExitTarget: no-target types share one branch
case ExitDirect, ExitWarp, ExitReject:
    if target.NodeID != 0 || target.CustomNodeID != 0 || target.EntryKey != "" { ... }

// insertRuleSetExitExec: exits that reference nothing may skip the projection row
case "reject":
    return nil

// Render.resolve: block via the rule action, never an outbound
case ExitReject:
    rule["action"] = "reject"
```

`routingConfig.addTarget` only resolves `managed` / `custom` (and flags `warp`), so a non-referencing type needs no change there. Then update `web/src/api/types.ts`, `RuleEditor.vue` items, and the Routing Rulesets section of `docs/api-contract.md`.

---

## Design Decisions

### Non-referencing exits may skip the projection row

**Context**: `routing_ruleset_exits` exists for FK delete protection, relay injection, revision bump surface and cycle walks. `reject` references no node or custom line.

**Decision**: write no row for `reject`. No migration was needed, so the `CHECK` constraint still lists the four referencing/parameterless kinds.

**Consequence**: `rule_index` has gaps; the update path rewrites all rows (`DELETE ... WHERE ruleset_id = ?`), so nothing dangles. Any future query must not assume one row per slot. Adding `'reject'` to the `CHECK` later would require the table-rebuild pattern in `database-guidelines.md`.

### `default_exit` cannot be `reject`

**Context**: a reject default exit black-holes every node bound to the ruleset.

**Decision**: the save path rejects it with `422 validation`; the renderer additionally treats a stored reject default as direct (defense against hand-edited rows or a future validation regression).

### Exit name `reject`, UI label 「拦截」

Mirrors the sing-box route action. `block` would suggest an outbound that does not exist in the pinned sing-box.

### No sniff action

Domain matchers keep the existing behavior (client must send the domain). Enabling sniff would widen every existing rule's match set and change the rendered shape (contract bump); it was explicitly out of scope when rulesets were introduced.

---

## Gotchas

> **Warning**: the Routing Rulesets section of `docs/api-contract.md` has drifted from code before (it claimed `default_exit` supported `direct` and `warp` only, while `buildRuleSetPayload` validates all four). Re-verify that section against the parser whenever the exit enum changes.

> **Warning**: rolling the panel back to a build without `reject` while the database holds reject rules makes `routingConfig` fail on the unknown exit type; the agent keeps its previous config and the server stops receiving updates. Remove reject rules (or keep the enum accepted in the parser) before rolling back.

- Frontend: `RoutingExit` is a single union, so `default_exit` is typed as accepting `reject` even though the backend forbids it. The default-exit selector uses a narrower item list; the backend 422 is the real guard.
