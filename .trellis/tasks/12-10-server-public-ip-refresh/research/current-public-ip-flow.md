# Research: 公网 IP 上报链路与访问统计默认值（现状）

> 基于 commit `90ad4e7`（fix(agent): distinguish a failed IPv6 probe from having no IPv6）的只读调研。
> 行号为该提交时的位置，仅作定位参考。

## 1. 公网 IP：两套字段

| 字段 | 来源 | 用途 |
|---|---|---|
| `servers.ip` / `servers.ipv6` | 管理员在「编辑服务器」手填（`ServerFormDialog.vue`，可留空） | 展示 `manual \|\| observed`；新建节点时作为入口地址默认值（`NodeFormDialog.vue:104,116`） |
| `servers.observed_ip` / `observed_ipv6` | Agent 心跳上报，面板在 `handleAgentHeartbeat` 写入 | 仅展示；页面标题、服务器列表、节点列表的回退显示 |

- 规范：`observed_*` 永不覆盖手动的 `servers.ip / ipv6`（`.trellis/spec/backend/database-guidelines.md:114`）。
- 订阅渲染不读取 `servers.ip`（`internal/subscription` 无引用）；节点地址存于 `nodes.address`。
- 服务器详情页「网络与标识」卡片：`web/src/pages/ServerDetailPage.vue:711-787`。IPv4/IPv6 两行只显示手动值（空则 `—`），观测值单独成行；卡片头右侧目前只有地区徽标 `.flag-badge`（`:712-720`）。

## 2. Agent 侧探测与缓存（`internal/agentruntime/publicip.go`）

- 端点：v4 `https://api.ipify.org`、v6 `https://api6.ipify.org`；可用配置覆盖；静态 `public_ip` / `public_ipv6` 优先（`:60-75`、`lookup` 开头）。
- 缓存：成功 30 分钟（`publicIPCacheTTL`，`:17`）；失败后 5 分钟负缓存（`publicIPFailTTL`，`:18`）；单次请求超时 5 秒（`:19`）。
- `lookup`（`:100-142`）流程：静态值直返 → （v6）`hasIPv6Route()` 为假则清空 v6 缓存并返回空结果（明确「无 IPv6」）→ 命中 TTL 缓存直返 → 命中失败负缓存则返回「旧值 + `ProbeFailed`」→ 否则 `fetch`。
- `fetch` 失败时返回「上次确认的地址 + `ProbeFailed=true`」，不会把已知地址清空（`:134-139`）。
- `Get(ctx) string` 取 v4；`Get6(ctx) PublicIPResult{Address, ProbeFailed}` 取 v6（`:77-86`）。
- 测试辅助：`withIPv6Route(p, bool)`（`publicip_test.go:13-16`）可在无 IPv6 的机器上固定路由判定。

## 3. 心跳链路

- Agent：`Loop.heartbeatPass(ctx, nudge)`（`internal/agentruntime/loop.go:268-313`）采集指标 → 组装 `agentclient.HeartbeatRequest`（`:290-295` 附带 `PublicIP` / `PublicIPv6` / `PublicIPv6ProbeFailed`）→ `client.Heartbeat` → 校验 `server_id` → `reconcileSeq` → `observeDetectionEpoch` → 版本变化则 `nudge()` 触发配置同步。
- `Loop.Run`（`:118-181`）：单 goroutine `select`，包含 `hbTicker`、`syncTicker`、`syncNow`（缓冲 1 的即时同步通道）、`telemetryTicker`。所有 pass 串行，无并发。
- 面板：`POST /api/agent/heartbeat`（`internal/web/agent.go:100-166`）→ 校验 → `RecordHeartbeat`（写指标、`last_seen_at`、`observed_ip`、`observed_ipv6`）→ 读 revision / 各流 seq / detection epoch → 返回 `map[string]any`（`:156-165`）。
- 面板 → Agent 的全部指令都经由心跳响应：`server_revision`、`detection_epoch`。Agent 纯轮询。
- 默认心跳周期 30 秒（`internal/config/config.go:25`），面板可用 `heartbeat_interval_seconds` 覆盖（`internal/web/agent.go:19`）。
- 解码：面板 `decodeJSON`（`internal/web/respond.go:83-96`）用标准 `json.Decoder`，未知字段被忽略；Agent 端 `encoding/json` 同理 → 新增可选字段双向兼容。
- 现有测试夹具：
  - `internal/web/observed_ip_test.go:11-55` `newHeartbeatHarness`（发心跳、读 `observed_ip`；不返回心跳响应体）。
  - `internal/agentruntime/loop_test.go:1089-1125` `newHeartbeatTestLoop(t, serverID, state, body, onRequest...)`：桩面板，固定心跳响应 `body`，可观测每次心跳请求体。测试直接调用 `loop.heartbeatPass(ctx, func(){})`。
  - `internal/e2e/agent_flow_test.go`：真实面板 + 真实 `Loop`，用 `loop.SyncOnce` / `loop.TelemetryOnce` 驱动（`:116,141`）。`Loop.SyncOnce` / `TelemetryOnce` 定义于 `loop.go:195-201`。

