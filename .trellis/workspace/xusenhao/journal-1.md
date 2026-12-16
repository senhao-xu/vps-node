# Journal - xusenhao (Part 1)

> AI development session journal
> Started: 2026-09-20

---


- 2026-09-21: 完成前端整体样式重设计（09-21-frontend-redesign）。双层 token + 暗色模式（light/dark/system），tokens.css 重构，新增 stores/theme.ts，AppLayout 导航图标+主题切换，登录页重设计，硬编码颜色清零。typecheck/lint/build 全绿，commit f1c59fc。
- 2026-09-21: 完成节点协议参数补全（09-21-node-protocol-params）。hy2 obfs/hop_ports、vless flow 三态/dest，singbox.VLESSFlow 统一解析，go test 17 包全绿，commit 6a3b8d3；另提交 UI 修复 bb687f1（Esc 关闭弹窗、form-row 溢出）。
- 2026-09-21: 完成 AnyTLS 协议支持（09-21-anytls-protocol）。复用 hy2 TLS 证书模式，0006 迁移放宽 protocol CHECK，订阅/Clash/前端全链路，commit b8ea6ef；迁移前已备份 panel.db 到 /tmp/panel.db.bak-20260921。
- 2026-09-21: 完成仪表盘用户流量明细（09-21-dashboard-user-traffic）。新 API `GET /api/dashboard/user-traffic?range=today|total`（repo 新增 SumTrafficByUser/SumTrafficByUserNode/ListUsersAll，trafficWhere 重构为 trafficWherePrefixed），前端仪表盘新增可展开的用户流量表（今日/累计切换）。6 个新后端测试，go test + 前端 typecheck/lint/build 全绿，commit a9652a1 已推送。另建占位任务 09-21-site-visit-stats（访问站点统计，待规划）。

## 2026-09-21 auto-app-key 收尾
- 任务 09-21-auto-app-key 完成并提交推送 (1fd4529):app_key 可选,首次启动自动生成存入 settings 表,优先级 env > yaml > database > auto;compose 去掉 PANEL_APP_KEY 强校验,新增 PANEL_IMAGE/AGENT_IMAGE。
- trellis-check PASS,冒烟验证 auto/database/env 三种来源。
- 顺带分析:agent 容器 docker stats 57MB 中 47MB 是 sing-box 二进制的文件页缓存(可回收),真实匿名内存 ~19MB,与 Xboard 相当。
- 后续任务候选:精简 agent 镜像(源码编译 sing-box,仅 with_quic/with_utls/with_clash_api,预期 35MB→~20MB)。

## 2026-09-22 xboard-parity 任务开题 + Phase 0 spike
- 排查流量统计恒为 0：根因是 agent 靠 Clash API 的 `inboundUser` 归因，而 sing-box
  Clash API 从不返回该字段（`experimental/clashapi/connections.go` 只给 network/type/
  sourceIP/destinationIP/sourcePort/destinationPort/host/dnsMode/processPath）。测试 fixture
  是手写的，所以从未暴露。顺带修复的 vless/hy2 用户 `name` 缺失（5cd60ff）不足够。
- 调研：现状 `research/current-model.md`；Xboard（panel+node）`research/xboard-model.md`。
  结论：Xboard-Node 把 sing-box 当 Go library 内嵌，用 `adapter.ConnectionTracker` 连接级
  按 `metadata.User` 计数——这是 per-user 统计的正解。
- 决策（D1–D8，见 prd.md）：不做套餐/订单；保留 user_nodes 逐条授权；保留 host(server)+
  node 两层；维持 4 协议；清库重建不迁移；沿用 REST+revision 下发；观测=流量+在线设备
  （移除 sessions/连接日志）；UI 只对齐功能字段。
- Phase 0 spike 通过（go）：内嵌 sing-box v1.13.2，`-tags with_quic`，真实流量触发 tracker
  拿到 `metadata.User=u1`。产物：`research/embed-spike.md` + `research/embed-spike/{main.go,go.mod}`。
- 本期未改任何生产代码；Phase 1–6 待新会话继续（implement.md 有完整清单与验证命令）。

