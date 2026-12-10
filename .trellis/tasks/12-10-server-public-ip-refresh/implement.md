# Implement: 服务器公网 IP 手动刷新与访问统计默认 30 天

执行顺序：契约 → 访问统计默认值 → Agent → 面板 → 前端 → 验证。每个阶段结束都能独立编译、测试通过，是回滚点。
不要执行 `git commit` / `git push`。

## 0. 契约先行：`docs/api-contract.md`

按 `design.md` §2 做显式、最小的 diff，并在完成报告里逐条列出：

- [ ] `## Servers` 下新增 `### POST /api/servers/:id/public-ip/refresh`（202 / 404 / 409 语义、只送达一次、内存态、旧版 Agent 忽略）。
- [ ] `GET /api/servers/:id` 的说明补 `public_ip_refreshed_at`（RFC3339Nano，`null` 语义）。
- [ ] `## POST /api/agent/heartbeat`：请求示例与说明补 `public_ip_refreshed`；响应示例与说明补 `refresh_public_ip`。
- [ ] `## Settings`：示例 `"retention_visit_days": 30`、文字 `(default 30)`，并注明升级前已保存过设置页的部署沿用已存值。
- [ ] 不改 `GET /api/visits/top` 的 `days` 缺省值说明（保持 7）。

## 1. 访问统计默认 30 天（R3 / R4）

- [ ] `web/src/pages/VisitsPage.vue`、`web/src/components/user/UserVisits.vue`：`topRange` 默认值 `'7'` → `'30'`。
- [ ] `web/src/pages/SettingsPage.vue`：表单默认 `retention_visit_days: 30`。
- [ ] `internal/web/web.go` `settingsFromMap`、`internal/janitor/janitor.go` `Sweep`：`retention.visit_days` 兜底值 7 → 30。
- [ ] 测试：
  - `internal/web/visits_test.go` 中默认值断言 7 → 30。
  - `internal/janitor/janitor_test.go` `TestSweepRemovesExpiredVisits` 依赖默认 7 天（插入 10 天前的记录并期望被清理）。把「过期」记录改到 30 天以外（如 40 天前），保持该用例验证的是默认值路径，不要在用例里显式写入设置。
  - `web/tests/regressions.test.mjs` 的 `UserVisits` 用例补一条断言：首次站点排行请求 `days === 30`。
- [ ] 文档：见第 0 步的 Settings 条目。

**检查点**：`go test -count=1 ./internal/web/... ./internal/janitor/...`、`cd web && npm run typecheck && npm test`。

## 2. Agent（R1 / R2）

- [ ] `internal/agentclient/client.go`：`HeartbeatRequest.PublicIPRefreshed`、`HeartbeatResponse.RefreshPublicIP`。
- [ ] `internal/agentruntime/publicip.go`：`Invalidate()`（只清时间戳，保留值）。
- [ ] `internal/agentruntime/loop.go`：
  - [ ] 新增状态字段与常量 `publicIPRefreshMinInterval`。
  - [ ] `Run`：`hbNow` 通道、`nudgeHeartbeat`、新增 `select` 分支（在首次 `heartbeatPass` 之前就绪）。
  - [ ] `heartbeatPass`：取指令与限频 → `Invalidate` → `PublicIPRefreshed` → 失败保留回报、成功清除 → 响应指令转 `requestPublicIPRefresh`。签名保持 `heartbeatPass(ctx, nudge)`，避免改动既有测试调用点。
  - [ ] `requestPublicIPRefresh(now)`、`HeartbeatOnce(ctx)`。
- [ ] 测试（放在 `publicip_test.go` / `loop_test.go` 或新建 `publicip_refresh_test.go`，复用 `withIPv6Route`、`newHeartbeatTestLoop`）：
  - [ ] `Invalidate` 后两个地址族都重新探测（命中计数 +1，拿到新地址）。
  - [ ] `Invalidate` 后探测失败：v4 仍返回旧地址；v6 返回「旧地址 + `ProbeFailed`」。
  - [ ] 强制探测的心跳带 `public_ip_refreshed: true` 与新地址；其后一次普通心跳不再带该字段、不再次探测。
  - [ ] 响应带 `refresh_public_ip` 时唤醒一次立即心跳（`nudgeHeartbeat` 用记录器验证）。
  - [ ] 限频窗口内的第二条指令：不唤醒但 `pending` 保留，窗口过后被下一次心跳取走。
  - [ ] 强制心跳发送失败（桩返回 4xx，不可重试）：下一次成功的心跳补报 `public_ip_refreshed: true`，且不重复探测。
  - [ ] `Run` 级联：桩面板首次心跳响应带指令、心跳周期设为 1 小时，断言 2 秒内收到带 `public_ip_refreshed: true` 的第二次心跳。
- [ ] `cmd/agent/main.go` 无需改动（确认即可）。

**检查点**：`go test -count=1 -race ./internal/agentruntime/... ./internal/agentclient/...`。

## 3. 面板（R1 / R2）

