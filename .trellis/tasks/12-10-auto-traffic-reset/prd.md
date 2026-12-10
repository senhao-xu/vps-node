# 自动流量重置

## Goal

为用户流量配额（`transfer_enable` vs `u + d`）增加周期性自动重置：到期把 `u`/`d` 清零、记录重置元数据、并为受影响服务器 bump revision 让 agent 重新下发该用户。对齐 Xboard 的心智模型（`reset_traffic_method` + `next_reset_at`），但落在 vps-node 的"无套餐、按用户"模型上。

## Non-Goals

- 不引入套餐/plan 实体；重置策略按用户配置。
- 不改计费口径（保持 u+d 双向，见 12-10 会话结论）。
- 不动 `traffic_records` 历史与订阅导出口径（`subscription-userinfo` 天然反映重置）。

## Proposed design（待确认）

- Migration `0027_user_traffic_reset.sql`：users 加
  `traffic_reset_mode TEXT NOT NULL DEFAULT 'none'`（枚举 `none|monthly_calendar|monthly_anniversary|yearly`）、
  `next_reset_at INTEGER`、`last_reset_at INTEGER`、`reset_count INTEGER NOT NULL DEFAULT 0`
  + `idx_users_next_reset_at`。（审查更正：`migration_identity_accounting_test.go` 的列清单只含 migration<16 的列，不需要改；新列由 `migration_user_traffic_reset_test.go` 覆盖，含旧库回填路径。）
- Repo：`ResetDueUsers(ctx, now, limit)`（扫 `next_reset_at IS NOT NULL AND next_reset_at <= ?`，
  每用户一个 tx：清零 + 计数 + 推进 `next_reset_at` + 对其服务器 `bumpRevisionExec`）；
  `next_reset_at` 计算复用 `ServerCycleStart` 的月末钳制模式。
- Worker：独立分钟级 ticker（沿用 `CustomNodeRefresher` 模式，`cmd/panel/main.go` 并入 worker 组），
  不塞进 1h 的 janitor Sweep（避免新窗口流量计到旧配额）。
- API：create/update 用户接受可选 `traffic_reset_mode`；DTO 增加
  `traffic_reset_mode/next_reset_at/last_reset_at/reset_count`；
  新增 `POST /api/users/:id/reset-traffic`（镜像 `expire-now`，手动立即重置）。
- 前端：创建/编辑对话框加"流量重置"选择；用户详情流量卡显示"下次重置"；
  详情页加"重置流量"按钮（ConfirmDialog）。
- 合同：`docs/api-contract.md` 用户章节同步（字段 + 新端点 + 语义：重置仅清零 u/d，不改历史明细）。

## Requirements

- 用户可配置重置周期（MVP 候选：不重置 / 每月1日 UTC / 每月订购日 / 每年1月1日）。
- 到期自动重置：u/d 清零、`last_reset_at`/`reset_count` 更新、`next_reset_at` 推进到下一周期。
- 重置后 agent 在下一次 config sync 恢复该用户（revision bump，同一事务）。
- 手动立即重置端点（管理员）。
- 幂等、崩溃安全（事务 + `next_reset_at <= now` 守卫）。

## Acceptance Criteria

- [ ] 设为 monthly 的用户在到期后一个扫描周期内被重置；受影响服务器 revision 增加。
- [ ] 重置后 eligibility SQL 立即视为可用；agent 收到含该用户的新配置（e2e）。
- [ ] `traffic_records` 历史不受重置影响；仪表盘合计按重置后的 u+d。
- [ ] 月末锚点钳制（1/31 → 2/28）有单测；`next_reset_at` 推进不漂移。
- [ ] 非 active 用户跳过自动重置；重新激活且调度已过期时，下个扫描周期补一次重置。

## Review outcome（2026-12-10，自审 + 独立审查）

已修复：

1. 创建后无法修改重置模式 → 用户详情“流量额度”编辑器增加重置周期下拉（`UserDetailTraffic.vue`）。
2. anniversary 无 `started_at` 时锚点漂移（且 2 月钳制会把锚点永久拉到 28）→ 统一以 `COALESCE(started_at, created_at)` 为锚点。
3. `ResetDueUsers` 文档注释与实现相反 → 改正。
4. 回显未变化的 mode / `started_at` 会重算并吞掉已到期的重置 → 仅在值真正变化时重算。
5. 单个用户失败会中断整批 → 跳过并继续，处理完再返回第一个错误。
6. 每 tick 只处理一批 500 → 单 tick 内 drain（`TrafficResetter.ResetDue` 循环）。
7. 详情卡 `v-else-if` 互斥、`last_reset_at` 不展示、时间不带年份 → 独立展示下次/上次重置，带年份。
8. update 的 `traffic_reset_mode: null` 改为回落 `none`（与 create、`expires_at: null` 语义一致）。
9. 测试缺口：过期调度只清一次、重新激活补重置、1/31→2/28 与闰年钳制、并发幂等、失败隔离、旧库回填、未变化不重算、janitor 固定时钟；修正永真断言。
10. 文案单一来源（`TRAFFIC_RESET_MODE_OPTIONS`）、守卫加 mode、时钟统一、合同补充 `started_at` 副作用与边界归属说明。

设计点决议（2026-12-10，需求方全部同意）：

- **A. bump 条件 → 已实现**：自动与手动重置都只在用户因配额耗尽被剔除、重置后恢复时才 bump（见决议 6）。`TestRevisionBumpsOnMutations` 按“未耗尽不 bump / 耗尽恢复才 bump”两个分支改写。
- **B. 手动重置推进已过期调度 → 已实现**：`ResetUserTrafficAndBump` 在 `next_reset_at <= now` 时推进到下一个边界，自动扫描不会再清一次；未来调度保持不动。
- **C. `reset_count` 混合计数 → 不拆分**：保持单列，合同写明“含自动与手动重置”；界面不展示次数，暂无影响。
- [ ] 迁移测试（全新安装默认值 + 旧库回填）通过；合同与 types.ts 同步。

## Decisions（2026-12-10 已确认）

1. 周期模式四种：`none` / `monthly_calendar`（每月1日 UTC 00:00） / `monthly_anniversary`（订购日锚点，月末钳制） / `yearly`（1月1日 UTC）。
2. 触发精度：独立分钟级 worker（`CustomNodeRefresher` 模式，`time.Minute` 硬编码，不加配置）。
3. 手动重置：`POST /api/users/:id/reset-traffic` + 详情页按钮（ConfirmDialog）。
4. 非 active 用户跳过自动重置；重新激活后若 `next_reset_at` 已过期，由 worker 在下个周期内补一次重置（配额随激活重启）。推进语义：`next_reset_at` 从**扫描时刻**（而非过期边界）取下一个周期边界——停用数月的用户只清零一次并直接调度到未来，不逐周期追赶。
5. 时区：全部 UTC（与 `server_traffic_daily`、RFC3339 桶对齐）。
6. revision bump 条件（2026-12-10 审查后修订，替代最初的无条件 bump）：agent 只消费用户的 ID/设备数/节点引用（`toUserRefs`），不读 u/d，且每次 revision 变化都会 `kernel.Start` 重载 sing-box。因此自动与手动重置都**只在用户因配额耗尽被剔除、重置后恢复时**才 bump（`transfer_enable > 0 && u + d >= transfer_enable`，与 telemetry 的 depleted 判定一致），避免每个重置事件让相关服务器无谓重载。
