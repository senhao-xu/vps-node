# Research: vps-node 现有架构集成点（为 Agent 侧检测功能做规划）

- **Query**: 三项新 Agent 检测功能（IP 检测 / 服务解锁检测 / 回程路由检测）落地前，摸清 Agent 循环、Panel↔Agent 协议、DB 层、HTTP API、Web UI、spec 约定、版本协商、后台任务的现状
- **Scope**: internal
- **Date**: 2026-12-07

---

## 0. 总览

单 Go module（`module vps-node`，Go 1.25，stdlib `net/http` + `database/sql` + `slog`，SQLite 走 `modernc.org/sqlite` 纯 Go 驱动）。两个二进制（`.trellis/spec/backend/directory-structure.md:9`）：

- `cmd/panel/main.go` — 控制面 + 内嵌 UI：config → db → migrate → repo → web.Handler → janitor → webui
- `cmd/agent/main.go` — 节点运行时：config → 内存 agentstate → agentclient → agentruntime loop

跨层契约：`docs/api-contract.md` 是**绑定契约**（frozen），新 payload 必须先改它，再同步实现 panel handler + `agentclient` + 前端 `web/src/api/types.ts`（`.trellis/spec/backend/directory-structure.md:48`）。

---

## 1. Agent 侧（internal/agentruntime/）

### 1.1 主循环 `internal/agentruntime/loop.go`

`Loop.Run`（loop.go:99-154）启动时先 `EnsureIdentity`（校验 `agent_key`，设置 `client.SetKey`，绑定 `server_id`，loop.go:156-166），然后立即跑一轮 heartbeat/sync/telemetry，再进入三个独立 ticker：

```go
// loop.go:119-152
hbTicker := time.NewTicker(l.cfg.HeartbeatInterval)        // 默认 30s
syncTicker := time.NewTicker(l.cfg.SyncInterval)            // 默认 30s
telemetryTicker := time.NewTicker(l.cfg.TrafficInterval)    // 默认 60s
```

三个 pass 的职责：

| Pass | 做什么 | 上报/拉取 |
|---|---|---|
| `heartbeatPass` (loop.go:176-217) | `metrics.Collect()` 采集 CPU/内存/磁盘/uptime + `publicIP.Get()/Get6()`，POST 心跳 | 上报 `HeartbeatRequest`；响应带回 `server_id`/`server_revision`/`heartbeat_interval_seconds`/`traffic_seq`/`device_seq`/`visit_seq`。revision 变大时 `nudge()` 触发立即 sync（loop.go:210-212）；interval 可被 panel 下发覆盖（loop.go:213-215） |
| `syncPass` (loop.go:233-274) | `client.Config(appliedRevision)` 拉配置；`status=="updated"` 时 `kernel.Start(singbox config, users)` 原子重启内核；成功后记 `state.AppliedRevision` | GET 拉取 |
| `telemetryPass` (loop.go:276-291) | `DrainVisits()` + `collectDeltas()` 差量采集，按 `cfg.Collection.Traffic/Visits` 开关 flush | POST 批量上报 |

**批量上报通用模式**（新增检测类上报应照抄）：内存 `pending → inflight []Batch` 分批（每批 ≤1000 条，loop.go:19-22）、`(agent_id, batch_seq)` 幂等、`Retryable(err)` 判定：不可重试的 4xx 直接丢弃并跳过该批（防死循环），可重试错误冻结 inflight 下次原样重放（loop.go:331-354 traffic、loop.go:410-454 devices、loop.go:498-554 visits）。

心跳响应里的 seq 通过 `reconcileSeq` 采纳 `max(local, panel)`（loop.go:219-231）——panel 是 seq 唯一权威（见 `.trellis/spec/backend/database-guidelines.md:102-109`）。

### 1.2 公网 IP 检测 `internal/agentruntime/publicip.go`