## 4. 「面板请求 Agent 执行」的既有先例

- 检测框架（`internal/repo/detection.go`、`internal/web/detection_admin.go`、`agent_detection.go`、`internal/agentruntime/detection.go`）：管理员建 `detection_runs` 行并 bump epoch → 心跳响应带 `detection_epoch` → Agent 拉取 pending → 执行 → 上报。适合「有结果快照、需要历史」的检测任务；承载一次性的缓存刷新需要新增检测类型、repo 完成事务、TS 类型/标签与面板轮询状态，代价偏高。
- `nudgeDetect`（`detection.go:60-74`）是 Loop 内「按需唤醒某个 pass」的现成写法：缓冲 1 的 channel + 非阻塞发送。

## 5. 访问统计的「时间」

### 5.1 站点排行范围（UI 默认 7 天）

- `web/src/pages/VisitsPage.vue:44` 与 `web/src/components/user/UserVisits.vue:34`：`const topRange = ref<TopHostRange>('7')`；选项 `7 / 30 / 90`（`TopHostRange` 定义在 `TopHostsRank.vue:9`）。
- 请求：`getTopHosts({ days: Number(topRange.value), ... })`，前端始终显式传 `days`。
- 后端 `GET /api/visits/top`（`internal/web/visits.go:85-145`）：`days` 缺省 7、上限 365（`:102-113`），数据来自 `visit_daily_domains`（`internal/repo/visits.go:210-243`，默认保留 90 天）→ 与 `visit_records` 的保留期无关。
- 契约：`docs/api-contract.md:328`「default `7`, clamped to `1..365`」。

### 5.2 访问记录保留天数（默认 7）

- 默认值硬编码两处：`internal/web/web.go:300`（设置 DTO）、`internal/janitor/janitor.go:100`（清理兜底）。
- 设置页表单默认：`web/src/pages/SettingsPage.vue:29`（`retention_visit_days: 7`）；保存时全字段提交（`:102-112`）。
- 落库时机：仅 `PUT /api/settings` 写入（`internal/web/settings.go:70-149`）。没有任何迁移预置该键 → 「库里存了 7」= 管理员曾经保存过设置页，但不代表是刻意选择 7（表单总是提交全部字段）。
- 依赖默认值的现有测试：
  - `internal/web/visits_test.go:118` 断言默认 `retention_visit_days == 7`。
  - `internal/janitor/janitor_test.go:161-232` `TestSweepRemovesExpiredVisits`：插入 10 天前的 `visit_records` 并期望被清理（依赖默认 7 天）。
- 文档：`docs/api-contract.md:791`（示例 JSON）、`:804`（文字说明）。

## 6. 前端相关约定与夹具

- 卡片头右侧动作组用共享原语 `.card-head-actions`（`web/src/styles/base.css:392-398`，自带 `margin-left: auto`）。
- 刷新按钮既有写法：`user/UserVisits.vue:216-228`（`.btn.ghost.small` + `RefreshCw` + 局部 scoped `.spin` 关键帧）。`.spin` 没有全局定义，各组件各自声明（`UserVisits.vue:549`、`ServerDetectionsPanel.vue:777`、`DashboardPage.vue:1231`）。
- Toast：`toast.show(message, tone)`，`tone` 仅 `'default' | 'success' | 'danger'`（`web/src/stores/toast.ts:7,14`）。
- 轮询与卸载防护的现成写法：`ServerDetectionsPanel.vue:86-291`（`generation` + `unmounted` 守卫、`setTimeout` 链、超时截止）。
- 回归测试：`web/tests/regressions.test.mjs`（`node --test`）。夹具 `component(t, name, input, mocks, expose)`（`:9-37`）只加载 `web/src/components/<name>.vue` 的 `<script setup>`，依赖以 mocks 注入。已有用例覆盖「卸载后到达的响应/轮询不再提示、不再重排」（`:272-353`）和 `user/UserVisits` 的下钻流程（`:515-588`，未断言 `days`）。
- 类型：`ServerDetail` 定义在 `web/src/api/types.ts:265-269`；API 类型只允许放在该文件（`.trellis/spec/frontend/type-safety.md:15`）。
- 服务器详情页自身没有自动刷新；`load()`（`ServerDetailPage.vue:225-247`）用 `loadSeq` 防陈旧，且 `loadAgentKey()` 共用同一个计数器。

## 7. 质量门禁

`.trellis/spec/backend/quality-guidelines.md:29-40` 列出的校验命令必须全部通过：

```bash
go build ./... && go vet ./... && gofmt -l .
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -tags integration,with_quic,with_utls ./...
go build -tags with_quic,with_utls ./...
go build -tags embed_ui ./...
cd web && npm run typecheck && npm run build && npm run lint
make build
```

前端另有 `npm test`（`node --test tests/*.test.mjs`）。

契约优先：`docs/api-contract.md` 是冻结的绑定契约，契约改动必须是显式、最小的 diff 并在任务报告中列出（`quality-guidelines.md:44-49`）。后端代码默认不写注释，除非确有必要（`:10`）。
