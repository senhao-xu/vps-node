# Group-level entry whitelist for custom nodes (权限组选择指定线路)

## Goal

Today a permission group grants a custom-node source (share link / subscription
URL) as a whole: every member gets **all** lines of that source, and per-line
selection is only possible in the per-user "单独授权" layer. Admins who want a
subset of lines per audience must split sources or configure users one by one.

Introduce a **group-level entry whitelist** (`group_custom_node_entries`,
mirroring `user_custom_node_entries`): per group, per granted source, admins can
pick specific lines in the group form. Users inherit the group's line scope.

## Requirements

- Migration `0025_group_custom_node_entries.sql`: table
  `(group_id, custom_node_id, entry_key)` PK, FKs cascade from
  `permission_groups` and `custom_nodes`; idempotent; existing data untouched.
- Group CRUD (`POST/PUT /api/groups`) accepts an optional
  `custom_node_entries` field (`[{custom_node_id, entry_keys}]`); `GroupDTO`
  echoes it. Validation mirrors the user side: every referenced source must
  appear in `custom_node_ids`, keys are 64-char lowercase hex, blanks/duplicates
  dropped; omitted field clears the whitelists (full-update contract).
- Effective whitelist semantics at subscription render time (per user, per
  source):
  - Source granted via **any group**: the group side decides the line scope —
    union of the granting groups' whitelists; if **any** granting group leaves
    the source unrestricted (no whitelist rows), the source is fully allowed.
    A direct entry whitelist on a group-granted source stays ignored (existing
    "group grant is the broader one" rule preserved).
  - Source granted **direct-only**: direct whitelist applies unchanged.
- No agent/revision impact: group entry changes only affect subscription
  output, never the agent config (no server revision bumps beyond what node
  changes already do).
- `GET/PUT /api/users/:id/custom-nodes` adds read-only
  `group_custom_node_entries` (per-source scope the user's groups impose;
  absent = all entries) so the UI can render inherited chips accurately.
- Frontend 权限组 form: each granted custom node shows its line scope
  (全部线路 / 已选 N 条) with a 「选择线路」 button reusing
  `CustomNodeEntryPickerDialog`; unchecking a source drops its selection.
- User detail node-auth panel: inherited chip shows 「权限组 · 全部线路」 or
  「权限组 · N 条线路」 and its tooltip explains the scope is managed in the
  group; per-source entry picking for group-granted sources stays disabled.
- Docs `docs/api-contract.md` updated for both endpoints.

## Acceptance Criteria

- [ ] Migration creates the table + index, is idempotent, and cascades on
      `permission_groups` / `custom_nodes` delete (db test).
- [ ] Group create/update echo `custom_node_entries`; invalid payloads get
      `422` (source not granted, malformed key); omitted field clears (web test).
- [ ] Effective whitelist: group whitelist overrides direct for group-granted
      sources; two restricting groups on one source union; one unrestricted
      group wins over restricting ones; direct-only sources unchanged (web test).
- [ ] Subscription output for a group-only user honors the group whitelist.
- [ ] User custom-nodes API returns `group_custom_node_entries`.
- [ ] Group form can pick lines per source and saves round-trip; user page
      chips reflect the inherited scope (typecheck + lint + build pass).
- [ ] `go test ./...`, `go vet ./...` pass.
