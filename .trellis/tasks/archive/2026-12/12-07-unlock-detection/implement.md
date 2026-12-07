# 实施计划：解锁检测

> 前置：检测框架已合入（commit 1779019）。契约先行：第一步改 `docs/api-contract.md`。

## 阶段 A：契约与数据层

- [ ] A1. `docs/api-contract.md`：unlock run 路由从 reserved 改为可用（无参数）；results items 增加 unlock schema `{platform,status,region}`；`GET detections` 的 unlock 快照 schema；back_route 仍 reserved
- [ ] A2. `internal/agentclient/client.go`：`Results` 改为 `[]json.RawMessage`（`DetectionItem` 别名）+ 新增 `UnlockResultItem` 类型；`IPResultItem` 序列化点同步（detect_ip/detection.go marshal）
- [ ] A3. `internal/repo/detection.go`：`UnlockResult` + `CompleteUnlockDetectionRun` + `ListUnlockDetectionResults`；`detection_test.go` 追加 unlock 用例
- 验证：`go build ./... && go test ./internal/repo/ ./internal/agentclient/`

## 阶段 B：Agent 解锁检测器

- [ ] B1. `internal/agentruntime/detect_unlock.go`：unlockHTTP client 封装 + 6 平台 check 函数 + 注册表 + 并发执行（单平台失败→unknown）
- [ ] B2. `detect_unlock_test.go`：httptest 假端点全覆盖
- [ ] B3. `cmd/agent/main.go` 注册 UnlockDetector；`detection.go` 的 results 上报改造为 DetectionItem marshal（IP 路径回归）
- 验证：`go build ./... && go test ./internal/agentruntime/ ./cmd/...`

## 阶段 C：Panel handler

- [ ] C1. `web/agent_detection.go`：unlock 分发臂（status 白名单）+ `detection_admin.go` unlock run 可用
- [ ] C2. `dto.go` unlockDetectionDTO + overview 填充
- [ ] C3. handler 测试更新/追加
- 验证：`go build ./... && go test ./internal/web/`

## 阶段 D：Web UI

- [ ] D1. `types.ts` + `labels.ts` + `detections.ts`（无需改）+ 解锁卡片功能化
- 验证：`cd web && npm run typecheck && npm run lint && npm run build`

## 阶段 E：收口

- [ ] E1. `e2e/detection_flow_test.go` 追加 unlock 全链路
- [ ] E2. 全量验证（同子任务 1 清单）
- [ ] E3. spec 增量（若有新约定，追加到 detection-guidelines.md）

## 回滚点

- 每阶段独立回滚；无迁移变更；`back_route` 仍为 reserved 不受影响。
