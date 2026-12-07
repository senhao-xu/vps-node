# 技术设计：IP 检测 + 共享检测框架

> 共享架构决策见父任务 `../12-07-detection-suite/design.md`（数据模型/协议/UI 总体方案）。本文只写本子任务的实现细节与精确落点。

## 1. 迁移 `internal/db/migrations/0019_detection_framework.sql`

按父 design.md §2 原文执行：`detection_runs` + partial unique index、`ip_detection_results`、`unlock_detection_results`、`backroute_detection_results`、`server_detection_epochs`。

注意：`CHECK (type IN (...))` 中类型常量与 Go 侧 `detection.TypeIP = "ip"` 等保持一致。

## 2. Repo 层 `internal/repo/detection.go`（新文件）

```go
// 运行请求
type DetectionRun struct {
    ID          int64
    ServerID    int64
    Type        string  // ip | unlock | back_route
    ParamsJSON  string
    State       string  // pending | running | completed | failed
    Error       string
    RequestedAt time.Time
    StartedAt   time.Time
    FinishedAt  time.Time
}

CreateDetectionRun(ctx, serverID int64, typ string, paramsJSON string, now time.Time) (DetectionRun, error)
// 同 tx: INSERT runs + UPSERT epochs epoch=epoch+1；命中 partial unique index → ErrConflict

ListActiveDetectionRuns(ctx, serverID int64, typ string) ([]DetectionRun, error)   // state IN (pending,running)
ListRecentDetectionRuns(ctx, serverID int64, limit int) ([]DetectionRun, error)    // requested_at DESC
GetDetectionRun(ctx, runID int64) (DetectionRun, error)

ClaimDetectionRun(ctx, runID int64, now time.Time) error        // pending→running，幂等（已 running 也返回 nil）
CompleteDetectionRun(ctx, runID int64, errMsg string, now time.Time) error // running→completed/failed；已 completed/failed → no-op nil

GetDetectionEpoch(ctx, serverID int64) (int64, error)

// IP 快照
type IPDetectionResult struct { ServerID int64; Source, IPVersion, IP, ASN, ASOrg, Country, City, IPType, Native string; Latitude, Longitude float64; DetectedAt time.Time }
UpsertIPDetectionResults(ctx, serverID int64, results []IPDetectionResult, detectedAt time.Time) error
ListIPDetectionResults(ctx, serverID int64) ([]IPDetectionResult, error)
```

- `unlock`/`back_route` 的 repo 方法**本子任务不实现**（协议 schema 预留，后续子任务按同模式扩展 handler 的 results 分发）。
- 全部走 `Tx()`；时间 unix 秒；`mapErr` 处理 UNIQUE→ErrConflict。

## 3. Panel handler

### `internal/web/agent.go`（心跳扩展）
- 响应 map 加 `"detection_epoch": epoch`（`repo.GetDetectionEpoch`，查询失败则整体 500——与 revision 同等地位）。
- `agentclient.HeartbeatResponse` 加 `DetectionEpoch int64 \`json:"detection_epoch"\``。

### `internal/web/agent_detection.go`（新文件）

```
GET /api/agent/detections/pending
→ { "epoch": <int64>, "runs": [ {"id":42,"type":"ip","params":{...}} ] }
// ListActiveDetectionRuns(serverID)；params 解析为 json.RawMessage 直传

POST /api/agent/detection-results
body: { "run_id": 42, "ok": true, "error": "", "started_at": RFC3339, "finished_at": RFC3339,
        "results": [ { "source":"ip.net.coffee", "ip":"1.2.3.4", ... } ] }
→ 200 { "accepted": true|false, "run_state": "..." }
```

- 校验顺序：decodeJSON → `run_id`/`type` 非空且 type 白名单 → 时间戳 RFC3339 ±24h → `results` ≤ 64 条 → `GetDetectionRun` 且 `run.ServerID == agentServerIDFrom(ctx)` 否则 404。
- 幂等：run.State 已是 completed/failed → `accepted:false` 200。
- 结果落点按 type 分发：`"ip"` → 解析 `[]ipResultDTO`（字段见 §4）→ `Tx{ ClaimDetectionRun? + UpsertIPDetectionResults + CompleteDetectionRun }`。type 无对应处理器（本子任务只有 ip）→ 422 `unsupported detection type`。
- 失败上报（`ok:false`）→ 只转移 run 状态 + error，不写快照。