## 2026-09-22 xboard-parity 实现完成（Phase 0–6）
- 用 trellis-implement / trellis-check 子代理逐阶段实现，全部完成：
  - Phase 0 spike（go）：内嵌 sing-box v1.13.2，`-tags with_quic,with_utls`，真实流量触发
    ConnectionTracker 拿到 metadata.User。
  - Phase 1–2：agent 进程内嵌入 sing-box（`internal/kernel/singbox`），删除外部 sing-box/
    `singbox-reload`/Clash API 采集/Applier/Checker；设备数限制 gate 实现。
  - Phase 3：schema 重建（D5，单 0001_init.sql）：users transfer_enable/u/d/speed_limit/
    device_limit/online_count/last_online_at；nodes protocol_settings/rate/tags；traffic_records
    u/d；新增 online_devices(.online)/device_batches；删 sessions/connection_logs。
  - Phase 4：节点 rate/tags API + protocol_settings 分节重构；渲染器去 clash_api；契约更新。
  - Phase 5：前端 Vue3 对齐（节点表单分节、用户字段、在线设备/连接数页、删 sessions·logs）。
  - Phase 6：rate 入库生效；online_count=DISTINCT ip；online 连接数；文档/spec 更新。
- check 子代理修复的真实缺陷（多轮）：devices 分片覆盖、limits 变更不 bump revision、
  janitor online_count 失准、流量/设备重放永久 422 死锁、rate 溢出、dashboard devices 语义、
  前端 VLESS reality server_port 编辑覆盖。
- 最终校验全绿：go build/vet/gofmt/test（含 `-tags integration,with_quic,with_utls`）+ 前端
  typecheck/build/lint。AC1–AC9 全部达成（AC4 仅单节点本地，已知限制）。
- 未提交（工作区改动待用户 review）；未验证 docker build（沙箱无 Docker）；实机端到端建议手测。


## Session 1: 访问站点统计：Agent 采集目标站点 + Panel 存储/展示

**Date**: 2026-09-22
**Task**: 访问站点统计：Agent 采集目标站点 + Panel 存储/展示
**Branch**: `main`

### Summary

实现 process-in sing-box ConnectionTracker 采集连接目标（metadata.Destination），Agent 增量上报 POST /api/agent/visits；Panel 迁移 0002（visit_records/visit_daily_domains/visit_batches）单事务幂等落库，管理端 /api/visits 等端点，设置 collection_visits/retention_visit_days(7)/retention_visit_aggregate_days(90) 与 janitor 清理；前端用户详情/服务器详情/独立 /visits 页。trellis-check 修复 flushVisits 冻结期丢事件的 data-loss 缺陷（pendingVisits 积压+回归测试），并更正 spec 残留（decodeJSONStrict/connection-logs）与 design.md §2.2。全量 go/web 校验通过。

### Git Commits

| Hash | Message |
|------|---------|
| `0fdb03d` | (see git log) |

### Status

[OK] **Completed**


## Session 2: 节点编辑回显公开协议配置

**Date**: 2026-09-23
**Task**: 节点编辑回显公开协议配置
**Branch**: `main`

### Summary

GET /api/nodes/{id} 详情 DTO 新增 settings 字段回显公开协议配置（含派生 Reality 公钥），秘密字段仍仅存 secret_enc；编辑表单打开时拉取详情回填四协议公开字段，秘密字段保持留空不变，详情拉取失败时不提交 settings 避免覆盖存储值；同步更新 api-contract 与 node-protocol-settings spec；新增 nodes_settings_echo_test.go 秘密字段扫描断言。全部验证通过（go test/vue-tsc/lint/make build）。

### Git Commits

| Hash | Message |
|------|---------|
| `2086dfb` | (see git log) |

### Status

[OK] **Completed**


## Session 3: 节点可选 IPv6 入口（订阅追加 v6 条目）

**Date**: 2026-09-24
**Task**: 节点可选 IPv6 入口（订阅追加 v6 条目）
**Branch**: `main`

### Summary

节点新增 ipv6_enabled/ipv6_address（迁移 0004，纯加列）。启用后订阅（Clash/base64）由 subscription.expandIPv6 追加 {name}-v6 条目，端口/凭据/参数与主条目一致；单 inbound 不变，流量按 (user,node) 合并、visit 日志按 client_ip 区分地址族，agent 无需升级。含 repo/web/订阅/前端表单改动、docs/api-contract.md 最小 diff 与 spec §9。全部验证命令通过。