- 默认端点：v4 `https://api.ipify.org`、v6 `https://api6.ipify.org`（IPv6-only 域名，无 v6 路由会静默失败），可用 `public_ip_url`/`public_ipv6_url`（env `AGENT_PUBLIC_IP_URL`/`AGENT_PUBLIC_IPV6_URL`）覆盖（publicip.go:14-20、config.go:337-348、config.go:389-400）。
- 静态覆盖：`public_ip`/`public_ipv6` 配置非空则直接返回不探测（publicip.go:63-66）。
- 缓存 TTL 30 分钟，单次探测超时 5s，响应体限 64 字节（publicip.go:17-19）。
- 校验 `normalizePublicIP`（publicip.go:109-124）：`netip.ParseAddr` + 地址族匹配 + 拒绝私有/环回/链路本地/未指定/组播。失败返回 `""`（不报错）。
- 接线点：`cmd/agent/main.go:86` — `agentruntime.NewPublicIPProvider(cfg.PublicIP, cfg.PublicIPv6, cfg.PublicIPURL, cfg.PublicIPv6URL)`；消费点在 `heartbeatPass`（loop.go:197-200）。

### 1.3 系统指标采集 `internal/agentruntime/metrics_linux.go`（检测任务应模仿的模式）

```go
// metrics_linux.go:15-26, 38-64
type Metrics struct { CPUPercent, MemoryPercent, DiskPercent float64; UptimeSeconds int64 }
type MetricsCollector struct { mu sync.Mutex; prev *cpuSample; minDelay time.Duration }
func (m *MetricsCollector) Collect() (Metrics, error)  // /proc/stat, /proc/meminfo, syscall.Statfs("/"), /proc/uptime
```

模式要点：`//go:build linux` 构建标签 + `metrics_other.go` 提供非 Linux 空实现；实现方以接口注入 Loop：

```go
// loop.go:55-57
type MetricsSource interface { Collect() (Metrics, error) }
// cmd/agent/main.go:83
Metrics: agentruntime.NewMetricsCollector(),
```

**对检测任务的映射**：新建 `detection_linux.go`/`detection_other.go` + 一个 `Detector` 接口（`Run(ctx) (Result, error)`），以 `LoopOptions` 注入 Loop，与 `MetricsSource`/`PublicIPProvider` 同构。

---

## 2. Panel↔Agent 协议

### 2.1 鉴权

- Agent 侧客户端 `internal/agentclient/client.go:280-282`：`req.Header.Set("Authorization", "Bearer "+c.key)`；重试 4 次、指数退避 500ms→8s + jitter（client.go:316-326）；`Retryable`（client.go:331-337）= 408/429/5xx 或非 APIError。
- Panel 侧中间件 `internal/web/agent.go:29-49` `requireAgent`：bearer token → `adminauth.HashToken`（SHA-256）→ `repo.GetAgentByKeyHash` → ctx 注入 `ctxKeyAgentID`/`ctxKeyAgentServerID`。**server_id 永远从 key 派生，body 中的 server_id 绝不信任**（`.trellis/spec/backend/error-handling.md:30,52-59`）。
- key 生命周期：Server 创建时随 `POST /api/servers` 201 返回 `agent_key`；`GET/POST /api/servers/{id}/agent-key` 读取/重置（web.go:164-165）；`agents.key_hash` UNIQUE 查询 + `agents.key_enc` AES-GCM 可回显。

### 2.2 现有端点一览（路由注册 web.go:128-134）