- [ ] 新文件 `internal/web/server_public_ip.go`：`publicIPRefreshTracker` 与 `handleServerPublicIPRefresh`。
- [ ] `internal/web/web.go`：`Handler` 增加字段；`registerAdminRoutes` 注册路由。
- [ ] `internal/web/agent.go`：`heartbeatRequest.ReportedIPRefreshed`；心跳成功后 `markRefreshed`；写响应前 `deliver` 并按需加入 `refresh_public_ip`。
- [ ] `internal/web/dto.go`：`serverDetailDTO.PublicIPRefreshedAt`。
- [ ] `internal/web/servers.go`：`handleServerGet` 填充该字段（RFC3339Nano）；`handleServerDelete` 调用 `forget`。
- [ ] 测试（新文件 `internal/web/server_public_ip_test.go`，需要返回心跳响应体的本地辅助函数）：
  - [ ] 生命周期：`202` → 未送达前重复请求 `409 conflict` → 心跳响应带一次 `refresh_public_ip` → 其后不再带 → 可再次 `202` → 带 `public_ip_refreshed` 的心跳使详情的 `public_ip_refreshed_at` 非空，再次回报后值发生变化。
  - [ ] 作用域：服务器 1 的请求不会出现在服务器 2 的心跳响应里。
  - [ ] 错误码：未登录 `401`；服务器不存在 `404`。
  - [ ] 红线：刷新全流程后 `ip` / `ipv6` / `revision` 不变；未经请求的 `public_ip_refreshed` 只记录时间、心跳仍 200。
  - [ ] e2e（`internal/e2e`，真实面板 + 真实 `Loop` + 桩探测端点）：`HeartbeatOnce` 得到地址 A → 管理端 `POST` 得 `202` → `HeartbeatOnce` 送达指令 → 桩端点切换为地址 B → `HeartbeatOnce` 后 `observed_ip == B` 且 `public_ip_refreshed_at` 非空 → 再心跳一次探测端点命中数不增加。不要对 `observed_ipv6` 做断言（e2e 包无法固定 IPv6 路由判定）。

**检查点**：`go test -count=1 -race ./internal/web/... ./internal/e2e/...`。

## 4. 前端（R1）

- [ ] `web/src/api/servers.ts`：`refreshServerPublicIp`。
- [ ] `web/src/api/types.ts`：`ServerDetail.public_ip_refreshed_at: string | null`。
- [ ] 新组件 `web/src/components/ServerPublicIPRefreshButton.vue`：按 `design.md` §5.2。
- [ ] `web/src/pages/ServerDetailPage.vue`：卡片头改为 `.card-head-actions` 包住地区徽标与按钮，`:key="server.id"`，`@updated="server = $event"`。
- [ ] 回归测试（`web/tests/regressions.test.mjs`，用 `component()` 夹具加载新组件；`Date` / `setTimeout` 可经 mocks 注入）：
  - [ ] Agent 回报后结束等待并提示成功；每次轮询都 `emit('updated', ...)`。
  - [ ] 超时：提示「未响应」，定时器清空，按钮恢复。
  - [ ] 卸载后到达的刷新结果 / 轮询结果：不提示、不 `emit`、不重排。
  - [ ] `409`：加入等待而不是报错。
  - [ ] 其它失败：提示错误且不开始轮询。

**检查点**：`cd web && npm run typecheck && npm run lint && npm test && npm run build`。

## 5. 文档与规范（R5）

- [ ] `docs/api-contract.md`：已在第 0 步完成，此处只复核与实现一致。
- [ ] spec 更新（Phase 3.3，`trellis-update-spec`）：
  - [ ] `.trellis/spec/backend/database-guidelines.md`「Server observed_ip resolution order」：补充按需刷新路径（心跳响应 `refresh_public_ip` → Agent `Invalidate` → 立即心跳 `public_ip_refreshed`；仍只经心跳写入 `observed_*`，不动手动字段与 revision）。
  - [ ] `.trellis/spec/backend/telemetry-visits-guidelines.md`：Retention 一行标注 `retention.visit_days` 默认 30、`retention.visit_aggregate_days` 默认 90，并说明默认值的两个硬编码位置需同步修改。

## 6. 全量验证（全部通过后才能报告完成）

```bash
go build ./... && go vet ./... && gofmt -l .
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -tags integration,with_quic,with_utls ./...
go build -tags with_quic,with_utls ./...
go build -tags embed_ui ./...
cd web && npm run typecheck && npm run build && npm run lint && npm test
make build
```

另需人工走查（有可用面板时）：服务器详情 → 网络与标识 → 点「刷新」→ 观测 IP 在一个心跳周期内更新并出现成功提示。

## 风险文件与注意点

| 文件 | 风险 | 注意 |
|---|---|---|
| `internal/agentruntime/loop.go` | `Run` 的 `select` 与 `heartbeatPass` 是心跳主路径 | 不改 `heartbeatPass` 签名；新状态一律在 `l.mu` 下读写；`nudgeHeartbeat` 可能为 nil |
| `internal/web/agent.go` | 心跳是唯一在线性来源 | `deliver` 放在所有读取成功之后、写响应之前；`markRefreshed` 放在 `RecordHeartbeat` 成功之后 |
| `internal/web/web.go` | 路由与设置默认值同文件 | 只加一行路由、一个字段、改一个默认值 |
| `internal/janitor/janitor_test.go` | 依赖默认值的用例会因默认值变化而失败 | 改种子数据的时间，不要改成显式设置 |
| `web/src/pages/ServerDetailPage.vue` | `load()` 与 `loadAgentKey()` 共用 `loadSeq` | 新组件不要调用页面 `load()`，用 `emit('updated')` 整体替换 `server` |

回滚点：第 1、2、3、4 步各自完成后。任一步出问题，`git checkout -- <该步涉及的文件>` 后重做该步。

## 完成报告需包含

- 契约文档的逐条改动清单。
- 修改与新增的文件列表。
- 第 6 步每条命令的结果。
- 与 `prd.md` 验收标准 AC1–AC9 的对应关系（未能覆盖的项说明原因）。