### Git Commits

| Hash | Message |
|------|---------|
| `b60efbd` | (see git log) |

### Status

[OK] **Completed**


## Session 4: Stateless agent: panel-issued agent key + panel-owned batch seq

**Date**: 2026-09-24
**Task**: Stateless agent: panel-issued agent key + panel-owned batch seq
**Branch**: `main`

### Summary

Made the panel agent stateless: replaced the one-time register_token flow with a long-lived per-server agent key (key_hash auth + key_enc app_key-encrypted reveal) via GET/POST /api/servers/{id}/agent-key. Agents keep no local state; heartbeat returns server_id and traffic/device/visit resume seqs (COALESCE(MAX(seq),0)) and the agent adopts max(local,resume) so restarts never collide with the (agent_id,seq) idempotency key. Removed /api/agent/register and both server token routes; drop the state volume/AGENT_STATE_PATH in favor of AGENT_KEY. Migration 0005 renames agents.token_hash->key_hash, adds key_enc, drops servers register-token columns. Clean break: back up panel-data before upgrading.

### Git Commits

| Hash | Message |
|------|---------|
| `ef10dc3` | (see git log) |

### Status

[OK] **Completed**

## Session 5: Global UI style refresh (neutral HHUB-style theme)

**Date**: 2026-09-27
**Task**: 09-27-ui-style-refresh
**Branch**: `main`

### Summary

Restyled the whole `web/` frontend toward a neutral reference design: tokens.css rewritten to a zinc-style palette with near-black primary (`#18181b` light / `#fafafa` dark), radii scaled up (4/6/10/14/18px, cards at `--radius-lg`), softer diffused shadows, new `--color-badge-purple*` tokens, and light `--color-shell*` sidebar tokens (dark theme fully re-mapped, teal removed). base.css cards/buttons/chips refreshed; AppLayout sidebar lightened with hardcoded teal removed; StatusBadge capsulized with new `purple` tone; MetricStrip extended with optional `bar` (percent/tone) used by DashboardPage; NodesPage protocol badges purpled. Check agent fixed stale index.html theme-color meta and synced both frontend spec docs. Validation: typecheck/lint/build all pass.

Caution: check agent accidentally reverted a pre-existing uncommitted change in deploy/docker-compose.yml (PANEL_ADMIN_PASSWORD default admin); manually restored. Left uncommitted per scope.

### Git Commits

| Hash | Message |
|------|---------|
| `80b9ffa` | style(web): neutral ink palette tokens |
| `cd3e678` | style(web): base components refresh |
| `2bbac9d` | style(web): light sidebar shell |
| `40b8411` | style(web): badges/metric strip/pages polish |
| `0b56168` | docs(spec): sync frontend specs + task artifacts |

### Status

[OK] **Completed** (task archived)

## Session 5b: Subscription QR import + multi-client quick links

**Date**: 2026-09-27
**Task**: 09-27-subscription-import
**Branch**: `main`

### Summary