| 路由 | Handler | 请求 → 响应 |
|---|---|---|
| `POST /api/agent/heartbeat` | `handleAgentHeartbeat` (agent.go:80-140) | `{version(必填1-64), cpu/memory/disk_percent(0-100), uptime_seconds, public_ip?, public_ipv6?}` → `{ok, server_id, server_revision, heartbeat_interval_seconds, traffic_seq, device_seq, visit_seq}`；写 `RecordHeartbeat`（repo/agent_ops.go:9-25，一个 tx 更新 agents + servers 两行） |
| `GET /api/agent/config?version=N` | `handleAgentConfig` (agent_config.go:17-59) | version == 当前 revision → `{status:"current",revision}`；否则 `{status:"updated", revision, renderer_version, config.singbox, users[]}`。禁用服务器 → 403 |
| `POST /api/agent/traffic` | `handleAgentTraffic` (agent_telemetry.go:69-141) | `{batch_seq, records:[{user_id,node_id,u,d,recorded_at}]}` → `{accepted,batch_seq,records}`；scope 校验（node 属于本 server、user-node 授权对，agent_telemetry.go:27-45）；`recorded_at` RFC3339 且 ±24h 内（agent_telemetry.go:47-59） |
| `POST /api/agent/devices` | `handleAgentDevices` (agent_telemetry.go:150-228) | `{batch_seq, recorded_at, devices:[{user_id,node_id,ips[],online}]}` → `{accepted,batch_seq,devices}` |
| `POST /api/agent/visits` | `handleAgentVisits` (agent_telemetry.go:240-335) | visits 收集开关关闭时返回 `accepted:false` 空 ack（agent_telemetry.go:258-265，开关=`collection.visits` 设置项，settings.go:53-58） |

批上限 1000 条（`maxAgentBatchRecords`，agent_telemetry.go:15-20），body 上限 1MB（respond.go:15）。

### 2.3 配置版本/轮询机制（revisions）

- `server_revisions(server_id PK, revision, expiry_checked_at, updated_at)`：per-server 单调计数器，是**唯一的**配置变更信号。
- 读取/自增：`repo/revisions.go` — `GetServerRevision`（revisions.go:10-20）、`BumpServerRevision`（revisions.go:22-27）、`ReconcileServerExpiry`（revisions.go:29-61，config 拉取时顺带结算自然过期用户）。
- Agent 收到 heartbeat 的 `server_revision > state.AppliedRevision` 即 nudge 立即 sync（loop.go:210-212）。
- **新增检测配置的分发可复用这条通道**：把检测开关放进 config 响应（或复用 settings 表 + heartbeat 响应扩展字段）；任何 admin 改动须在同一 tx 内 bump revision（`.trellis/spec/backend/database-guidelines.md:87`）。

### 2.4 遥测 payload 形状（client.go 类型定义）

- `HeartbeatRequest`（client.go:74-83）/ `HeartbeatResponse`（client.go:85-93）
- `TrafficBatch{BatchSeq, Records[]}`（client.go:125-136）；`DeviceBatch{BatchSeq, RecordedAt, Devices[]}`（client.go:144-155）；`VisitBatch{BatchSeq, Records[]}`（client.go:163-176）
- Ack 统一 `{accepted, batch_seq, <records|devices>}`。
- 契约文档：`docs/api-contract.md:688-843`（Agent 章节，先改文档再改代码）。

---

## 3. Panel DB 层

### 3.1 迁移机制 `internal/db/migrations.go`

- `//go:embed migrations/*.sql`（migrations.go:13-14），顺序执行文件名前缀为版本号（`migrationVersion` 取 `_` 前数字，migrations.go:117-124）。
- `schema_migrations(version, applied_at)` 记录已应用；每个迁移单独 tx + `PRAGMA foreign_keys=OFF` 绑定单连接（migrations.go:77-115）；重复应用 = no-op。
- **新增表 = 追加 `NNNN_name.sql` 到 `internal/db/migrations/`**，当前最大版本 **0018**（`0018_server_observed_ipv6.sql`）。
- 加列示例（0018）：

```sql
ALTER TABLE servers ADD COLUMN observed_ipv6 TEXT NOT NULL DEFAULT '';
```

- 建表示例（0002 的 `visit_records` / `visit_batches`，0001 的 `traffic_batches`）：批次表固定形状 `agent_id REFERENCES agents(id) ON DELETE CASCADE, seq INTEGER NOT NULL, received_at INTEGER NOT NULL, records INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (agent_id, seq)`（0001_init.sql:126-132、0002_visit_records.sql:32-38）。
- 陷阱：迁移在 tx 内跑，SQLite 重建父表必须按 database-guidelines.md:71-78 的备份-重建-回填流程，且需迁移测试。

