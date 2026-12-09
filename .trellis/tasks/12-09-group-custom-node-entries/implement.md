# Implement: group-level custom-node entry whitelist

Ordered checklist. Run validation after each stage; commit points at the end
(Phase 3.4).

## Stage 1 — DB migration + db tests

- [ ] `internal/db/migrations/0025_group_custom_node_entries.sql` per design.
- [ ] `internal/db/migration_group_custom_node_entries_test.go` (upgrade,
      idempotency, cascade from both parents — mirror
      `migration_user_custom_node_entries_test.go`).
- [ ] Add table + index to `internal/db/db_test.go` list and
      `internal/db/migration_user_groups_test.go` (table list + cascade list).
- [ ] `go test ./internal/db/`

## Stage 2 — repo layer

- [ ] `internal/repo/groups.go`: `Group`/`GroupParams` gain
      `CustomNodeEntries`; load in `getGroupExec` / `ListGroups` /
      `ListGroupsByIDs`; write in `insertGroupGrantsExec`; delete+rewrite in
      `UpdateGroupAndBump`.
- [ ] New reads: `ListGroupUnrestrictedCustomNodeIDsByUser`,
      `ListGroupCustomNodeEntryKeysByUser`,
      `ListGroupCustomNodeEntryScopeByUser`; rewrite
      `ListEffectiveCustomNodeEntryKeysByUser` per design (keep the existing
      comment contract updated).
- [ ] `go test ./internal/repo/` `go vet ./...`

## Stage 3 — web handlers + tests

- [ ] `internal/web/groups.go`: DTO/request gain `custom_node_entries`;
      `parseGroupRequest` validates via `validateCustomNodeEntries`; handlers
      pass through.
- [ ] `internal/web/custom_nodes.go`: `userCustomNodesResponse` +
      `handleUserCustomNodesGet/PUT` populate `group_custom_node_entries`.
- [ ] Tests in `internal/web/groups_test.go` (echo / 422 / effective-scope
      matrix per design) + subscription render test for group whitelist.
- [ ] `go test ./internal/web/...` (includes subscription + e2e suites if
      package-scoped; otherwise `go test ./...`).

## Stage 4 — frontend

- [ ] `web/src/api/types.ts`: `Group`, `GroupInput`, `UserCustomNodes`
      (`group_custom_node_entries`) — check the exact response type name used
      at `UserDetailPage.vue` (around line 100) before editing.
- [ ] `web/src/components/GroupFormDialog.vue`: entries state + picker reuse +
      chip + payload; label copy update.
- [ ] `web/src/components/user/UserNodeAuth.vue`: prop, chip, tooltips.
- [ ] `web/src/pages/UserDetailPage.vue`: fetch + pass + saved-echo.
- [ ] `cd web && npm run typecheck && npm run lint && npm run build`

## Stage 5 — docs + wrap-up

- [ ] `docs/api-contract.md`: groups section + user custom-nodes section.
- [ ] Full gate: `go test ./...`, `go vet ./...`, web typecheck/lint/build.
- [ ] Spec update (3.3) + commit (3.4).

## Validation commands

```bash
go test ./...
go vet ./...
cd web && npm run typecheck && npm run lint && npm run build
```

## Rollback points

Each stage is independently revertible; the migration is additive and inert
without the new code paths.
