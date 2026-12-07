# 实施计划：回程检测

> 前置：检测框架 + unlock 已合入。契约先行：第一步改 `docs/api-contract.md`。

## 阶段 A：契约与数据层

- [ ] A1. `docs/api-contract.md`：back_route run 可用；results items `{city,telecom,unicom,mobile}` + city 白名单；overview back_route 快照 schema；移除 reserved 描述
- [ ] A2. `agentclient`：`BackRouteResultItem` 类型
- [ ] A3. repo：`BackRouteResult` + `CompleteBackRouteDetectionRun` + `ListBackRouteDetectionResults`（固定 city 顺序）+ 测试
- 验证：`go build ./... && go test ./internal/repo/ ./internal/agentclient/`

## 阶段 B：Agent 回程检测器

- [ ] B1. `detect_backroute.go`：mtr 执行/解析/目标表/分类/聚合；mtrPath 可注入；LookPath 失败→run error
- [ ] B2. `detect_backroute_test.go`：stub mtr 全分支
- [ ] B3. `cmd/agent/main.go` 注册
- 验证：`go build ./... && go test ./internal/agentruntime/ ./cmd/...`

## 阶段 C：Panel handler + 部署适配

- [ ] C1. `agent_detection.go` back_route 臂 + `detection_admin.go` 全开 + `dto.go`
- [ ] C2. deploy/Dockerfile.agent 加 mtr；agent.docker-compose.yml + README 说明
- [ ] C3. web/e2e 测试追加
- 验证：`go build ./... && go test ./internal/web/ ./internal/e2e/`

## 阶段 D：Web UI

- [ ] D1. types/labels/回程卡片功能化
- 验证：`cd web && npm run typecheck && npm run lint && npm run build`

## 阶段 E：收口

- [ ] E1. 全量验证（同前清单）
- [ ] E2. spec 增量 + README 检测条目（父任务收口）
