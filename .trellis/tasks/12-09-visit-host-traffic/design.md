# Design: 访问记录流量统计（逐条 + 按域名聚合）

## 总体思路

单数据流：访问记录改为**连接关闭时**生成并携带该连接的 `upload`/`download` 字节。
逐条字节随现有 `/api/agent/visits` 通道上报；面板入库时同时写
`visit_records`（逐条）并累加 `visit_daily_domains`（聚合）。热门站点按流量排序
直接查聚合表，列表页展示逐条字节。

不新增：端点、批次表、心跳序号、Kernel 接口方法、Loop 批次状态。
`DrainVisits()` 签名不变（返回的 `Visit` 多两个字段）。

## 数据流

```
trackedConn.Close → ConnTracker.release(e)
  → recordVisit(e)  // e.upload/e.download 最终值, dest 在连接建立时已存于 entry
  → Visit{UserID, NodeID, DestHost, DestPort, Network, ClientIP, At, Upload, Download}
  → Runtime.DrainVisits()（含 visitTail）
  → Loop.appendPendingVisits → buildVisitBatches（加 upload/download）
  → POST /api/agent/visits（去重/重试语义不变）
  → handleAgentVisits 校验（字节 ≥ 0）
  → repo.IngestVisitBatch：
      visit_records INSERT（含字节）
      visit_daily_domains UPSERT hits+1 且 upload/download 累加
  → GET /api/visits[/top] → UI
```

## 模块改动

### 1. 内核 `internal/kernel/singbox`

`types.go`
- `Visit` 增加 `Upload int64` / `Download int64`。

`tracker.go`
- `connEntry` 增加 `destHost string`、`destPort int`（`entry()` 建立时写入，
  复用现有 `destinationHost()` 结果，避免重复计算）。
- `entry()` 中不再调用 `recordVisit`；改为在 `release(e)` 中调用
  `recordVisit(e)`：`Upload: e.upload.Load(), Download: e.download.Load(),
  At: time.Now()`。`host == ""` 仍跳过；截断、`maxVisits` 上限、丢弃计数
  逻辑不变（连接关闭才进缓冲，缓冲压力反而更低）。
- 设备数拒绝/未跟踪连接仍不产生记录（无 entry，语义不变）。

`runtime.go`（关键时序修复）
- 新增 `visitTail []Visit`（`r.mu` 保护），跨 tracker 存活。
- `DrainVisits()`：`tail + tracker.drainVisits()` 一起返回并清空 tail；
  tracker 为 nil 时仅返回 tail（覆盖 Stop 之后取尾巴）。
- `Start()`：`stopLocked()` 关闭旧实例（连接 Close 钩子把最终记录写进旧
  tracker 缓冲）之后、`r.tracker = tracker` 之前，把
  `previousTracker.drainVisits()` 并入 `visitTail`。恢复路径
  （新配置启动失败回滚旧 tracker）天然兼容：尾巴已转移，后续关闭记录继续进旧 tracker 缓冲。
- `Stop()`：`stopLocked()` 之后把 tracker 的 `drainVisits()` 并入 `visitTail`
  （不清空 tail），供 Stop 之后的 `DrainVisits()` 取走。
- `Loop.shutdownFlush()` 相应调整：`kernel.Stop()` **之后**再 `DrainVisits()`
  （当前是之前，会丢停机时批量关闭连接的记录）。`syncPass` 中
  Start 之前的 drain 保持不变（Start 内部转移尾巴，无需两次 drain）。

### 2. Agent 运行时与客户端

- `agentclient/client.go`：`VisitRecord` 增加 `Upload`/`Download`
  （`json:"upload"` / `json:"download"`）。
- `agentruntime/loop.go`：`buildVisitBatches` 透传两个字段。其余
  （批次、序号、冻结重放、永久拒绝推进）零改动。
- `cmd/panel-agent` 装配处无接口变化，无需改动。

### 3. 面板 HTTP `internal/web`

