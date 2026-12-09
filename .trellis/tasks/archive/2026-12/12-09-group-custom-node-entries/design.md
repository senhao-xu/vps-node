# Design: group-level custom-node entry whitelist

## Semantics (the core decision)

A source can be authorized to a user through the direct layer
(`user_custom_nodes` + optional `user_custom_node_entries` whitelist) and/or
through any number of groups (`group_custom_nodes` + optional new
`group_custom_node_entries` whitelist). Missing whitelist rows mean "all
entries" — same as the user side.

Effective whitelist at render time (`ListEffectiveCustomNodeEntryKeysByUser`):

| Source granted via | Effective scope |
|---|---|
| any group, at least one granting group has **no** whitelist | **all entries** (unrestricted grant wins over restricting ones) |
| groups only, every granting group restricted | **union** of those groups' whitelists |
| group(s) + direct | group scope decides; direct whitelist ignored (unchanged rule: group grant is the broader one) |
| direct only | direct whitelist (unchanged) |

Backward compatible: existing groups have no entry rows → every group-granted
source stays unrestricted; the previous `delete(entries, id)` behavior for
group-granted sources is preserved by the "unrestricted wins" rule.

Two restricting groups union (never intersect): more grants never remove
access, consistent with `direct ∪ group` for the source set.

## Schema (0025_group_custom_node_entries.sql)

```sql
CREATE TABLE group_custom_node_entries (
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, custom_node_id, entry_key)
);
CREATE INDEX idx_group_custom_node_entries_node ON group_custom_node_entries (custom_node_id);
```

Mirrors `0010_user_custom_node_entries.sql`; index on `custom_node_id` mirrors
`idx_group_custom_nodes_node` (cascade / per-source lookups).

No revision bump anywhere for entry changes: custom nodes never reach the
agent config. `UpdateGroupAndBump` keeps bumping only for node-set changes.

## Repo (internal/repo/groups.go)

- `Group` / `GroupParams` gain `CustomNodeEntries map[int64][]string`
  (source → keys; only non-empty whitelists represented; missing = all).
- Loading: `getGroupExec` / `ListGroups` / `ListGroupsByIDs` read
  `group_custom_node_entries` (a small helper over `queryInt64Pairs`-style
  scanning, keyed group → source → sorted keys).
- `insertGroupGrantsExec` writes entries only for granted sources, dedupe +
  drop blanks (mirror `SetUserCustomNodesAndEntries`).
- `UpdateGroupAndBump` deletes `group_custom_node_entries WHERE group_id = ?`
  as part of the full replace (same tx as the rest).
- New read methods (runtime/subscription path):
  ```go
  // unrestricted group-granted sources: any granting group without whitelist rows
  ListGroupUnrestrictedCustomNodeIDsByUser(ctx, userID) ([]int64, error)
  // SELECT DISTINCT gc.custom_node_id FROM user_groups ug
  //  JOIN group_custom_nodes gc ON gc.group_id = ug.group_id
  //  LEFT JOIN group_custom_node_entries gce
  //    ON gce.group_id = gc.group_id AND gce.custom_node_id = gc.custom_node_id
  // WHERE ug.user_id = ? AND gce.custom_node_id IS NULL

  // union of restricting whitelists across the user's groups (group-granted only)
  ListGroupCustomNodeEntryKeysByUser(ctx, userID) (map[int64]map[string]struct{}, error)
  // SELECT DISTINCT gce.custom_node_id, gce.entry_key FROM user_groups ug
  //  JOIN group_custom_nodes gc ON gc.group_id = ug.group_id
  //  JOIN group_custom_node_entries gce
  //    ON gce.group_id = gc.group_id AND gce.custom_node_id = gc.custom_node_id
  // WHERE ug.user_id = ?
  ```
- `ListEffectiveCustomNodeEntryKeysByUser` rewrite:
  ```go
  entries := direct whitelists
  for _, id := range unrestricted { delete(entries, id) }   // any unrestricted group → all
  for id, keys := range groupKeys { entries[id] = keys }     // restricted group scope wins over direct
  return entries
  ```
  (groupKeys joins `group_custom_nodes` so entries can't leak for non-granted
  sources; the write path also enforces entries ⊆ granted sources.)

## API (internal/web)

