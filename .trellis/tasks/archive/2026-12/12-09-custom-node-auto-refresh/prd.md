# 自定义节点订阅支持定时自动更新

## Goal

为 `subscription` 类型自定义节点增加可配置的定时自动更新能力：管理员可在新建/编辑表单中开启或关闭自动更新并设置更新周期，面板在后台按周期自动拉取上游订阅、更新缓存线路与流量信息，同时将订阅渲染缓存有效期对齐至该周期。

## Confirmed Facts（代码证据）

- `custom_nodes` 当前最新迁移号为 `0020`（[0020_custom_node_traffic_and_overrides.sql](file:///root/vps-node/internal/db/migrations/0020_custom_node_traffic_and_overrides.sql)），字段含 `id, name, source_type, content_enc, cached_content, cached_userinfo, fetched_at, status, created_at, updated_at, user_agent, insecure_skip_verify`。
- 面板后台任务挂载点：[cmd/panel/main.go](file:///root/vps-node/cmd/panel/main.go#L109-L115) 使用 `signal.NotifyContext` 管理生命周期，并已运行 `janitor.Run(ctx)`。
- 上游订阅拉取：[fetch.go](file:///root/vps-node/internal/subscription/fetch.go) 的 `FetchSubscriptionWithMeta` 带 5s 超时、1 MiB 上限、最多 3 次重定向，返回响应体与解析后的 `Subscription-Userinfo`。
- 渲染懒拉取：[subscriptions.go](file:///root/vps-node/internal/web/subscriptions.go#L346-L373) `fetchCustomNodeContent` 当前固定按 `subscription.CacheTTL`（5 分钟）判断缓存新鲜度。
- 编辑/新建表单：[CustomNodeFormDialog.vue](file:///root/vps-node/web/src/components/CustomNodeFormDialog.vue) 仅对 `source_type === 'subscription'` 展示上游选项（`user_agent`、`insecure_skip_verify`），`links` 来源忽略这些字段。

## Requirements

### R1：数据模型与 API 契约

- **R1.1 存储字段**：在 `custom_nodes` 表新增 `auto_refresh_enabled`（默认 `0` / 关闭）与 `auto_refresh_interval_minutes`（默认 `360` / 6 小时）。`links` 类型来源始终存为 `false` / `360` 并忽略客户端传入值。
- **R1.2 校验边界**：`auto_refresh_interval_minutes` 允许范围为 `5` ～ `43200` 分钟（5 分钟 ～ 30 天）；显式传入越界值返回 `422 validation`；创建时省略则默认为 `360`，更新时省略则保持原值。
- **R1.3 缓存保留**：仅修改 `auto_refresh_enabled` 或 `auto_refresh_interval_minutes` 时，**不得**清空既有 `cached_content`、`cached_userinfo` 与 `fetched_at`。
- **R1.4 DTO 输出**：`customNodeDTO`（列表、创建、更新、用户授权自定义节点响应）增加 `auto_refresh_enabled` 与 `auto_refresh_interval_minutes`。

### R2：后台定时刷新与渲染缓存对齐

- **R2.1 后台调度**：在 [cmd/panel/main.go](file:///root/vps-node/cmd/panel/main.go) 启动后台定时刷新协程（随主进程 `ctx` 优雅退出），按分钟级轮询 `source_type = 'subscription' AND status = 'active' AND auto_refresh_enabled = 1` 的来源；对从未拉取过或距 `fetched_at` 已达配置间隔的来源执行拉取并写回 `cached_content`、`cached_userinfo` 与 `fetched_at`。
- **R2.2 停用与失败退避**：
  - `status = disabled` 的来源不执行后台刷新；重新启用后自动恢复调度。
  - 上游拉取失败时保留旧缓存、旧流量与旧 `fetched_at`，并按配置周期在内存中记录失败退避（若管理员编辑了该节点使 `updated_at` 变更，则解除退避以便尽快重试），避免故障上游被高频重复请求。
- **R2.3 链式代理联动**：后台刷新成功且上游内容与旧 `cached_content` 确实发生变化时，递增引用该自定义节点作为链式出口的服务器 `revision`；内容未变化时仅更新缓存时间戳与流量信息，不触发无谓 Agent 重载。
- **R2.4 渲染缓存有效期对齐**：`fetchCustomNodeContent`（公开订阅与管理员分享路径）在来源开启自动更新时，使用其配置的 `auto_refresh_interval_minutes` 作为缓存 TTL；关闭自动更新时保持原有 5 分钟懒拉取 TTL。

### R3：前端表单与卡片展示

- **R3.1 新建/编辑表单**：[CustomNodeFormDialog.vue](file:///root/vps-node/web/src/components/CustomNodeFormDialog.vue) 对 `subscription` 类型展示「定时自动更新」开关（新建默认关闭）；开启后显示「更新周期」预设下拉（`30 分钟 / 1 小时 / 6 小时 / 12 小时 / 24 小时 / 自定义…`，默认 `6 小时`），选择自定义时支持数值输入与「分钟 / 小时」单位切换，并展示 `5 分钟 ～ 30 天` 范围提示与校验。
- **R3.2 列表卡片展示**：[CustomNodesPage.vue](file:///root/vps-node/web/src/pages/CustomNodesPage.vue) 在已开启自动更新的订阅卡片元数据栏展示周期标识（如 `自动更新 · 每 6 小时`）。

## Out of Scope

- 为 `links`（静态分享链接）类型提供自动更新。
- 持久化历史自动刷新日志表或失败告警通知（邮件/Webhook）。
- 改变卡片「刷新」与弹窗「更新订阅」按钮的现有手动强制刷新行为。

## Acceptance Criteria

- [x] 迁移 `0021` 可从 `0020` 平滑升级且幂等，既有记录默认 `auto_refresh_enabled = 0`、`auto_refresh_interval_minutes = 360`。
- [x] `POST /api/custom-nodes` 与 `PUT /api/custom-nodes/{id}` 支持读写 `auto_refresh_enabled` 与 `auto_refresh_interval_minutes`；越界间隔返回 `422 validation`；`links` 来源忽略这两项；修改自动更新配置不清空既有缓存与流量。
- [x] 后台定时刷新器对活跃且开启自动更新的到期订阅执行拉取，更新缓存与流量信息；内容变化时递增关联链式服务器 `revision`，内容未变时不递增；停用或未开启自动更新的来源不会被刷新；拉取失败时保留旧缓存并在周期内退避（编辑节点后解除退避）。
- [x] 开启自动更新的订阅在配置周期内拉取用户公开订阅直接命中缓存（不触发上游 5 分钟懒拉取）；关闭自动更新的订阅仍保持原有 5 分钟懒拉取行为。
- [x] 前端表单支持开关、常用预设及自定义分钟/小时输入并正确回显，卡片展示自动更新周期标识；Go 测试（含 `-race`）、`go vet` 与前端 `typecheck` / `lint` / `build` 全部通过。
