# 权限组流量配置模板

## Goal

权限组从"纯节点授权集合"升级为"配置模板"：组上可配置流量额度、重置策略、限速、设备数四项参数；成员用户整包继承，用户可切换为自定义覆盖。同时把用户与权限组的关系收敛为一对一（一个用户最多属于一个组）。

用户价值：管理员按"套餐"批量管理用户参数，调整组配置即可让所有跟随成员即时生效，无需逐用户修改。

## Background（勘察确认的现状）

- 用户级参数已在 `users` 表：`transfer_enable`（额度，0=不限）、`u`/`d`（用量）、`speed_limit`、`device_limit`（`internal/db/migrations/0001_init.sql:14-22`）。
- 重置策略已实现：`0027_user_traffic_reset.sql` 提供 `traffic_reset_mode`（none / monthly_calendar / monthly_anniversary / yearly）+ `next_reset_at`；janitor 经 `ResetDueUsers` 定时重置（`internal/repo/traffic_reset.go:96`）；额度耗尽翻转时 bump server revision 触发 Agent 同步（`internal/repo/traffic_reset.go:84`）。
- 权限组现状是纯授权集合：`permission_groups` + `group_nodes` + `group_custom_nodes` + `user_groups`，无任何参数字段（`internal/db/migrations/0022_user_groups.sql`）。
- **当前用户-组是多对多**：`user_groups` PK 为 `(user_id, group_id)`，前端多处多选（`web/src/components/UserCreateDialog.vue:286`"权限组（可多选）"、`web/src/api/groups.ts:35` `putUserGroups(userId, groupIds: number[])`）。
- Agent / 订阅输出只读 `users` 行（`internal/web/agent_config.go:84`、`internal/repo/subscriptions.go:95`），不感知组。

## Key Decisions（用户已拍板）

| # | 决策 | 结论 |
|---|------|------|
| D1 | 组配置语义 | 方案 A：组 = 配置模板，成员继承，用户显式设置可覆盖（否决 B 组级共享流量池 / C 叠加取最严） |
| D2 | 成员关系 | 收敛为单组：一个用户最多属于一个组，DB 层强制；存量多组用户迁移保留最早加入的一个 |
| D3 | 模板范围 | 4 字段：流量额度 + 重置策略 + 限速 + 设备数（含限速与设备数，非仅流量） |
| D4 | 继承粒度 | 整包继承：用户要么 4 字段全部跟随组（source=group），要么全部自定义（source=custom） |

## Requirements

### R1 组模板字段（组 CRUD）

- `permission_groups` 新增 `transfer_enable`、`traffic_reset_mode`、`speed_limit`、`device_limit`，默认值与用户表同语义（0=不限 / none=不重置）。
- 组创建/编辑 API 与组表单（GroupFormDialog）收发并回显这 4 个字段；表单注明"成员用户未自定义时整包生效"。

### R2 用户继承标志与整包继承

- `users` 新增继承来源标志（默认 `custom`，保证存量用户行为零变化）。
- `source=group` 的用户：4 个字段的有效值 = 所属组模板值（物化在用户行上，读取方零改动）。
- 用户编辑 API 修改任一模板覆盖字段时，来源自动切换为 `custom`；UI 提供"跟随权限组 / 自定义"开关并显示当前生效值与来源。

### R3 物化同步（单一写入点）

- 组模板变更 → 批量刷新全部 `source=group` 成员行的 4 字段与 `next_reset_at`（复用 `ComputeNextTrafficReset`）。
- 成员加入组且 source=group → 物化该组模板；用户移出组或组被删除 → source=group 的用户回退系统默认（额度 0 / mode none / 限速 0 / 设备 0）。
- 额度变化导致"耗尽 ↔ 未耗尽"翻转的成员，bump 其 server revisions（对齐 `resetBumpsAgents` 语义，`internal/repo/traffic_reset.go:84`）。
- janitor、Agent 下发、订阅输出**零改动**（继续读用户行）。

### R4 单组收敛

- `user_groups` 增加 user_id 唯一约束；用户组授权 API 校验至多 1 个组，超限返回 400。
- 存量迁移：每个多组用户保留 `created_at` 最早（并列取 group_id 最小）的一条，其余删除。
- 前端全部改为单选交互（创建用户、用户组授权、组用户弹窗、用户列表徽标）。

## Acceptance Criteria

- [ ] AC1 组 CRUD 持久化并回显 4 个模板字段；不填时默认不限/不重置。
- [ ] AC2 新建用户选择组且 source=group → 用户行物化组 4 字段与 `next_reset_at`。
- [ ] AC3 修改组模板 → 所有 source=group 成员行同步更新；额度由耗尽转为未耗尽的成员触发 server revision bump（Agent 下次同步拿到新配置）。
- [ ] AC4 用户切到自定义并修改额度 → source=custom，此后组模板变更不再影响该用户。
- [ ] AC5 source=group 用户被移出组 → 4 字段回退默认并按需 bump。
- [ ] AC6 删除组 → source=group 成员回退默认，组关联数据按现有 CASCADE 清理。
- [ ] AC7 迁移后每个用户至多一条 `user_groups`；存量用户 source=custom，迁移前后有效参数一致。
- [ ] AC8 janitor 对 source=group 用户按物化后的 mode 正常重置（复用现有测试模式验证）。
- [ ] AC9 组授权 API 收到 >1 个组时返回 400。
- [ ] AC10 前端：组表单含 4 字段；用户创建/组授权为单选；用户详情显示来源徽标与跟随/自定义切换。
- [ ] AC11 迁移有测试，镜像既有 `migration_*_test.go` 模式（含 0027 用例风格）。

## Out of Scope

- 方案 B（组级共享流量池）与按字段继承（D1/D4 已否决）。
- 组模板覆盖线路白名单、UA 等其他配置。
- 套餐/订单/支付类能力。
- 多组并存的向后兼容（明确收敛为单组）。

## Risks

- ~~存量多组用户授权收缩~~ **已消除**（用户确认当前线上仅 1 个权限组，真实数据不存在多组用户，去重迁移为空操作）。去重 SQL 保留为防御性步骤：仅防还原备份/测试库中的残留多组行导致建唯一索引失败，不改变任何真实用户数据。
- 物化方案下"组配置与用户行副本"可能因漏掉写入点而漂移——所有变更必须收敛到同一个物化函数并在事务内执行。
- `next_reset_at` 重算需与 janitor 的 due-scan 值语义一致（stale schedule 只清一次、不回放），避免重置风暴。

## Artifact Status

- `prd.md`：已完成收敛（本文件）。
- `design.md`：已编写（数据模型、物化流程、API 契约、迁移策略）。
- `implement.md`：已编写（分步实施清单与验证命令）。