- Reuse `customNodeEntrySelectionDTO` (`{custom_node_id, entry_keys}`) and
  `validateCustomNodeEntries(selections, customNodeIDs)` from
  `internal/web/custom_nodes.go` — same package, zero duplication.
- `groupDTO` / `groupRequest` gain `custom_node_entries`
  (`[]customNodeEntrySelectionDTO`, only non-empty whitelists echoed, stable
  order via `toEntrySelections`).
- `parseGroupRequest`: `entries, err := validateCustomNodeEntries(req.CustomNodeEntries, customNodeIDs)`.
  Omitted (nil) → empty map → cleared. `PUT` keeps requiring `node_ids` /
  `custom_node_ids` (unchanged); `custom_node_entries` stays optional like the
  user-side PUT.
- `userCustomNodesResponse` gains
  `GroupCustomNodeEntries []customNodeEntrySelectionDTO \`json:"group_custom_node_entries"\``
  — the scope the user's groups impose (union of restricted groups, minus
  unrestricted ones; absent = all). Computed in `handleUserCustomNodesGet/PUT`
  from the same repo reads that feed `ListEffectiveCustomNodeEntryKeysByUser`;
  simplest: add a repo helper `ListGroupCustomNodeEntryScopeByUser` returning
  that map (unrestricted dropped from keys) and have
  `ListEffectiveCustomNodeEntryKeysByUser` call it, so handler + render share
  one definition.

## Frontend (web/src)

- `api/types.ts`: `Group.custom_node_entries: CustomNodeEntrySelection[]`;
  `GroupInput.custom_node_entries?: CustomNodeEntrySelection[]`;
  `UserCustomNodes.group_custom_node_entries: CustomNodeEntrySelection[]`.
- `GroupFormDialog.vue`:
  - state `selectedCustomEntries: Record<number, string[]>` seeded from
    `group.custom_node_entries` on open; unchecking a source drops its record;
  - per-item chip `全部线路` / `已选 N 条` + 「选择线路」 button opening the
    existing `CustomNodeEntryPickerDialog` (one dialog instance, current source
    in a ref — same pattern as `UserNodeAuth.vue`);
  - header label: `自定义节点`（drop the hardcoded 全部线路 wording）;
  - submit payload builds `custom_node_entries` from selected sources with
    non-empty whitelists.
- `UserNodeAuth.vue`:
  - new prop `groupCustomNodeEntries: CustomNodeEntrySelection[]`;
  - inherited chip: keys present → `权限组 · N 条线路`, else `权限组 · 全部线路`;
    tooltip 「线路范围由权限组决定，请在权限组中修改」; 「选择线路」 stays
    disabled for group-granted sources with the updated tooltip.
- `UserDetailPage.vue`: read `group_custom_node_entries` from the custom-nodes
  GET/PUT responses and pass it into `UserNodeAuth` (echo on save, same as the
  other fields).

## Tests

- `internal/db/migration_group_custom_node_entries_test.go`: upgrade path from
  the pre-0025 schema, table+index exist, idempotent, cascades from
  `permission_groups` and `custom_nodes` (mirror the 0010 test).
- `internal/db/db_test.go` + `internal/db/migration_user_groups_test.go`:
  add `group_custom_node_entries` / index to the table lists and cascade checks.
- `internal/web/groups_test.go`:
  - extend `TestGroupCustomNodeOverridesDirectWhitelist` with restricted
    variants or add a focused test: group whitelist overrides direct; two
    restricting groups union; unrestricted group wins; direct-only unchanged;
    `GET /api/users/:id/custom-nodes` echoes `group_custom_node_entries`.
  - create/update echo + 422 validation cases (source not granted, bad key).
- Subscription render coverage: extend the existing subscription/custom-source
  test to render through a group whitelist (group-only user, restricted source
  outputs only the allowed lines).

## Docs

`docs/api-contract.md`: GroupDTO + create/update body gain
`custom_node_entries`; semantics paragraph updated (group scope wins, unions,
unrestricted wins, direct ignored for group-granted sources);
`GET/PUT /api/users/:id/custom-nodes` documents `group_custom_node_entries`.

## Rollout / rollback

Single additive migration (new table only, no rebuilds); reverting the feature
is a code revert — the table is inert if unused. No backfill needed.
