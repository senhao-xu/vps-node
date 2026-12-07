# 技术设计：解锁检测（流媒体/AI 服务）

> 共享框架已在子任务 1 落地（`detection-guidelines.md` spec）。本任务只新增 `unlock` 检测类型：Agent 端平台检测器 + Panel 端 unlock 分发臂 + UI 解锁卡片。契约先行：先改 `docs/api-contract.md`。

## 1. wire 契约增量

### 1.1 结果上报（type=unlock 的 results items）

```jsonc
// POST /api/agent/detection-results，type="unlock" 时
{ "run_id": 43, "type": "unlock", "ok": true, ..., 
  "results": [ { "platform": "netflix", "status": "true|false|reject|unknown", "region": "US" } ] }
```

### 1.2 管理端

- `POST /api/servers/:id/detections/unlock/run`：从 422 reserved 变为可用；body 可为空或 `{"params":{}}`（unlock 无参数，任何非空 params 内未知字段忽略、不校验额外键）。
- `GET /api/servers/:id/detections` 的 `unlock` 数组变为真实快照：`{ "platform", "status", "region", "detected_at" }`。
- `back_route` 仍 reserved 422。

## 2. 数据层

- 迁移**无新增**（`unlock_detection_results` 表在 0019 已建）。
- `internal/repo/detection.go` 追加（模式照抄 IP 版）：
  - `UnlockResult` struct：`ServerID int64; Platform, Status, Region string; DetectedAt time.Time`
  - `CompleteUnlockDetectionRun(ctx, run, results, detectedAt, errMsg, now) (bool, error)`：单 tx claim + upsert（`INSERT ... ON CONFLICT(server_id, platform) DO UPDATE`）+ complete
  - `ListUnlockDetectionResults(ctx, serverID) ([]UnlockResult, error)`（按 platform 排序）

## 3. Agent 检测器 `internal/agentruntime/detect_unlock.go`

### 3.1 结果与分发结构

```go
type UnlockStatus string  // "true" | "false" | "reject" | "unknown"
type UnlockResultItem struct { Platform, Status, Region string }

type unlockCheckFunc func(ctx context.Context, h *unlockHTTP) (UnlockResultItem, error)
// 平台注册表：map[platform]unlockCheckFunc；UnlockDetector.Run 并发跑全部平台（goroutine+WaitGroup），
// 单平台 error → {platform, "unknown", ""}；整 run 只在全平台 panic 时失败（不会发生，均被 recover 为 unknown）
```

- `unlockHTTP`：封装两个 client（`noRedirect` 不跟随重定向 / `follow` 跟随）+ 统一 UA + 10s 超时；endpoint 均可注入（httptest 友好）。
- Detector `Type() = "unlock"`；`Run(params)` 忽略 params（前端按钮无参数）。结果 `Results` 为 `[]UnlockResultItem`。

### 3.2 六平台检测逻辑（照参考实现，见 `research/reference-project.md` §三）

| 平台 | 端点 | 判定 |
|---|---|---|
| netflix | `GET title/81280792` + `title/70143836`（带硬编码 Cookie） | 都含 `Oh no!` → reject（仅自制）；任一不含 → true + Region=`"country":"XX"` |
| disney | bamgrid 四步（devices→token→graphql→disneyplus.com），Bearer 固定；cookies 模板懒加载自 GitHub（1-stream/RegionRestrictionCheck cookies 文件，1 行 token body / 8 行 graphql body）+ 进程内缓存；模板不可用 → unknown | `forbidden-location`/403 → false；`inSupportedLocation=false` → false（带 Region）；preview/unavailable → false；否则 true |
| youtube_premium | `GET youtube.com/premium`（UA+Cookie） | `www.google.cn` → false/CN；`Premium is not available` → false；`ad-free` → true；Region=`INNERTUBE_CONTEXT_GL` |
| chatgpt | `GET api.openai.com/compliance/cookie_requirements`（Bearer null）+ `GET ios.chat.openai.com` | r1=含 unsupported_country；r2=不含 vpn；!r1&&!r2→true；r1&&r2→false；单侧→reject |
| claude | `GET claude.ai/`（跟随重定向） | 终 URL 含 anthropic.com/app-unavailable-in-region → false；否则 true |
| gemini | `GET gemini.google.com`（UA） | 正则 `"45631641":true` 命中 → true，否则 false |

- 模板拉取：`mediaCookie()` 惰性 + `sync.Once`/mutex 缓存；测试可注入固定模板。
- 平台名常量与 UI 分组：流媒体 netflix/disney/youtube_premium；AI chatgpt/claude/gemini。

## 4. Panel 侧

- `internal/web/agent_detection.go`：results 分发加 `"unlock"` 臂 → 解析 `[]unlockResultDTO`（校验 status ∈ {true,false,reject,unknown}）→ `CompleteUnlockDetectionRun`。
- `internal/web/detection_admin.go`：run 路由白名单加 `unlock`（params 忽略）。
- `internal/web/dto.go`：`unlockDetectionDTO{Platform,Status,Region,DetectedAt}` + detectionsDTO.Unlock 填充。
- `internal/agentclient`：`UnlockResultItem` 类型 + `DetectionResultRequest.Results` 需支持两种 item 类型——方案：`Results []json.RawMessage` + 两个 item 类型由 agent 端序列化；或改为 `Results []DetectionResultItem` 联合（interface + marshal）。**采用**：`DetectionResultRequest` 加字段不变，把 `Results` 类型改为 `[]DetectionItem`，`DetectionItem = json.RawMessage`（agent 端各自 marshal IPResultItem / UnlockResultItem）；panel 侧按 type 解码。保持 wire 不变。

## 5. Web UI

- `ServerDetectionsPage.vue` 解锁卡片从「暂未开放」改为功能卡：
  - 6 平台格子（流媒体 3 + AI 3），每格：平台名 + 状态徽章（true=可用绿 / false=不可用红 / reject=受限黄 / unknown=未知灰，复用 `labels.ts` 模式）+ Region 码。
  - 开始检测按钮 + 轮询（与 IP 卡共用轮询逻辑，watch 对应 type 的 active run）。
- `labels.ts`：`unlockStatusLabel`；`types.ts`：`UnlockDetectionResult`。

## 6. 测试

- `agentruntime/detect_unlock_test.go`：6 平台 × httptest 假端点，覆盖各判定分支 + 单平台失败→unknown + 模板注入。
- `web/agent_detection_test.go`：unlock results 落库/幂等/status 白名单 422。
- `web/detection_admin_test.go`：unlock run 201（原 422 用例更新为 back_route 仍 422）。
- `e2e/detection_flow_test.go`：追加 unlock run 全链路。
- UI 三连。