### `internal/web/detection_admin.go`（新文件）

```
POST /api/servers/{id}/detections/ip/run      body {"params":{"source":"ip.net.coffee"}} (可省略=默认源)
POST /api/servers/{id}/detections/unlock/run  body {}   // 本子任务注册路由但 handler 返回 422 unsupported（后续子任务接管）
POST /api/servers/{id}/detections/back_route/run  body {}  // 同上
GET  /api/servers/{id}/detections             → { "runs":[...≤10], "epoch":n, "ip":[快照数组], "unlock":[], "back_route":[] }
```

- params 校验：`source` ∈ 4 源白名单（`web` 层常量），非法 → 422；未知字段忽略。
- server 不存在 → 404；已有同类型 active run → 409 conflict。
- 服务器禁用状态不阻止检测（检测是只读探测）。

### DTO（`internal/web/dto.go` 追加）

```go
type detectionRunDTO struct { ID int64; Type, State, Error, ParamsJSON string; RequestedAt, StartedAt, FinishedAt time.Time }
type ipDetectionDTO struct { Source, IP, ASN, ASOrg, Country, City, IPType, Native string; Latitude, Longitude float64; DetectedAt time.Time }
type detectionsDTO struct { Epoch int64; Runs []detectionRunDTO; IP []ipDetectionDTO; Unlock []any; BackRoute []any }
```

## 4. Agent 侧

### `internal/agentruntime/detection.go`（新文件：框架）

```go
type Detector interface {
    Type() string
    Run(ctx context.Context, params json.RawMessage) ([]DetectedItem, error)
}
type DetectedItem = IPResultItem  // 本子任务只有 ip；用具体类型而非 map，schema 见下
```

- `DetectorRegistry`：`Register(Detector)` / `Get(type string)` / `Types() []string`；`NewDetectorRegistry()` 空注册表。
- `detectPass(l *Loop)`：
  1. `l.state.AppliedDetectionEpoch < 心跳返回的 DetectionEpoch` → `client.DetectionPending()` 拉取
  2. 逐 run：`registry.Get(type)`；未知 type → 直接上报 `ok:false, error:"unknown type"`（防卡死）
  3. 已知 type：goroutine 执行（并发≤2 via semaphore），单 run `context.WithTimeout(ctx, 90s)`；先 `ClaimDetectionRun`（agentclient `POST` 不需要——合并进结果上报：Panel 侧处理 running 状态）
  4. 上报 `client.DetectionResults(...)`；成功后 `state.AppliedDetectionEpoch = epoch`
- 结果类型（契约镜像）：

```go
type DetectionResultRequest struct {
    RunID      int64            `json:"run_id"`
    Type       string           `json:"type"`
    OK         bool             `json:"ok"`
    Error      string           `json:"error"`
    StartedAt  time.Time        `json:"started_at"`
    FinishedAt time.Time        `json:"finished_at"`
    Results    []IPResultItem   `json:"results,omitempty"`
}
type IPResultItem struct {
    Source, IPVersion, IP, ASN, ASOrg, Country, City, IPType, Native string
    Latitude, Longitude float64
}
```

### `internal/agentruntime/detect_ip.go`（IP 检测器）

- `type IPDetector struct { client *http.Client; now func() time.Time }`，`NewIPDetector()`。
- 4 个源的 fetch 函数 + 归一化，逻辑照 `research/reference-project.md` §二：
  - `ip.net.coffee`：专用强制 tcp4 client；`GET https://ip.net.coffee/cdn-cgi/trace` 解析 `ip=`；再 `GET /api/ip/lookup/{ip}`；类型判定优先级 tor/vpn/proxy→proxy、datacenter→hosting、mobile→mobile、residential→isp；原生性 countryCode==registered_country_code；geo_sources 取 g3>g2>g7。
  - `ip-api.com`：`GET http://ip-api.com/json/?fields=...`；hosting>mobile>proxy>isp。
  - `ippure.com`：`GET https://my.ippure.com/v1/info`；isBroadcast *bool 三态。
  - `ip2location.io`：`GET https://api.ip2location.io/`；仅 is_proxy。
