# User groups for node authorization

## Goal

Authorizing nodes per user is tedious: every user must be configured one by one.
Introduce **user groups (权限组)**: nodes and custom-node sources are bound to a
group, users join groups, and a user's effective authorization is
`group grants ∪ direct (per-user) grants`. Existing per-user configuration is
kept as the "exceptions" layer.

## Requirements

- Admin can create / edit / delete groups (name unique, optional description)
  and choose the group's nodes and custom-node sources (whole source, no
  entry-level whitelist at group level).
- A user may belong to **multiple** groups (many-to-many, `user_groups`).
- Group membership editable from both sides: group dialog (users list) and user
  detail page (group checklist); user create dialog accepts `group_ids`.
- Per-user direct node / custom-node / entry-whitelist authorization keeps
  working unchanged (`user_nodes`, `user_custom_nodes`, `user_custom_node_entries`).
- Effective authorization (agent config, eligible users, subscriptions,
  telemetry pairs, share authorization, expiry revision check, counts) uses
  `direct ∪ group`.
- Entry whitelist semantics: if a source is granted via any group, the user
  gets **all** entries of that source (group grant is the broader one); direct
  whitelist only applies when the source is direct-only.
- Any change that alters a server's effective user/node set bumps that server's
  revision in the same tx (group nodes change, membership change, group delete).
- UI shows inherited (group) grants as read-only on user detail so admins can
  distinguish direct vs inherited.

## Acceptance Criteria

- [x] Migration `0022_user_groups.sql` adds tables (`permission_groups`, `group_nodes`, `group_custom_nodes`, `user_groups`); idempotent; existing data untouched.
- [x] CRUD `/api/groups`, `GET/PUT /api/groups/{id}/users`, `GET/PUT /api/users/{id}/groups`; `POST /api/users` accepts `group_ids`.
- [x] Agent config of a server includes users granted only via a group; removing user from group / node from group revokes it and bumps revision.
- [x] Subscription for a group-only user includes group nodes and group custom sources (all entries).
- [x] `GET /api/users/{id}/nodes` returns `group_node_ids`; `GET /api/users/{id}/custom-nodes` returns `group_custom_node_ids`; `GET /api/nodes/{id}/users` returns `group_user_ids`.
- [x] Frontend: 权限组 page (list/create/edit/delete/members), user detail group checklist + inherited markers, user create group select, user list group badges.
- [x] `go test` (db/repo/web/e2e/subscription/janitor), `go vet ./...`, frontend typecheck + lint + build pass.