`agent_telemetry.go`
- `agentVisitRecord` 增加两字段；校验 `upload >= 0 && download >= 0`
  （对齐 traffic 计数校验）。其余校验/去重/开关逻辑不变。

`visits.go` + `dto.go`
- `handleVisitTop` 解析 `metric`（`hits` 默认 | `traffic`），传给 repo。
- `visitDTO` 增加 `upload`/`download`；`topHostDTO` 增加
  `upload`/`download`/`total`（`total = up + down`，恒返回，metric 只影响排序）。

### 4. 存储层 `internal/repo` + 迁移 `internal/db/migrations`

迁移 `0024_visit_record_traffic.sql`
```sql
ALTER TABLE visit_records ADD COLUMN upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_records ADD COLUMN download INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_daily_domains ADD COLUMN upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_daily_domains ADD COLUMN download INTEGER NOT NULL DEFAULT 0;
```
存量行字节为 0：列表/聚合查询按 0 展示（UI 显示 `—`）。

`repo/visits.go`
- `NewVisitRecord`/`VisitRecord` 增加 `Upload`/`Download`。
- `IngestVisitBatch`：visit_records INSERT 加两列；daily UPSERT 的
  `DO UPDATE` 增加 `upload = upload + excluded.upload,
  download = download + excluded.download`（同一事务、同一批次去重，
  重放幂等性继承自 `visit_batches`）。
- `ListVisits` SELECT 加两列。
- `TopHost` 增加 `Upload`/`Download`；`TopVisitHosts` 增加
  `metric` 参数：`hits` → `ORDER BY SUM(hits) DESC`（现状）；
  `traffic` → `ORDER BY SUM(upload + download) DESC`，SELECT 增加两个 SUM。
- 清理无需改动：两张表都在现有 janitor 路径内。

### 5. 前端 `web/src`

- `api/types.ts`：`Visit` + `upload/download`；`TopHost` +
  `upload/download/total`。
- `api/visits.ts`：`TopHostParams` + `metric?: 'hits' | 'traffic'`。
- `pages/VisitsPage.vue`：
  - 表格加"流量"列（`formatBytes(upload + download)`，0 → `—`）。
  - 热门站点卡片：`SegmentedControl` 增加 次数/流量 切换（与现有
    7/30/90 天切换并列）；metric 变化触发 `loadTop()`；数值与进度条按当前
    metric 渲染（流量 → `formatBytes(total)`，占比 `total/topMaxTotal`）。
- `components/user/UserVisits.vue`、`pages/ServerDetailPage.vue` 访问记录表格
  同步加"流量"列（共用 `Visit` 类型，保持一致）。

### 6. 文档

- `docs/api-contract.md`：agent visits records 字段、admin visits DTO、
  `/api/visits/top` `metric` 参数与响应字段。
- `README.zh-CN.md` / `README.md`：监控特性一句话提及逐条与按站点流量。

## 权衡与备选

- **visit-at-close vs visit-at-open+关闭回填**：回填需要 conn_id 关联与二次
  UPDATE，跨批次合并复杂；close 一次成型。接受时间戳语义变化与崩溃丢失窗口。
- **单流 vs 独立流量流（独立批次表+序号）**：独立流可避免"记录溢出丢字节"
  （`maxPendingVisits` 丢弃会连字节一起丢），但多一套端点/去重/序号；
  溢出阈值 10000 条且溢出本身已有 Warn 计数，单流收益足够。若后续出现
  系统性字节低估，再拆独立流（演进路径清晰：新端点 + `host_traffic_batches`）。
- **聚合查 visit_records vs visit_daily_domains**：前者免维护聚合但逐条表
  受 `retention.visit_days` 清理且行数大；沿用聚合表（90 天窗口、行数有界），
  与热门站点现状一致。

## 兼容与回滚

- 旧 agent（无字节字段）：handler 校验按 0 处理，行为同现状。
- 新 agent + 旧面板：多余 JSON 字段被忽略，上报不失败。
- 回滚 = 回退二进制；迁移仅 ADD COLUMN（带默认值），旧代码 SELECT 显式列名，
  不受新列影响，无需迁移回退。