### 3.2 Repo 模式（`internal/repo/`）

- `Repo` 结构：`repo.go:17-24` — `{DB *sql.DB; Now func() time.Time}`；错误映射 `mapErr`（repo.go:45-54）：`sql.ErrNoRows→ErrNotFound`、UNIQUE→`ErrConflict`；多语句不变量用 `Tx(ctx, db, fn)`（repo.go:33-43）。
- 时间约定：全库 INTEGER unix 秒（`nowUnix()`/`toTime`，repo.go:56-62）。
- 建模示例 `repo/agents.go`：结构体 + `CreateAgent/GetAgent*/UpsertAgentKey/scanAgent`（agents.go:9-76）；`repo/servers.go` 的 `serverSelect` 常量 + `scanServer` 模式（servers.go:48-50, 170-187）。
- **ingest 模板** `repo/telemetry.go:41-121` `IngestTrafficBatch`：

```go
err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
    // 1) SELECT records FROM traffic_batches WHERE agent_id=? AND seq=? → 命中即 duplicate=true 直接返回
    // 2) 逐条 INSERT traffic_records（按 nodes.rate 折算 scaleBytes）
    // 3) 累加 users.u/d、必要时 bumpRevisionExec
    // 4) INSERT traffic_batches 标记（同一 tx）
})
```

`IngestTrafficBatch`/`IngestDeviceBatch`/`IngestVisitBatch`（telemetry.go、visits.go:58-95）是这些路径**唯一**的生产写入口（database-guidelines.md:52）。检测结果落库应照抄「数据行 + 批次标记同 tx」的幂等写法（或对低频快照类结果用简单 upsert，如 `online_devices` 的 `ON CONFLICT DO UPDATE`，telemetry.go:188-198）。

### 3.3 现有 server/agent 相关表与字段

- `servers`（0001_init.sql:31-43 + 0014/0015/0017/0018 增列）：`status('active'|'disabled'|'offline')`、`cpu/memory/disk_percent`、`uptime_seconds`、`agent_version`、`last_seen_at`、`observed_ip`、`observed_ipv6`、库存字段（notes/ip/region/price_*/traffic_*/expires_at/sort_order…）。`repo.Server`（servers.go:9-40）。有效状态读时计算：`effectiveServerStatus`（web.go:312-320，`last_seen_at` 超 `server.offline_after_seconds` 即 offline）。
- `agents`（0001_init.sql:52-60，0005 改 key_hash）：`server_id UNIQUE`（1:1）、`key_hash UNIQUE`、`key_enc`、`version`、`last_seen_at`。`repo.Agent`（agents.go:9-18）。
- 遥测表：`traffic_records`（无 FK，历史独立存活）、`online_devices`（当前态，级联删除）、`visit_records` + `visit_daily_domains` 聚合表、`traffic_batches`/`device_batches`/`visit_batches` 幂等标记、`server_revisions`、`server_traffic_daily`（server_usage.go:35 用到）。

---

## 4. Panel HTTP API + DTO

### 4.1 路由注册（Go 1.22+ method patterns）

```go
// internal/web/web.go:94-101, 128-134
mux := http.NewServeMux()
mux.HandleFunc("POST /api/agent/heartbeat", h.requireAgent(h.handleAgentHeartbeat))
mux.HandleFunc("GET /api/servers/{id}", h.requireAdmin(h.handleServerGet))
```

- 管理端：`registerAdminRoutes`（web.go:136-197），统一 `h.requireAdmin` 包裹（cookie 会话，web.go:229-244）。
- Agent 端：`registerAgentRoutes`（web.go:128-134），统一 `h.requireAgent` 包裹。
- 路径参数：`r.PathValue("id")` + `pathID()`（respond.go:83-89）。

### 4.2 响应封装

