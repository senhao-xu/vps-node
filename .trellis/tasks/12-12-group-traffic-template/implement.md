# 实施清单：权限组流量配置模板

## 顺序步骤

### 阶段 1：数据层 ✅

- [x] 1. `internal/db/migrations/0028_group_traffic_template.sql`：组 4 字段、`users.traffic_source`、单组去重 SQL + `idx_user_groups_user` 唯一索引。
- [x] 2. 迁移注册（embedded FS 自动发现，无需登记）。
- [x] 3. `internal/db/migration_group_traffic_template_test.go`：升级/幂等/CHECK 约束/多组收敛（最早优先、同秒取小 id）/存量参数不变；`db_test.go` 迁移计数 27→28。

### 阶段 2：repo 层 ✅

- [x] 4. `internal/repo/groups.go`：组 DTO/CRUD 收发 4 字段（含 `ListGroupsByIDs` 第三处列清单）；`UpdateGroupAndBump` 模板变更同步成员。
- [x] 5. `internal/repo/group_template.go`：物化核心 `applyGroupTemplateToUserExec` / `rollbackUserTemplateExec` / `syncGroupTemplateToMembersExec` / `applyTemplateToUsersExec`（回退仅作用 source=group 成员；翻转判定复用 `resetBumpsAgents` 语义并 bump）。
- [x] 6. 成员路径接入：`SetGroupUsersAndBump`（移出回退）、`SetUserGroupsAndBump`（换组重物化/离开回退）、`DeleteGroupAndBump`（删前回退）、`CreateUserWithGrantsAndSubscription`（建号即物化）、`UpdateUserAndBump`（source 解析 + 模板覆盖 + 编辑字段自动转 custom）。
- [x] 7. repo 测试 `group_template_test.go`：物化、模板同步、custom 隔离、翻转 bump、回退、janitor 兼容（`ResetDueUsers`）。

### 阶段 3：web 层 ✅

- [x] 8. 组 create/update handler 与 DTO 校验（非负、重置枚举、空→none）。
- [x] 9. `PUT /users/{id}/groups` 与 create 请求 `len(group_ids) > 1` → 422。
- [x] 10. 用户 create/update `traffic_source`：`resolveTrafficSource` 校验（group+显式字段→422；无组→422；缺省=有组即 group）。
- [x] 11. web 测试 `group_template_test.go` + `groups_test.go` 矩阵改单组语义（含 422 断言）。

### 阶段 4：前端 ✅

- [x] 12. `GroupFormDialog.vue` 增加 4 字段（额度 MB/GB/TB + 重置 + 限速 + 设备）与模板语义文案。
- [x] 13. `UserCreateDialog.vue` 组单选 + 选组隐藏 4 字段并发送 `traffic_source='group'`；`UserGroupAuth.vue` 单选 + 模板摘要 chip。
- [x] 14. `UserDetailTraffic.vue` 来源徽标（跟随权限组/自定义）+ 「跟随权限组」切换按钮；`GroupUsersDialog.vue` 单组提示文案；`api/types.ts` 类型扩展。
- [x] 15. `vue-tsc` + `vite build` + `eslint` 通过。

### 阶段 5：收尾 ✅

- [x] 16. 全量验证：`go build/vet/gofmt`、`go test ./...`（全绿）、`-race`（repo/db/janitor/web）、web `typecheck/build/lint/test`。
- [x] 17. `docs/api-contract.md` 契约最小 diff（GroupDTO 4 字段、userDTO `traffic_source`、单组 422、组维度 409、模板同步语义）。
- [ ] 18. 提交前：备份 SQLite（部署侧既有流程）；git commit 由用户执行。

## 验证命令

```bash
go test ./internal/db/ -run TestMigrationGroupTrafficTemplate
go test ./internal/repo/ -run 'Group|TrafficReset'
go test ./internal/web/ -run 'Group|User'
go build ./... && go vet ./...
cd web && npm run build && npm run lint   # 以 Makefile / package.json 实际脚本为准
make test   # 若存在聚合目标
```

## 风险文件与回滚点

- 高风险：`internal/repo/groups.go`（组删除 CASCADE 与回退顺序）、`internal/repo/users.go`（更新路径 source 切换）、`0028` 迁移 SQL（去重规则）。
- 回滚点：迁移前备份 SQLite；阶段 1~3 每阶段结束可独立提交，前端阶段独立于后端行为。
- 漂移防线：所有组→用户参数写入必须经 design.md §3.2 清单中的统一函数；review 时 grep `traffic_source` 确认无旁路 UPDATE。

## task.py start 前检查

- [ ] prd.md / design.md / implement.md 三件套齐备且与最新决策一致。
- [ ] 用户已明确批准最终规划摘要。
- [ ] 实施前按 trellis-before-dev 读取 `internal/db`、`internal/repo`、`internal/web`、`web` 对应 spec。