Upgraded the user-detail subscription area (UserDetailBasic.vue) to the reference "一键聚合订阅" style: QR-code import via `qrcode` toDataURL in a reused ModalDialog (regenerates after rotation), plus 4 client quick-import cards — Clash/Verge (clash://install-config), Shadowrocket (shadowrocket://add/sub:// with Unicode-safe base64 via TextEncoder+btoa), Sing-box (sing-box://import-remote-profile), v2rayN/Nekobox (copy via shared clipboard util). Added qrcode/@types/qrcode deps and btoa/TextEncoder eslint globals. Check pass fixed a QR-error forever-spinner gap with ErrorBanner. Validation: typecheck/lint/build all pass.

### Git Commits

| Hash | Message |
|------|---------|
| `1716422` | feat(web): subscription QR import and multi-client quick links |
| `0b6e365` | docs(spec): note qrcode dependency; add subscription-import task |

### Status

[OK] **Completed** (task archived; panel docker rebuilt locally)

## Session 5c: Dashboard node/user traffic ranking cards

**Date**: 2026-09-27
**Task**: 09-27-dashboard-traffic-ranking
**Branch**: `main`

### Summary

Added two ranking cards to the dashboard (节点流量消耗排行 / 用户消耗排行) styled after the HHUB reference. Zero backend change: both derive client-side from the existing GET /api/dashboard/user-traffic response (nodes[] per-user-per-node breakdown aggregated by node_id; items[] sorted by total_bytes; Top 8 each, percent vs grand total), so they follow the existing 今日/累计 toggle. New shared RankList.vue component (rank badge top-3 solid primary, ellipsis name + sub, tabular-nums value + percent, per-row ProgressBar, skeleton/EmptyState). Cards sit above the 用户流量 table in a 2-col grid stacking at 900px. Check agent passed clean, zero issues.

### Git Commits

| Hash | Message |
|------|---------|
| `89380ed` | feat(web): dashboard node/user traffic ranking cards |
| `771496b` | docs(spec): document RankList; add dashboard-traffic-ranking task |

### Status

[OK] **Completed** (task archived; panel docker rebuilt locally)


## Session 5: 自定义节点查看/刷新/UA/跳过证书 + 节点可用性状态点

**Date**: 2026-09-28
**Task**: 自定义节点查看/刷新/UA/跳过证书 + 节点可用性状态点
**Branch**: `main`

### Summary

节点列表状态点改为按节点+服务器可用性着色；新增自定义节点查看节点(entries)与手动更新订阅；上游订阅支持按节点持久化 User-Agent(默认 clash-verge/v2.0.0) 与跳过证书校验(默认关闭)。

### Git Commits

| Hash | Message |
|------|---------|
| `1c5271a` | (see git log) |
| `846f76f` | (see git log) |
| `132ab81` | (see git log) |
| `696ce2e` | (see git log) |

### Status

[OK] **Completed**


## Session 6: Custom node per-entry auth + SOCKS5 managed protocol

**Date**: 2026-09-28
**Task**: Custom node per-entry auth + SOCKS5 managed protocol
**Branch**: `main`

### Summary

Implemented per-user entry (line) authorization for custom nodes (user_custom_node_entries, entry keys, picker dialog) and added SOCKS5 as a managed node protocol end-to-end (sing-box inbound/outbound, subscription socks/socks5, migration 0011, frontend). Both tasks archived.

### Git Commits

| Hash | Message |
|------|---------|
| `95ed101` | (see git log) |
| `6e97ae1` | (see git log) |

### Status

[OK] **Completed**


## Session 7: Custom-node entry as chain exit

**Date**: 2026-09-28
**Task**: Custom-node entry as chain exit
**Branch**: `main`

### Summary

Managed entry nodes can now use a single line from a custom-node/subscription source as their chain exit: Clash proxy -> sing-box outbound converter (ss/vless/trojan/vmess/hysteria2/anytls/socks5), nodes.chain_custom_node_id + chain_custom_entry_key (migration 0012), no-network config resolution with direct fallback, delete protection + revision bumps on source update/refresh, and a 3-mode chain selector in the node form. Task archived.

### Git Commits

| Hash | Message |
|------|---------|
| `d02af93` | (see git log) |

### Status

[OK] **Completed**


## Session 8: 新增 HTTP 代理协议节点

**Date**: 2026-09-28
**Task**: 新增 HTTP 代理协议节点
**Branch**: `main`

### Summary

新增一等 http 协议（sing-box http 入站）：迁移 0013 放宽 nodes.protocol CHECK；renderHTTP/renderHTTPOutbound、outbound httpProxyOutbound；web 可选 TLS 设置校验 + http-v1 凭据；订阅 general/clash + __HTTP_PROXIES__ + 自定义线路 http(s) 解析（显式端口+空路径守卫）；前端表单/筛选；spec/api-contract 同步。另修复用户节点授权自定义节点保存错传 selected、线路选择单列。

### Git Commits

| Hash | Message |
|------|---------|
| `3f4c8ac` | (see git log) |
| `a12e29f` | (see git log) |

### Status

[OK] **Completed**


## Session 9: Node protocol editing and admin UI

**Date**: 2026-09-28
**Task**: Node protocol editing and admin UI
**Branch**: `main`

### Summary

Enabled protocol changes when editing nodes, kept protocol settings and secrets consistent, refreshed the admin UI, updated API docs, and verified Go and frontend checks.

### Git Commits

| Hash | Message |
|------|---------|
| `2d7a2cd` | (see git log) |

### Status

[OK] **Completed**


## Session 10: 自定义节点分享导出与编辑回显

**Date**: 2026-10-09
**Task**: 自定义节点分享导出与编辑回显
**Branch**: `main`

### Summary

新增 GET /api/custom-nodes/{id}/share（Clash proxies 片段 + V2 明文链接，无需选用户）与 GET /api/custom-nodes/{id}/content（编辑回显解密原文）；抽取 RenderCustomProxies/RenderProxiesFragment 且合并输出字节不变；前端新增 CustomNodeShareDialog、列表加分享入口、编辑弹窗回显内容；修复回显后无条件重提交导致 subscription 缓存误失效；更新 api-contract 与 spec。

### Git Commits

| Hash | Message |
|------|---------|
| `215a1ae` | (see git log) |

### Status

[OK] **Completed**


## Session 11: Stabilize shared Clash field order

**Date**: 2026-10-14
**Task**: Stabilize shared Clash field order
**Branch**: `main`

### Summary

Ordered custom-node Clash share fields deterministically, preserved unknown fields, added regression coverage, synchronized the backend spec, and pushed main.

### Git Commits

| Hash | Message |
|------|---------|
| `2095998` | (see git log) |

### Status

[OK] **Completed**


## Session 12: 自定义节点支持编辑IP与名称及查看流量信息

**Date**: 2026-12-09
**Task**: 自定义节点支持编辑IP与名称及查看流量信息
**Branch**: `main`

### Summary

新增迁移 0020（custom_nodes.cached_userinfo 与 custom_node_entry_overrides）；支持解析并持久化上游 Subscription-Userinfo 流量与到期信息；新增 PUT/DELETE /api/custom-nodes/{id}/nodes/{key} 按原始 entry_key 覆盖单条线路名称与 IP（支持 subscription 与 links，刷新保留，同步生效于节点列表、分享导出、Clash/General 用户订阅及链式代理 sing-box 出站并递增服务器 revision）；前端卡片与线路弹窗展示流量进度/到期并支持线路编辑与恢复默认；同步 api-contract 与 backend code-spec，通过全量 Go/race 与前端检查。

### Git Commits

| Hash | Message |
|------|---------|
| `b023544` | (see git log) |
| `4312d13` | (see git log) |

### Status

[OK] **Completed**


## Session 13: Add linux/arm64 multi-arch Docker support

**Date**: 2026-12-09
**Task**: Add linux/arm64 multi-arch Docker support
**Branch**: `main`

### Summary

Added linux/amd64,linux/arm64 multi-arch Docker CI builds (QEMU arm64 + BUILDPLATFORM cross-compilation), optional Makefile DOCKER_PLATFORM, deploy README and deploy-guidelines spec updates.

### Git Commits

| Hash | Message |
|------|---------|
| `7dcbfcd` | (see git log) |

### Status

[OK] **Completed**


## Session 14: 部署脚本与仓库卫生审查修复

**Date**: 2026-12-09
**Task**: 部署脚本、Dockerfile、CI、文档与仓库卫生审查修复
**Branch**: `main`

### Summary

rebuild-dev.sh 重排（先构建后删容器、panel 探活后再启 agent、--init、PANEL_PORT 解析健壮化、健康等待 45s+状态早退、无 AGENT_KEY 提示修正）；Dockerfile.agent mtr 阶段 set -eux + ldd 断言 + 动态链接器校验 + scratch 显式 PATH；两个 Dockerfile 的 TARGETOS/TARGETARCH 下移保住多架构 go mod download 缓存层；CI panel 传 APP_VERSION（tag 名/短 SHA）+ QEMU 仅 agent；Makefile DOCKER_PLATFORM strip 防空白；.dockerignore 改 **/.env；deploy README 补 install-agent.sh 用法与环境变量表（解除互指循环）、rebuild-dev.sh 移出 Compose 分类；README 中英文订阅导出表述改为 Clash Meta（YAML）+ 通用 Base64；mtr NET_RAW 补齐（panel-agent.service、安装命令与 UI 说明）；删除 prototype/index.html 并清理 base.css 注释；归档 12-09-custom-node-auto-refresh（12-09-user-groups 不受影响）。

### Status

[OK] **Completed**

## 2026-12-09 · Visit traffic stats (12-09-visit-host-traffic)

- Shipped per-connection + per-site traffic stats: visits are generated at connection CLOSE carrying final up/down bytes; `visit_daily_domains` accumulates them at ingest (same tx as `visit_batches` dedup); `/api/visits/top?metric=hits|traffic`; UI traffic column + 次数/流量 toggle. Migration 0024.
- Key lesson (now in spec `telemetry-visits-guidelines.md`): sing-box closes inbound tracked conns asynchronously on instance Close — retired-tracker pattern + `hasLive()` BEFORE final drain guarantees exactly-once records across hot-reload/stop.
- Working tree carried 3 stacked uncommitted tasks; split into 4 commits (groups 0022 / index 0023 / visits 0024 / chore carry-overs), each stash-verified buildable, full gate green.


## Session 15: 权限组线路白名单 + 用户详情站点流量排行

**Date**: 2026-12-09
**Task**: 权限组线路白名单 + 用户详情站点流量排行
**Branch**: `main`

### Summary

Session summary was not supplied.

### Main Changes

- 权限组支持按来源勾选指定线路（0025_group_custom_node_entries，镜像 user_custom_node_entries）：组表单复用线路选择弹窗；有效语义=限制组并集、任一无限制组优先、组授予来源的直接白名单仍被忽略、仅直接授权行为不变；API 组 CRUD 收发 custom_node_entries、用户 custom-nodes 接口新增只读 group_custom_node_entries；条目变更不动服务器 revision。用户详情访问站点卡片新增站点流量排行（次数/流量 × 7/30/90 天，复用 /api/visits/top?user_id，纯前端）。
- trellis-check 修复两点：语义矩阵测试补强（直接白名单含组外 key 以区分覆盖 vs 并集）+ database-guidelines.md 漂移语句更新为新语义；实现代理修正 design.md 伪代码顺序错误（先覆盖限制组 keys 再删除无限制来源）。

### Git Commits

| Hash | Message |
|------|---------|
| `3e45c05` | (see git log) |
| `92c9e76` | (see git log) |

### Testing

- [OK] go test ./...（16 包）+ go vet + gofmt 干净；web typecheck/lint/build 通过。

### Status

[OK] **Completed**


## Session 16: 管理员会话 cookie 持久化修复

**Date**: 2026-12-10
**Task**: 管理员会话 cookie 持久化修复
**Branch**: `main`

### Summary

panel_session 此前无 Max-Age，属浏览器会话 cookie，关浏览器即丢 token 被迫重登（服务端 24h 滑动会话仍在）。登录时设 Max-Age=会话 TTL，requireAdmin 在每次认证请求后重发 cookie 使其与 DB 过期同步滑动；回归测试在旧代码上确实失败。

### Main Changes

- adminauth.SetSessionCookie 增加 ttl 参数写入 Max-Age；requireAdmin 在 Resolve 成功后重发 cookie（internal/web/web.go），登录调用点传 sessions.TTL；测试断言 Max-Age（login=3600、me 重发同 token）且经 HEAD worktree 验证非永真测试
- 同步 docs/api-contract.md（cookie 持久化 + 逐请求重发）与 .trellis/spec/backend/error-handling.md（401 表格 + Tests Required）

### Git Commits

| Hash | Message |
|------|---------|
| `5b9ac53` | (see git log) |

### Testing

- [OK] go build/vet/gofmt 干净；go test -count=1 ./... 全绿（含 adminauth、web）；暂未部署：面板容器仍跑旧代码，需 rebuild-dev.sh 后生效

### Status

[OK] **Completed**

### Next Steps

- 考虑前端 hydrate 区分 401 与网络/5xx，避免面板重启瞬间跳登录页


## Session 17: 流量趋势默认跨度缩短至 6h（分钟粒度）

**Date**: 2026-12-10
**Task**: 流量趋势默认跨度缩短至 6h（分钟粒度）
**Branch**: `main`

### Summary

仪表盘流量趋势原默认 24h 小时粒度，跨度偏大。经确认采用加分钟粒度方案：档位改 6h/24h/7d/30d、默认 6h；6h 用分钟桶（360 点，零填充上限 2928 内），24h 保持小时、7d/30d 保持天。

### Main Changes

- 后端 trafficBucketSeconds 增加 minute=60s 与校验文案；SumTrafficBuckets/fillTrafficBuckets 本就按秒数泛化（epoch 对齐），无需改存储层；新增 TestDashboardTrafficMinuteAggregation（聚合 + 零填充 5 桶）
- 前端 TrafficBucket 类型加 minute；TrafficTrendCard 档位/默认/bucketByRange 调整（6h→minute）；TrafficChart 分钟桶 x 轴标签渲染 HH:mm（tooltip 走 formatDateTimeShort 兜底）；用户详情 UserTrafficStats 未动
- 合同 docs/api-contract.md 两处 bucket 枚举同步为 minute|hour|day

### Git Commits

| Hash | Message |
|------|---------|
| `d7559fc` | (see git log) |

### Testing

- [OK] go test -count=1 ./... 全绿；web typecheck/lint/build 通过

### Status

[OK] **Completed**


## Session 18: 用户流量自动重置

**Date**: 2026-12-10
**Task**: 用户流量自动重置
**Branch**: `main`

### Summary

按用户配置周期性自动重置流量配额（对齐 Xboard reset_traffic_method 心智，落在无套餐的用户模型上）：四种模式 none/monthly_calendar/monthly_anniversary/yearly，分钟级 worker 到期清零 u/d 并 bump 授权服务器 revision，手动 reset-traffic 保留为周期外补充（不动调度）。调研见任务 12-10-auto-traffic-reset。

### Main Changes

- migration 0027：users 加 traffic_reset_mode/next_reset_at/last_reset_at/reset_count + idx_users_next_reset_at（CHECK 约束枚举）；repo.ComputeNextTrafficReset 处理月末钳制（1/31→2/28）与严格-after 语义；ResetDueUsers 每用户一事务、next_reset_at=due 守卫防重、从扫描时刻推进（跳过错过的周期，不逐周期追赶）
- janitor.TrafficResetter 分钟级 ticker 并入 main.go worker 组；API create/update 接受 traffic_reset_mode（422 校验枚举），userDTO 增加 4 字段；合同与 types.ts/labels.ts/创建对话框（重置模式下拉）/用户详情流量卡（下次重置展示）同步
- 关键坑：agentUserDTO 含 u/d → 重置必改 payload 必 bump；scanUser 20 列需同步 ListEligibleUsersByServer 与 ResolveSubscription 的硬编码 SELECT（后者漏改导致订阅 404，测试抓出）；identity 迁移测试列清单只含 migration<16，新列不进该清单

### Git Commits

| Hash | Message |
|------|---------|
| `3be4a27` | (see git log) |

### Testing

- [OK] go test -count=1 ./... 全绿 + vet/gofmt/embed_ui 构建通过；web typecheck/lint/build 通过；新增 repo/janitor/db/web 四层测试（含幂等、非 active 跳过、月末钳制、手动重置计数）

### Status

[OK] **Completed**

### Next Steps

- UI 用户编辑对话框如需改重置模式走 updateUser；订阅导出口径无需变更


## Session 19: 自动流量重置代码审查与修复

**Date**: 2026-12-10
**Task**: 自动流量重置代码审查与修复
**Branch**: `main`

### Summary

对 3be4a27 做了自审 + 独立代理双审查，合并结论后修复 10 项：编辑入口缺失、anniversary 锚点漂移、未变化字段重算吞掉到期重置、单用户失败中断整批、每 tick 仅 500 无 drain、注释与实现相反、详情卡展示互斥、null 语义不一致、多项测试缺口、文案单一来源。设计疑问（bump 条件等）留待确认，见 PRD Review outcome。

### Main Changes

- 锚点统一 COALESCE(started_at, created_at)（无 started_at 时原实现随扫描日漂移，2 月钳制还会把锚点永久拉到 28）；UpdateUserAndBump 仅在 mode 或 started_at 真正变化时重算 next_reset_at；ResetDueUsers 逐用户隔离错误并返回首个错误，UPDATE 守卫加 traffic_reset_mode；TrafficResetter 单 tick drain + 固定时钟注入；详情页额度编辑器增加重置周期下拉（仅变化时发送）
- 更正此前结论：agent 只消费用户 ID/设备数/节点引用（toUserRefs），不读 u/d，且每次 revision 变化都会 kernel.Start 重载 sing-box——无条件 bump 等于每个重置事件让相关服务器各重载一次，是否改为仅耗尽恢复时 bump 待定
- 规范沉淀：database-guidelines.md 新增 Gotcha（scanUser 三个调用点需同步、identity 迁移测试列清单只含 migration<16）

### Git Commits

| Hash | Message |
|------|---------|
| `a328d0d` | (see git log) |

### Testing

- [OK] go build/vet/gofmt、go test ./...、-race（repo/janitor）、integration+with_quic+with_utls 标签套件、embed_ui 构建全部通过；web typecheck/lint/build 通过；新回归测试在修复前的代码上验证为失败（锚点漂移、失败中断、未变化重算）

### Status

[OK] **Completed**


## Session 20: 自动流量重置：审查设计点落地

**Date**: 2026-12-10
**Task**: 自动流量重置：审查设计点落地
**Branch**: `main`

### Summary

需求方同意三个审查设计点并落地：A 自动/手动重置仅在配额耗尽用户恢复时才 bump（agent 不读 u/d，每次 bump 都会重载 sing-box）；B 手动重置顺带推进已过期的 next_reset_at，避免一分钟内被自动扫描再清一次；C reset_count 保持混合计数不拆列，合同写明含自动与手动。

### Main Changes

- repo 新增 resetBumpsAgents（transfer_enable > 0 && u+d >= transfer_enable，与 telemetry depleted 判定一致）；resetOneUser 事务内先读行再决定是否 bump（用户在扫描与事务之间被删除时静默跳过）；ResetUserTrafficAndBump 改为事务内读行、过期调度推进、条件 bump，未知用户仍返回 ErrNotFound
- TestRevisionBumpsOnMutations 按新语义改写为两个分支（未耗尽不 bump / 耗尽恢复才 bump，后续 revision 编号不变）；新增三条 repo 测试并在旧代码上确认失败

### Git Commits

| Hash | Message |
|------|---------|
| `2eda370` | (see git log) |

### Testing

- [OK] go build/vet/gofmt、go test ./...、-race（repo/janitor）、integration 标签套件、embed_ui 构建全部通过；agent_revocation_test 依赖重置 bump 的流程均为配额耗尽场景，无需改动

### Status

[OK] **Completed**


## Session 21: 订阅 Clash proxies 段对齐 Xboard 单行样式

**Date**: 2026-12-10
**Task**: 订阅 Clash proxies 段对齐 Xboard 单行样式
**Branch**: `main`

### Summary

flag=clash-meta 订阅的 proxies 段改为 Xboard 风格一行一节点（subscriptionProxyFields 固定字段顺序、花括号内侧空格、整份文档 2 空格缩进），emoji 不再转义成 \U000XXXXX（私用区占位符掩码+还原），解析结果与旧块式输出深度相等；管理端分享片段 RenderProxiesFragment 保持逐字节不变。坑：yaml.v3 emitter 把 ≥U+10000 当不可打印、Node.Encode 回读固化双引号 Style 需归零、掩码映射方向不能写反、上游形似数字/布尔的键需 quoteTypeLikeKeys 重引号。

### Git Commits

| Hash | Message |
|------|---------|
| `bbb70d9` | (see git log) |

### Status

[OK] **Completed**


## Session 22: Docker Agent self-update and panel batch rollout

**Date**: 2026-12-16
**Task**: Docker Agent self-update and panel batch rollout
**Branch**: `main`

### Summary

Added signed updates via heartbeat with five-server waves and watchdog rollback. Verified Docker upgrade and timeout rollback, Go race and integration suites, and web checks. Publishing signed bundles requires AGENT_UPDATE_SEED.

### Git Commits

| Hash | Message |
|------|---------|
| `b6a4479` | (see git log) |

### Status

[OK] **Completed**