- 成功：`httpx.WriteJSON(w, code, payload)` 直出对象；分页统一 `writePage`（respond.go:115-122）→ `{items, total, page, page_size}`，配合 `parsePageQuery`（respond.go:96-113，`page`/`page_size`）。
- 错误：`{"error":{"code","message"}}`，helper `errInvalid(400)/errUnauthorized(401)/errForbidden(403)/errNotFound(404)/errConflict(409)/errTooLarge(413)/errValidation(422)/errInternal(500)`（respond.go:27-53）；`writeErr`（respond.go:55-69）自动把 `repo.ErrNotFound/ErrConflict` 映射为 404/409。`decodeJSON`（respond.go:71-81）忽略未知字段、限 1MB。
- DTO 集中在 `internal/web/dto.go`：`serverDTO`（dto.go:191-224）、`serverDetailDTO{serverDTO, revision, agent, nodes}`（dto.go:231-236）、`toServerDTO`（dto.go:238-270）。

### 4.3 后台任务模式 `internal/janitor/janitor.go`

```go
// cmd/panel/main.go:112-114
sweeper := janitor.New(store, cfg.Retention.SweepInterval, logger).WithCaps(cfg.Retention.MaxTrafficRecords)
go sweeper.Run(ctx)
// janitor.go:44-57: time.NewTicker(interval) + select{ctx.Done, ticker.C → j.Sweep(ctx)}
```

模式：独立 goroutine + ticker + ctx 取消；清理用 `drain()` 分批（500 行/批）循环删除（janitor.go:167-179）；可调参数走 settings 表（`GetSettingOr`，janitor.go:189-199）。检测功能若需 panel 侧周期任务（如触发检测、汇总），按此模式新增 goroutine 接入 `cmd/panel/main.go`。

---

## 5. Web UI（web/ 目录）

- 技术栈：Vue 3 + TypeScript(strict) + Vite + vue-router + pinia，**无 UI 框架**，纯 CSS tokens，zh-CN 文案（`.trellis/spec/frontend/directory-structure.md:9`）。独立 npm 工程，嵌套 `go.mod` 屏障（package.json）。
- 结构：`src/api/`（types.ts + http.ts + 按域分文件）、`src/pages/`（11 个页面）、`src/components/`（DataTable/ModalDialog/StatusBadge 等通用件）、`src/router/index.ts`（auth guard）、`src/stores/`（auth/theme/overview）。

### 5.1 API client 模式

```ts
// web/src/api/http.ts:46-54 —— 唯一 fetch 出口
export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  response = await fetch(buildUrl(path, options.query), {
    method: options.method ?? 'GET',
    headers: ..., body: JSON.stringify(options.body), credentials: 'include',
  })
  // 非 2xx → 解析 {error:{code,message}} 抛 ApiError；401 触发登录跳转
}
// web/src/api/servers.ts:18-20 —— 每端点一个类型化函数
export function getServer(serverId: number): Promise<ServerDetail> {
  return request<ServerDetail>(`/api/servers/${serverId}`)
}
```

### 5.2 页面数据获取模式（ServerDetailPage.vue）

```ts
// web/src/pages/ServerDetailPage.vue:23-27, 231-247
import { getServer } from '@/api/servers'
import { errorMessage } from '@/api/http'
const server = ref<ServerDetail | null>(null)
async function load() {
  loading.value = true
  try { server.value = await getServer(id) }
  catch (err) { error.value = errorMessage(err); if (err.status === 404) router.replace('/servers') }
  finally { loading.value = false }
}
onMounted(() => { void load() })
```

- 新页面：`src/pages/XxxPage.vue` + `router/index.ts` 注册路由 + `router/navigation.ts`（导航/搜索唯一来源，directory-structure.md:60）。
- 类型只写一份：`web/src/api/types.ts` 是 `docs/api-contract.md` 的手工镜像（type-safety.md:15）。禁止 `any`、组件内裸 `fetch`、本地重复声明 API 类型（type-safety.md:37-41）。

