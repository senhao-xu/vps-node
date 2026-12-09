# Design: user groups

## Schema (0022_user_groups.sql)

```sql
CREATE TABLE groups (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE group_nodes (group_id → groups CASCADE, node_id → nodes CASCADE, created_at, PK(group_id,node_id));
CREATE TABLE group_custom_nodes (group_id → groups CASCADE, custom_node_id → custom_nodes CASCADE, created_at, PK);
CREATE TABLE user_groups (user_id → users CASCADE, group_id → groups CASCADE, created_at, PK(user_id,group_id));
CREATE VIEW user_effective_nodes AS
  SELECT user_id, node_id FROM user_nodes
  UNION SELECT ug.user_id, gn.node_id FROM user_groups ug JOIN group_nodes gn ON gn.group_id = ug.group_id;
CREATE VIEW user_effective_custom_nodes AS (same shape for custom nodes);
```

Many-to-many join instead of `users.group_id`: avoids rebuilding the `users`
parent table (see database gotcha) and supports multiple groups.

## Read paths switched to the view

| Function | Before | After |
|---|---|---|
| `ListEligibleUsersByServer`, `ListSubscriptionNodes`, `ListUserNodePairsByServer`, `ListNodeIDsByServerWithUsers`, expiry check in revisions.go, `listServerIDsByUserExec`, `CountNodesByUserIDs`, `CountUsersByNode(IDs)` | `user_nodes` | `user_effective_nodes` |
| agent_config per-user nodes, node share authorization | `ListNodeIDsByUser` | new `ListEffectiveNodeIDsByUser` |
| `ListActiveCustomNodesByUser` | `user_custom_nodes` | `user_effective_custom_nodes` |
| subscription whitelist | `ListCustomNodeEntryKeysByUser` | new `ListEffectiveCustomNodeEntryKeysByUser` (drops sources granted by a group) |

Admin editing endpoints (`ListNodeIDsByUser`, `ListUserIDsByNode`,
`ListCustomNodeIDsByUser`, `ListCustomNodeEntryKeysByUser`) stay on direct
tables — they edit the direct layer.

`SetUserNodesAndBump` old-server set now comes from the effective view (superset; over-bump is harmless).

## Writes (repo/groups.go, all in one tx with revision bump)

- `CreateGroupAndBump(name, desc, nodeIDs, customNodeIDs)` — no members yet → no bump.
- `UpdateGroupAndBump(id, name, desc, nodeIDs, customNodeIDs)` — diff nodes; bump servers of added∪removed nodes if group has members.
- `DeleteGroupAndBump(id)` — bump servers of group nodes if group had members, then delete.
- `SetGroupUsersAndBump(groupID, userIDs)` — diff; bump servers of group nodes if membership changed.
- `SetUserGroupsAndBump(userID, groupIDs)` — servers(before) ∪ servers(after) of the user's effective nodes.
- `CreateUserWithNodesAndSubscription` gains `groupIDs`.

## API

- `GET /api/groups` → `{items: groupDTO[]}` where groupDTO = `{id,name,description,node_ids,custom_node_ids,user_count,created_at,updated_at}`.
- `POST /api/groups`, `PUT /api/groups/{id}` body `{name, description?, node_ids, custom_node_ids}`; 409 on duplicate name; 422 unknown ids / empty name.
- `DELETE /api/groups/{id}` → 204.
- `GET/PUT /api/groups/{id}/users` `{user_ids}`.
- `GET/PUT /api/users/{id}/groups` `{group_ids, groups}`.
- `userDTO.group_ids` added (list + detail).
- `GET /api/users/{id}/nodes` adds `group_node_ids`; `/custom-nodes` adds `group_custom_node_ids`; `GET /api/nodes/{id}/users` adds `group_user_ids`.

Group-level node validation: unknown → 422; disabled nodes allowed (pre-provisioning, same as node-side handlers).

## Frontend

- `api/groups.ts`, types in `api/types.ts`.
- `GroupsPage.vue` (route `/groups`, nav "权限组"): DataTable, create/edit dialog (`GroupFormDialog.vue` with node + custom-node checklists), member dialog (`GroupUsersDialog.vue`), ConfirmDialog delete.
- User detail: new group panel (checklist save); node / custom-node panels mark inherited items "来自权限组" (checked + disabled).
- User create dialog: group multi-select.
- NodeUserAuthDialog: group-inherited users shown checked/disabled with hint.
