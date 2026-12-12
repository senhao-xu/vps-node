# 设计：权限组流量配置模板

## 1. 架构与边界

采用**物化（materialize）**方案：用户行继续作为 4 个参数的单一读取源，"继承"只是写入侧的规则。

```text
permission_groups (模板 4 字段)
        │  写入侧解析（事务内物化函数）
        ▼
users.transfer_enable / traffic_reset_mode / speed_limit / device_limit
users.traffic_source = 'group' | 'custom'   ← 继承标志
        │  读取方（零改动）
        ▼
janitor ResetDueUsers · agent_config · subscriptions
```

- 读取方（janitor / Agent 下发 / 订阅）不感知组，行为与今天完全一致。
- 所有"组 → 成员"的参数流转收敛到一个 repo 物化函数，在调用方事务内执行，杜绝副本漂移。
- 权衡：物化多一份副本数据；换取 janitor/agent/订阅零改动、查询零 join、与 0027 既有调度完全兼容。动态解析方案需要改 3 个读取方 + due-scan SQL，改动面与风险显著更大，故否决。

## 2. 数据模型（migration 0028_group_traffic_template.sql）

```sql
-- 组模板
ALTER TABLE permission_groups ADD COLUMN transfer_enable INTEGER NOT NULL DEFAULT 0;
ALTER TABLE permission_groups ADD COLUMN traffic_reset_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (traffic_reset_mode IN ('none', 'monthly_calendar', 'monthly_anniversary', 'yearly'));
ALTER TABLE permission_groups ADD COLUMN speed_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE permission_groups ADD COLUMN device_limit INTEGER NOT NULL DEFAULT 0;

-- 用户继承标志（存量默认 custom → 行为零变化）
ALTER TABLE users ADD COLUMN traffic_source TEXT NOT NULL DEFAULT 'custom'
    CHECK (traffic_source IN ('custom', 'group'));

-- 单组收敛：先按迁移规则删除多余行，再加唯一索引强制
CREATE UNIQUE INDEX idx_user_groups_user ON user_groups (user_id);
```

迁移数据步骤（与索引同一事务/脚本内，遵循 0022/0025/0027 的迁移测试模式）：

1. 删除多余组关系：每个 `user_id` 保留 `MIN(created_at)`，并列取 `MIN(group_id)`。
   参考 SQL 形态：
   ```sql
   DELETE FROM user_groups WHERE rowid IN (
     SELECT ug.rowid FROM user_groups ug
     JOIN user_groups keep
       ON keep.user_id = ug.user_id
      AND (keep.created_at < ug.created_at
           OR (keep.created_at = ug.created_at AND keep.group_id < ug.group_id))
   );
   ```
   实现时以测试锁定"最早保留"语义。当前线上数据仅 1 个权限组，此去重对真实数据为空操作，仅作防御（保证 `CREATE UNIQUE INDEX` 不因备份/测试库残留行而失败）。
2. 再建唯一索引；存量组授权关系本身不变（保留组的节点/线路授权不动）。

## 3. Repo 层（internal/repo）

### 3.1 模板物化核心

```go
// applyGroupTemplateToUser 在事务内把 group 的 4 字段写到 user 行，
// 重算 next_reset_at；返回是否发生"耗尽↔未耗尽"翻转（调用方决定 bump）。
func applyGroupTemplateToUserExec(ctx, tx, userID, groupID int64, now time.Time) (flipped bool, err error)
```

- 读取组 4 字段 → `UPDATE users SET transfer_enable=?, traffic_reset_mode=?, speed_limit=?, device_limit=?, next_reset_at=?, updated_at=? WHERE id=?`。
- `next_reset_at` 用 `ComputeNextTrafficReset(mode, anchor, now)`；mode=none 时置 NULL。锚点沿用 `COALESCE(started_at, created_at)`（对齐 `internal/repo/traffic_reset.go:101` 的 due-scan 语义）。
- 翻转判定复用 `resetBumpsAgents`（`internal/repo/traffic_reset.go:84`）：仅当旧状态耗尽而新状态未耗尽（或反向）才需要 bump。