---

## 6. Spec 约定摘要（新增端点/表/页面必须遵守）

来自 `.trellis/spec/backend/*` 与 `.trellis/spec/frontend/*`：

1. **契约先行**：`docs/api-contract.md` 冻结绑定；先改契约（显式最小 diff），再同步 panel handler + `agentclient` + `web/src/api/types.ts`（directory-structure.md:48、backend/quality-guidelines.md:46-49）。
2. **分层**：handler 只做 decode/validate；SQL 只在 repo；DTO shaping 只在 web 层；禁止 handler 写 SQL、repo 做 DTO（directory-structure.md:46）。
3. **修订 bump**：任何影响运行时配置的 mutation 必须经 `internal/repo/mutations.go` 帮助函数在同一 tx 内 bump `server_revisions`（directory-structure.md:47）。
4. **幂等批**：新遥测流需 `(agent_id, seq)` 批次标记 + 同 tx 写数据（database-guidelines.md:22, 31-33, 52）。
5. **鉴权边界**：`/api/agent/*` 永远从 credential 派生 server_id；`requireAgent`/`requireAdmin` 凭据不互用（error-handling.md:36-40，回归测试 `TestAdminAndAgentAuthScopesDoNotCross`）。
6. **错误矩阵**：malformed JSON→400、>1MB→413、字段校验失败→422、缺失/不属己→404、唯一冲突→409、禁用服务器拉配置→403（error-handling.md:19-32）。
7. **liveness 只归 heartbeat**：任何新上报不得翻转服务器在线状态/`last_seen_at`（backend/quality-guidelines.md:20）。
8. **展示型字段不阻断**：如 `observed_ip` 无效值静默忽略、永不 422（database-guidelines.md:90-98）——检测展示结果同理。
9. **前端**：types.ts 单一类型属主；只经 `api/http.ts` 发请求；`vue-tsc + eslint + build` 全过才算完（frontend/directory-structure.md:38-41）；视觉只用语义 token；新路由加进 `router/navigation.ts`。
10. **验证命令**（backend/quality-guidelines.md:31-40）：`go build/vet/test -race`（+integration tag）、`cd web && npm run typecheck && npm run build && npm run lint`、`make build`。
11. **迁移**：追加 `NNNN_*.sql`；unix 秒时间戳；snake_case JSON；重建父表走备份-重建流程并写迁移测试（database-guidelines.md:14-20, 71-78）。

---

## 7. Agent 版本/能力协商现状

- **没有能力协商机制**。panel 只被动记录版本：heartbeat 的 `version` 写入 `agents.version` 和 `servers.agent_version`（agent.go:87-90 → repo/agent_ops.go:12-21），并透出到 `serverDTO.agent_version`（dto.go:211）供 UI 展示。
- 唯一的"软协商"：heartbeat 响应的 `heartbeat_interval_seconds` 可由 panel 下发调整 agent 心跳频率（loop.go:213-215）；`renderer_version`（`singbox.ContractVersion`）只是配置渲染契约标记。
- 若新检测需要「panel 声明开哪些检测」，可行通道是现有 extension-field 先例：`public_ip`/`last_apply_error` 都是"panel 忽略未知字段、可选扩展字段"模式（api-contract.md heartbeat 节）；或在 `GET /api/agent/config` 响应里加检测开关块（agent 按版本判断是否使用）。

---

## 8. 新检测功能落点映射（每层）

