# 共享技术设计：检测框架 + 三类检测（父任务）

> 本文是三个子任务共享的设计决策。子任务 design.md 只写自身差异，并引用本文。
> 依据：`research/current-architecture.md`（现有集成点）、`research/reference-project.md`(参考实现）。

## 1. 总体架构

```
管理端点击「开始检测」
      │ POST /api/servers/{id}/detections/{type}/run
      ▼
Panel: 创建 detection_runs(pending) 行，bump server_revisions? 否 → 独立 detection_epoch
      │
Agent 心跳 GET /api/agent/heartbeat 响应带 detection_epoch
      │ epoch > state.AppliedDetectionEpoch → 立即拉取
      ▼
GET /api/agent/detections/pending  →  [{run_id, type, params}]
      │ Agent 逐个（并发≤3）执行检测
      ▼
POST /api/agent/detection-results  →  {run_id, ok, error, results[]}
      │
Panel: run 状态 pending/running → completed|failed；upsert 最新结果快照表
      │
管理端 GET /api/servers/{id}/detections  →  {runs:[最近运行], ip:[], unlock:[], back_route:[]}
```

关键决策：

| 决策点 | 选择 | 理由 |
|---|---|---|
| 触发方式 | 手动按需（管理端按钮） | 对齐参考项目；不做定时调度，MVP 最小 |
| Agent 感知通道 | 心跳响应加 `detection_epoch`（per-server 单调计数） | 复用现有 heartbeat 30s 轮询；与 `server_revision` 模式同构但**不复用** revision（检测不是内核配置，避免重启内核） |
| 待办获取 | 独立 `GET /api/agent/detections/pending` | 心跳响应保持精简；待办可能带 params |
| 结果上报 | 独立 `POST /api/agent/detection-results`，按 run 一次性上报 | 检测结果是低频快照而非批流，不需要 seq 分批 |
| 幂等 | run 状态机单次转移（pending→running→completed/failed），重复上报对已完成 run 返回 200 no-op | 对齐 `(agent_id, seq)` 幂等精神，但快照类不需要批次表 |
| 执行位置 | Agent 进程内 goroutine，单 run 超时独立控制 | 回程检测最坏数十秒，绝不能阻塞心跳/同步 ticker → 独立检测循环 |
| 结果留存 | 每类一张快照表（主键 = server_id + 维度键），只存最新 | 对齐参考项目「按唯一键 upsert」；无历史曲线需求 |
| mtr 依赖 | `exec.LookPath("mtr")`，缺失时 run failed 且 error 明确 | Agent 可能在无 mtr 的机器/Docker 上运行，不能崩 |

## 2. 数据模型（迁移 `0019_detection_framework.sql`）

```sql
-- 检测运行请求生命周期
CREATE TABLE detection_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id    INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    type         TEXT    NOT NULL CHECK (type IN ('ip','unlock','back_route')),
    params_json  TEXT    NOT NULL DEFAULT '',
    state        TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','running','completed','failed')),
    error        TEXT    NOT NULL DEFAULT '',
    requested_at INTEGER NOT NULL,
    started_at   INTEGER NOT NULL DEFAULT 0,
    finished_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_detection_runs_server ON detection_runs(server_id, type, requested_at DESC);
-- 同一 server 同一类型只允许一个未完成请求（partial index 需 SQLite 3.8+，modernc 支持）
CREATE UNIQUE INDEX idx_detection_runs_active
    ON detection_runs(server_id, type) WHERE state IN ('pending','running');

-- IP 检测最新快照（R1）
CREATE TABLE ip_detection_results (
    server_id  INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    source     TEXT    NOT NULL,
    ip_version TEXT    NOT NULL DEFAULT 'v4',
    ip         TEXT    NOT NULL DEFAULT '',
    asn        TEXT    NOT NULL DEFAULT '',
    as_org     TEXT    NOT NULL DEFAULT '',
    country    TEXT    NOT NULL DEFAULT '',
    city       TEXT    NOT NULL DEFAULT '',
    ip_type    TEXT    NOT NULL DEFAULT '',
    native     TEXT    NOT NULL DEFAULT '',
    latitude   REAL    NOT NULL DEFAULT 0,
    longitude  REAL    NOT NULL DEFAULT 0,
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, source, ip_version)
);

-- 解锁检测最新快照（R2）
CREATE TABLE unlock_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    platform    TEXT    NOT NULL,
    status      TEXT    NOT NULL CHECK (status IN ('true','false','reject','unknown')),
    region      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, platform)
);

-- 回程检测最新快照（R3）
CREATE TABLE backroute_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    city        TEXT    NOT NULL,
    telecom     TEXT    NOT NULL DEFAULT '',
    unicom      TEXT    NOT NULL DEFAULT '',
    mobile      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, city)
);
```

- 全部 unix 秒时间戳；快照 upsert 用 `INSERT ... ON CONFLICT DO UPDATE`（先例 `online_devices`，telemetry.go:188-198）。
- `detection_epoch` 计数器：新表 `server_detection_epochs(server_id PK, epoch, updated_at)`，run 创建/取消时同 tx `epoch=epoch+1`（模式照抄 `repo/revisions.go`）。

## 3. Panel↔Agent 协议（契约先行，改 `docs/api-contract.md`）

### 3.1 心跳响应扩展（可选字段，老 Agent 兼容）

```jsonc
// HeartbeatResponse 追加
{ "detection_epoch": 7 }   // 缺省视为 0（旧 Panel），Agent 侧 0 表示无检测能力
```

### 3.2 待办拉取

```
GET /api/agent/detections/pending
→ 200 { "epoch": 7, "runs": [ { "id": 42, "type": "ip", "params": {"source":"ip.net.coffee"} } ] }
```
- `requireAgent`；server_id 从 key 派生；只返回 `state IN ('pending','running')` 的 run。
- Agent 成功接收后无需 ack——结果上报即隐式消费；epoch 由 Agent 拉取后记录为 `AppliedDetectionEpoch`，避免重复拉取已完成的。

### 3.3 结果上报

```
POST /api/agent/detection-results
{ "run_id": 42, "type": "ip", "ok": true, "error": "", "started_at": "...", "finished_at": "...",
  "results": [ {...按 type 区分的快照对象...} ] }
→ 200 { "accepted": true, "run_state": "completed" }
→ 200 { "accepted": false, "run_state": "completed" }   // 重复上报已完成的 run：no-op 幂等
→ 404 run 不存在或不属于本 server；422 校验失败；413 超限
```
- `results` 上限 64 条（解锁 16 平台足够），复用 1MB body 上限。
- 时间戳 RFC3339 且 ±24h 内（对齐遥测校验）。
- 结果落库 + run 状态转移**同一 tx**（database-guidelines：数据行与标记同 tx）。
- **不 bump server_revisions、不写 last_seen_at、不改 status**（quality-guidelines 红线 20/7）。

### 3.4 管理端 API

```
POST /api/servers/{id}/detections/{type}/run   body {"params": {...}}  → 201 {run}
GET  /api/servers/{id}/detections              → { epoch, runs:[最近10条], ip:[], unlock:[], back_route:[] }
POST /api/servers/{id}/detections/{run_id}/cancel  → 200（pending → 直接置 cancelled? ）
```
- MVP 简化：**不做 cancel**（pending 超时清理交给 janitor 或后续迭代，写入子任务回执）。
- `GET` 返回三类快照 + 最近 run 列表（含 state/error/finished_at），UI 一次拉全。
- DTO 进 `dto.go`；错误矩阵按 error-handling.md（404 server 不存在 / 409 已有未完成 run）。

## 4. Agent 侧设计

### 4.1 检测器接口与注册表（照抄 MetricsSource 模式）

```go
// internal/agentruntime/detection.go
type DetectionResult = map[string]any  // 具体快照结构按类型定义，序列化后进 results[]

type Detector interface {
    Type() string                                   // "ip" | "unlock" | "back_route"
    Run(ctx context.Context, params json.RawMessage) ([]DetectionResult, error)
}

type DetectorRegistry struct{ /* type → Detector */ }   // 注册表：子任务各自注册自己的实现
```

- `LoopOptions` 增加 `Detections DetectorRegistry`（可空：老配置/无检测器 = 跳过检测循环）。
- 新增 `detectionPass` 循环：不单独开 ticker，挂在 heartbeatPass 之后——心跳发现 epoch 变化 → `nudge` 检测通道 → 拉待办 → 为每个 run 起 goroutine（并发 ≤ 2，单 run ctx 超时 90s）→ 逐个上报。检测执行**绝不阻塞** heartbeat/sync/telemetry 三 ticker。
- `agentstate` 增加 `AppliedDetectionEpoch int64`。
- `agentclient` 增加 `DetectionPending()` / `DetectionResults()` 方法 + 类型。

### 4.2 平台健壮性

- 每个 Detector 内部并发子项（如 16→6 平台、9 组 mtr）用 goroutine + WaitGroup（对齐参考实现），子项失败不拖垮整 run：解锁平台失败记 `unknown`，mtr 组失败记 `检测失败`。
- IP/解锁检测全部出站 HTTP：复用参考项目的超时/UA/不跟随重定向策略；Disney 模板懒加载 + 进程内缓存。

## 5. Web UI 设计

- 新页 `web/src/pages/ServerDetectionsPage.vue`（路由 `/servers/:id/detections`，注册进 `router/index.ts` + `navigation.ts`；ServerDetailPage 加入口按钮）。
- 三卡片布局（对齐参考 Detect.vue）：IP / 解锁 / 回程；每卡片头部「最后检测时间 + 开始检测按钮（含 loading）」。
- 状态映射：解锁 true=绿/false=红/reject=黄/unknown=灰；回程 GIA/9929/CMIN2=绿、GT/4837/CMI=黄、其余=红、检测失败=灰。
- pending/running 轮询：发起检测后每 5s 轮询 `GET /api/servers/{id}/detections` 直到对应 run 终态（上限 2 分钟）。
- `api/detections.ts` + `types.ts` 类型（契约镜像，单一属主）。

## 6. 分层落点（各子任务共用）

| 层 | 文件 |
|---|---|
| 契约 | `docs/api-contract.md`（最先改） |
| 迁移 | `internal/db/migrations/0019_detection_framework.sql`（子任务1建框架三表；2/3 无迁移） |
| Repo | `internal/repo/detection.go`（runs CRUD + epoch + 三快照 upsert） |
| Panel handler | `internal/web/detection_admin.go` + `internal/web/agent_detection.go` |
| 路由 | `internal/web/web.go`：admin 3 条 + agent 2 条 |
| 心跳 | `internal/web/agent.go` 响应加 `detection_epoch`；`agentclient.HeartbeatResponse` 同步 |
| Agent 框架 | `internal/agentruntime/detection.go` + loop 接线 + `agentstate` |
| 各检测实现 | `internal/agentruntime/detect_ip.go` / `detect_unlock.go` / `detect_backroute.go` |
| UI | `web/src/api/detections.ts`、`types.ts`、`pages/ServerDetectionsPage.vue`、router/navigation |

## 7. 权衡与风险

- **mtr 依赖**：裸机需 `mtr-tiny`；agent Docker 镜像需加装 + `NET_RAW`。子任务3负责 deploy/ 适配与 README 说明。缺失时功能降级不崩溃。
- **解锁检测脆弱性**：Cookie/接口随时可能失效（参考项目同样问题），故全部包在「单平台失败→unknown」兜底内，注册表化便于热修。
- **老 Agent 新 Panel / 新 Agent 老 Panel**：`detection_epoch` 缺省 0 + pending 拉取仅在新 Agent 生效；旧 Agent 忽略未知字段（现有协议已容忍扩展字段）。
- **安全**：结果内容全部为展示型数据（IP/ASN/线路/状态），无敏感凭据；上报字段白名单校验，未知字段忽略（对齐 decodeJSON 行为）。