```go
// SyncGroupTemplateToMembers：组模板变更后批量刷新成员
// RollbackUsersToDefaults：移出组/删组时回退 0/none/0/0 + next_reset_at NULL + traffic_source='custom'
```

- 批量路径：`SELECT id FROM users JOIN user_groups … WHERE traffic_source='group'` 后逐用户事务处理（成员数量级小，对齐 `ResetDueUsers` 的逐用户事务风格），翻转者收集 serverID 后 bump。
- 全部在调用方开启的事务内执行；repo 对外暴露 `UpdateGroupTemplateAndSync(ctx, groupID, fields, now)` 一类组合入口，保证"改组 + 刷成员"原子。

### 3.2 写入点清单（全部调用 3.1）

| 写入点 | 行为 |
|---|---|
| 组更新（模板字段变化） | SyncGroupTemplateToMembers |
| 用户加入组（组授权保存、创建用户选组） | 若 source=group → applyGroupTemplateToUser |
| 用户移出组 | source=group → RollbackUsersToDefaults |
| 删除组 | 事务内先对成员 Rollback 再依赖 CASCADE 删关系 |
| 用户编辑 API 改 4 字段之一 | source 置 'custom'，值按请求写入 |
| 用户切回"跟随组" | applyGroupTemplateToUser + source='group' |

### 3.3 janitor / Agent / 订阅

零改动。`ResetDueUsers` 的 due-scan（`traffic_reset_mode != 'none' AND next_reset_at <= now`）对物化值天然生效；mode=none 的继承用户行上即为 none，不会被扫描。

## 4. API 契约（internal/web）

- 组 DTO（create/update/response）增加 4 字段；校验：非负、reset_mode 枚举。
- 用户组授权：`PUT /users/{id}/groups` body 仍为 `{ "group_ids": [...] }`，后端校验长度 ≤ 1，>1 返回 400（错误信息说明单组约束）；响应维持 `group_ids` 数组（长度 0/1）以最小化前端类型改动。
- 用户更新 DTO 增加 `traffic_source`：
  - `custom`（或缺省）→ 请求中 4 字段照常生效，写 custom；
  - `group` → 请求中 4 字段被忽略，按所属组物化；用户无组时 400。
- 用户/组列表与详情响应补充新字段，前端展示来源。

## 5. 前端（web/src）

- `GroupFormDialog.vue`：新增"流量额度（GB）/ 重置策略（复用 `RESET_MODE_OPTIONS`）/ 限速 / 设备数"字段 + 模板语义说明文案。
- `UserCreateDialog.vue`、`user/UserGroupAuth.vue`：组选择 chips 由多选改单选（radio 语义）；新建选组默认 `traffic_source='group'`（未选组为 custom）。
- 用户详情/编辑流量区：显示来源徽标——"跟随权限组〈组名〉（额度·周期·限速·设备）"或"自定义"；"跟随/自定义"开关切换即调 4.2 的 API。source=group 时 4 个输入禁用并回显物化值。
- `GroupUsersDialog.vue`、`UsersPage.vue`、`UserNodeAuth.vue` 等处展示逻辑按单组适配（徽标、计数文案）。

## 6. 兼容与回滚

- 存量用户 `traffic_source` 默认 `custom`：迁移前后所有用户的有效参数逐字节一致（AC7）。
- 迁移不修改任何组的节点/线路授权与用户-保留组的授权。
- 回滚 = 反向迁移（删列/删索引/恢复多组行不可自动恢复）→ 发布前备份 SQLite 文件；`deploy/` 流程已有备份习惯则沿用。
- 存量多组用户授权收缩风险已消除（当前线上仅 1 个权限组，去重为空操作）；仍建议迁移前备份 SQLite（`deploy/` 既有流程）。

## 7. 测试策略

- 迁移测试：镜像 `internal/db/migration_user_groups_test.go` / `migration_user_traffic_reset_test.go` 结构——建 legacy 数据 → 跑迁移 → 断言单组保留最早、存量 custom。
- repo 测试：物化/回退/翻转 bump/无组用户 400 分支；复用 `traffic_reset_test.go` 的假时钟风格。
- web 层：DTO 校验（>1 组 400、source=group 忽略字段）、组 CRUD 收发。
- 前端：手动验收 AC10 + 既有组件测试风格（如有）。