| 层 | 文件落点 | 依据模式 |
|---|---|---|
| Agent 检测实现 | `internal/agentruntime/detection.go`（+ `detection_linux.go`/`detection_other.go` 如需平台分支） | `MetricsCollector`（metrics_linux.go）+ `MetricsSource` 接口注入（loop.go:55-57）；IP 检测已有 `PublicIPProvider`（publicip.go）可直接复用 |
| Agent 循环接线 | `internal/agentruntime/loop.go`：新增 ticker/pass 或挂在 `telemetryPass`；`LoopOptions` 加字段；`internal/agentstate/state.go` 加 `<X>BatchSeq` | 三个 ticker + flush 模式（loop.go:119-152、316-360） |
| Agent 配置入口 | `internal/config/config.go`：`Agent`/`agentFile` 加字段 + `AGENT_*` env | `Collection{Traffic,Visits}` 开关先例（config.go:114-117, 331-336） |
| Agent HTTP client | `internal/agentclient/client.go`：新增 `XxxBatch/XxxAck` 类型 + `Client.Xxx()` 方法指向 `/api/agent/xxx` | `Traffic/Devices/Visits` 方法（client.go:204-226） |
| Panel 路由 | `internal/web/web.go:128-134` `registerAgentRoutes` 加一行 `mux.HandleFunc("POST /api/agent/<x>", h.requireAgent(h.handleAgentX))` | 现有 5 条 agent 路由 |
| Panel handler | 新文件 `internal/web/agent_detection.go`（或并入 agent_telemetry.go）：decodeJSON + scope 校验 + batch 上限 + RFC3339 校验 | `handleAgentTraffic`（agent_telemetry.go:69-141） |
| Panel repo | 新文件 `internal/repo/detection.go`：`Ingest<X>Batch`（数据行 + `<x>_batches` 标记同 tx）+ `Last<X>Seq`；heartbeat handler 里读取 seq 回传 | `IngestTrafficBatch`/`lastBatchSeq`（telemetry.go:41-121, 244-251） |
| DB 迁移 | `internal/db/migrations/0019_<detection>.sql`：结果表（无 FK 或按语义带级联）+ `detection_batches` 类标记表 + 索引 | 0002_visit_records.sql、0001 traffic_batches |
| Heartbeat 响应扩展 | `internal/web/agent.go:131-139` 加 `"<x>_seq"`；`agentclient.HeartbeatResponse` 同步加字段 | `traffic_seq/device_seq/visit_seq` 现状 |
| 展示 API | `internal/web/web.go registerAdminRoutes` 加 `GET /api/servers/{id}/detections` 类路由；DTO 加进 `dto.go`；结果映射进 `serverDTO`/`serverDetailDTO` 视需要 | `handleServerVisits`/`writePage`（visits.go:63-83） |
| 配置开关 | settings 表新 key（如 `collection.detections`）+ `web/settings.go` GET/PUT + 可选 heartbeat/config 下发 | `collection.visits` 全链路（web.go:23、settings.go:53-58、agent_telemetry.go:258-265） |
| 契约文档 | `docs/api-contract.md` Agent 章节（:688-843）+ 对应 admin 章节，先行修改 | 现有 heartbeat/public_ip 扩展字段写法 |
| Web UI | `web/src/api/types.ts` 加类型 + 新 `api/detections.ts`；`ServerDetailPage.vue` 加结果展示块；需要独立页则 `pages/` + `router/index.ts` + `navigation.ts` | `api/servers.ts` + `ServerDetailPage.load()` 模式 |
| 契约测试 | `internal/e2e/agent_flow_test.go` 补 agent→panel 全链路；`internal/web/agent_test.go` 补 handler 校验/幂等 | 现有遥测测试布局 |

---

## Caveats / Not Found

- 未发现任何现有"检测"类代码或调度器（IP/解锁/回程检测均不存在）；panel 侧唯一后台 goroutine 是 janitor。
- 未发现 agent 能力/特性协商协议（仅有版本记录 + interval 下发 + config revision 轮询三种机制）。
- `internal/web/install_agent.go`（installer 脚本）与检测无关，未深入。
- `subscription` 包只做订阅解析/渲染，与本任务无直接复用关系（但其「无网络 IO 读缓存 + 手动 refresh 触发」的划分对解锁检测的触发方式有参考价值）。
- 任务目录按指令写入 `.trellis/tasks/12-07-detection-suite/research/`；`task.py current` 的 session-fallback 指向 `12-07-return-route-detection`，以显式指令为准。
