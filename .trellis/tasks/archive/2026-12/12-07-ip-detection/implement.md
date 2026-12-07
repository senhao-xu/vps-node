# 实施计划：IP 检测 + 共享检测框架

> 契约先行红线：第一步必须改 `docs/api-contract.md`，之后 panel handler、agentclient、web types 三处同步。
> 验证命令贯穿每步：`go build ./... && go vet ./... && go test ./...`（最后加 `-race` + integration tag）。

## 阶段 A：契约与数据层

- [ ] A1. `docs/api-contract.md`：Agent 章节加 `detection_epoch` 心跳字段、`GET /api/agent/detections/pending`、`POST /api/agent/detection-results`；管理端章节加 `POST /api/servers/{id}/detections/{type}/run`、`GET /api/servers/{id}/detections`（含 ip 快照 schema；unlock/back_route 标注 reserved）
- [ ] A2. 迁移 `internal/db/migrations/0019_detection_framework.sql`（父 design §2 五张表/索引）
- [ ] A3. `internal/repo/detection.go`：runs CRUD + epoch + IP 快照 upsert（design §2 签名）
- [ ] A4. `internal/repo/detection_test.go` 全部用例通过
- 验证：`go build ./... && go test ./internal/repo/ ./internal/db/`

## 阶段 B：Agent 框架 + IP 检测器

- [ ] B1. `internal/agentclient/client.go`：`DetectionEpoch` 心跳响应字段 + `DetectionPending()` / `DetectionResults()` + 类型
- [ ] B2. `internal/agentruntime/detection.go`：Detector 接口 / DetectorRegistry / detectPass worker / DetectedItem-IPResultItem 类型
- [ ] B3. `internal/agentruntime/detect_ip.go`：4 源 fetch + 归一化（严格照 `research/reference-project.md` §二）
- [ ] B4. loop 接线：LoopOptions.Detections、heartbeatPass epoch 检查、detectWorker goroutine；`agentstate` 加 AppliedDetectionEpoch；`cmd/agent/main.go` 注册 IPDetector
- [ ] B5. `internal/agentruntime/detect_ip_test.go`（httptest 假源）+ loop 接线测试（nil registry 向后兼容）
- 验证：`go build ./... && go test ./internal/agentruntime/ ./internal/agentclient/ ./cmd/...`

## 阶段 C：Panel handler + 管理端 API

- [ ] C1. `internal/web/agent.go`：心跳响应加 `detection_epoch`
- [ ] C2. `internal/web/agent_detection.go`：pending + results 两 handler（校验矩阵/scope/幂等/type 分发）
- [ ] C3. `internal/web/detection_admin.go`：3 条 run 路由（unlock/back_route 422 unsupported）+ `GET detections` 聚合
- [ ] C4. `internal/web/web.go` 注册 5 条新路由；`dto.go` 加 DTO
- [ ] C5. handler 测试：`web/detection_admin_test.go` + `web/agent_detection_test.go` + `web/agent_test.go` 心跳断言追加
- 验证：`go build ./... && go test ./internal/web/`

## 阶段 D：Web UI

- [ ] D1. `web/src/api/types.ts` + `web/src/api/detections.ts`
- [ ] D2. `web/src/pages/ServerDetectionsPage.vue`（三卡片骨架 + IP 卡片完整 + 轮询）
- [ ] D3. 路由/导航/入口：`router/index.ts`、`navigation.ts`、`ServerDetailPage.vue`
- 验证：`cd web && npm run typecheck && npm run build && npm run lint`

## 阶段 E：全链路与收口

- [x] E1. `internal/e2e/detection_flow_test.go`：fake agent 全链路
- [x] E2. 全量验证：`go build ./... && go vet ./... && go test -race ./...`、web 三连、`make build`
- [x] E3. 自查红线：检测上报不改 last_seen_at/status/revision（断言见 `internal/web/agent_detection_test.go` TestAgentDetectionResultsLivenessRedLines + `detection_admin_test.go` revision 断言，e2e 不重复）；契约文档与实现一致（detection_epoch/pending/results/run 端点均有对应章节）
- [ ] E4. 更新 README（功能简介加三大检测条目可留待父任务收口时统一——本任务只补协议相关无，按指令跳过）

## 回滚点

- 每阶段独立可回滚；迁移 0019 为纯新增表（无重建），回滚 = revert commit 后迁移不回滚（schema_migrations 已记录，无副作用）。
- `LoopOptions.Detections` nil 保证 agent 行为完全向后兼容。

## 审查门

- 阶段 A 完成后：契约文档 diff 审查（最小显式 diff）
- 阶段 C 完成后：错误矩阵与 scope 隔离测试审查（对照 backend/error-handling.md）
- 全部完成后：trellis-check 全量检查