- `Run(params)`：params.source 指定单源（空 = 默认 ip.net.coffee）；**一次只查一个源**（管理端每次点击选一个源，与参考交互一致）；源不支持 → error。
- 每源 10s 超时（受外层 90s run 超时约束）；失败返回 error（run failed），不写部分快照（简化决策：单源请求，全成或全败）。

### Loop 接线（`internal/agentruntime/loop.go`）

- `LoopOptions` 加 `Detections *DetectorRegistry`（nil = 功能关闭，向后兼容现有测试）。
- 不新增 ticker：在 `heartbeatPass` 成功后检查 epoch 变化 → `l.nudgeDetect()`（复用 nudge channel 模式或独立 channel）→ 独立 goroutine `detectWorker` 循环处理。
- `agentstate` 加 `AppliedDetectionEpoch int64`（atomic 或 mutex 保护——与现有 seq 字段同模式）。

### `internal/agentclient/client.go` 追加

```go
func (c *Client) DetectionPending(ctx context.Context) (DetectionPendingResponse, error)
func (c *Client) DetectionResults(ctx context.Context, req DetectionResultRequest) (DetectionResultAck, error)
```

### `cmd/agent/main.go` 接线

```go
registry := agentruntime.NewDetectorRegistry()
registry.Register(agentruntime.NewIPDetector())
// LoopOptions{ ..., Detections: &registry }
```

## 5. Web UI

- `web/src/api/types.ts`：`DetectionRun`、`IPDetectionResult`、`DetectionsOverview` 类型。
- `web/src/api/detections.ts`：`getServerDetections(id)`、`runServerDetection(id, type, params?)`。
- `web/src/pages/ServerDetectionsPage.vue`：
  - 三卡片骨架（IP / 解锁 / 回程），后两者渲染「暂未开放」占位（后续子任务填充）
  - IP 卡片：源下拉（4 源）+ 快照表格（IP/国家/城市/ASN/运营商/类型/原生性/经纬度）+ 最后检测时间 + 开始检测按钮（pending/running 时 loading，每 5s 轮询 `getServerDetections` 直到对应 run 终态，上限 2 分钟）
  - run 失败展示 error 文案
- `ServerDetailPage.vue` 加「检测」入口（按钮或 tab）；`router/index.ts` + `navigation.ts` 注册 `/servers/:id/detections`。

## 6. 测试设计

| 层 | 用例 |
|---|---|
| repo | `repo/detection_test.go`：run 创建/409 并发限制/claim 幂等/complete 幂等/epoch 自增/快照 upsert/级联删除 |
| panel handler | `web/detection_admin_test.go`：201/404/409/422；`web/agent_detection_test.go`：pending 列表 scope 隔离（其他 server 的 agent 看不到）、结果上报幂等、404 跨 server、422 未知 type、结果落库断言 |
| 心跳 | `web/agent_test.go` 追加：响应含 detection_epoch |
| 检测器 | `agentruntime/detect_ip_test.go`：httptest 假源 × 4，覆盖归一化/类型判定/原生性/失败路径；tcp4 特性仅断言请求构造 |
| e2e | `e2e/detection_flow_test.go`：fake agent 完整走 心跳(epoch)→pending→results→admin GET |
| UI | `cd web && npm run typecheck/build/lint` |

## 7. 兼容性

- 心跳响应新字段对旧 Agent 无影响（忽略未知字段）。
- `LoopOptions.Detections` nil 时行为与现状完全一致（所有现有测试不动）。
- 管理端 unlock/back_route run 路由先注册并返回 422 unsupported——保证前端按钮可先上骨架，后续子任务只需替换 handler 分发逻辑。
