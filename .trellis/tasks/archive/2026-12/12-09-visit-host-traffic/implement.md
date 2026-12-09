# Implement: 访问记录流量统计（逐条 + 按域名聚合）

依赖顺序：内核 → agent 透传 → 面板入库 → 管理端查询 → 前端 → 文档。
每步完成即编译/测试，最后全量验证。

## Step 1 内核：连接关闭记录 + 字节 + visitTail

- [ ] `internal/kernel/singbox/types.go`：`Visit` 增加 `Upload`/`Download int64`。
- [ ] `internal/kernel/singbox/tracker.go`：
  - `connEntry` 增加 `destHost string`、`destPort int`，`entry()` 写入；
  - 移除 `entry()` 里的 `recordVisit` 调用；`release(e)` 改为以
    `e.upload/e.download` 最终值 + `time.Now()` 调 `recordVisit(e)`；
  - `recordVisit` 从 metadata 取目标改为直接用 entry 字段。
- [ ] `internal/kernel/singbox/runtime.go`：新增 `visitTail`；
  `DrainVisits()` 返回 tail+tracker 并清空；`Start()` 在 `stopLocked()` 后、
  换 tracker 前转移旧 tracker 缓冲；`Stop()` 在 `stopLocked()` 后转移
  （不清空 tail）。
- [ ] `internal/agentruntime/loop.go` `shutdownFlush`：`DrainVisits()` 移到
  `kernel.Stop()` 之后。
- [ ] 测试：
  - `tracker_test.go`：更新 `TestTrackerRecordsVisitDestination` 等为
    close 后断言；新增用例：写入 N 字节 → 关闭 → drain 得到
    `Upload/Download`；drain 二次为空。
  - 新增 `runtime` 用例：建立连接 → Start 新配置（替换 tracker）→
    DrainVisits 拿到旧连接的关闭记录（尾巴不丢）。
  - `runtime_security_test.go`、`loop_test.go`（visits 用例）按新语义修正。
- 验证：`go test ./internal/kernel/... ./internal/agentruntime/...`

## Step 2 上报链路透传字节

- [ ] `internal/agentclient/client.go`：`VisitRecord` + `Upload`/`Download`。
- [ ] `internal/agentruntime/loop.go` `buildVisitBatches`：透传两字段。
- [ ] `internal/agentruntime/loop_test.go`：上报断言包含字节。
- 验证：`go test ./internal/agentruntime/... ./internal/agentclient/...`

## Step 3 面板入库 + 迁移

- [ ] 迁移 `internal/db/migrations/0024_visit_record_traffic.sql`：
  `visit_records` 与 `visit_daily_domains` 各加
  `upload`/`download INTEGER NOT NULL DEFAULT 0`。
- [ ] 新增 `internal/db/migration_visit_traffic_test.go`（对齐 0023 测试模式：
  迁移幂等 + 新列可写查）。
- [ ] `internal/repo/visits.go`：`NewVisitRecord`/`VisitRecord` + 字节；
  `IngestVisitBatch` INSERT 加列、daily UPSERT `DO UPDATE` 累加两列；
  `ListVisits` SELECT 加列。
- [ ] `internal/web/agent_telemetry.go`：`agentVisitRecord` + 字段与
  非负校验。
- [ ] 测试 `internal/web/agent_test.go`：visit payload 带字节；
  断言 visit_records 落字节；同 key 两次上报 daily 累加；
  同 batch_seq 重放不重复累计字节（对齐现有 dedup 用例）；
  `collection.visits=false` 不入库（已有用例，确认不受影响）。
- 验证：`go test ./internal/db/... ./internal/repo/... ./internal/web/...`

## Step 4 管理端查询：列表字节 + top metric

- [ ] `internal/repo/visits.go`：`TopHost` + `Upload`/`Download`；
  `TopVisitHosts` 增加 metric 参数（hits / traffic 排序 + SUM 列）。
- [ ] `internal/web/visits.go`：`handleVisitTop` 解析 `metric`
  （默认 hits，非法值 400）。
- [ ] `internal/web/dto.go`：`visitDTO` + `upload`/`download`；
  `topHostDTO` + `upload`/`download`/`total`。
- [ ] 测试 `internal/web/visits_test.go`：`metric=traffic` 排序与字段；
  默认 hits 行为不变。
- 验证：`go test ./internal/repo/... ./internal/web/...`

## Step 5 前端

- [ ] `web/src/api/types.ts`：`Visit`/`TopHost` 新字段。
- [ ] `web/src/api/visits.ts`：`TopHostParams.metric`。
- [ ] `web/src/pages/VisitsPage.vue`：流量列（`formatBytes`，0 → `—`）；
  热门站点 次数/流量 切换 + 数值/进度条按 metric 渲染。
- [ ] `web/src/components/user/UserVisits.vue`、
  `web/src/pages/ServerDetailPage.vue`：访问记录表加流量列。
- 验证：`cd web && npm run build`

## Step 6 文档

- [ ] `docs/api-contract.md`：agent visits records、visits DTO、
  `/api/visits/top` metric 与响应字段。
- [ ] `README.md` / `README.zh-CN.md`：监控统计一句话更新。

## 收尾（Phase 2.2 / Phase 3）

- [ ] `make vet && make test` 全量通过；`web && npm run build` 通过。
- [ ] trellis-check 质量门禁通过。
- [ ] spec 更新评估（kernel close-时序/visitTail 模式值得记入 backend spec）。
- [ ] 提交：feat(visits): per-connection and per-host traffic stats。

## 回滚点

- Step 1-2 纯内核/agent 内部，回退二进制即回滚。
- Step 3 迁移仅 ADD COLUMN DEFAULT 0，旧代码显式列名查询不受影响；
  回滚无需降级迁移。
