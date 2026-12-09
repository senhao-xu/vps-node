# PRD: 访问记录流量统计（逐条 + 按域名聚合）

## 背景

访问记录目前只记录"连接事件"（用户/节点/目标域名/端口/时间），存储层仅按
`hits`（连接次数）聚合。流量统计（上传/下载字节）只汇总到 (用户, 节点) 二元组，
无法回答"某用户/节点用掉的 2G 流量具体是哪个网站消耗的"。

内核（`internal/kernel/singbox/tracker.go`）已在每个连接上逐字节计数
（`trackedConn`/`trackedPacketConn`），且连接建立时已知目标域名——具备按
连接/按域名归集流量的全部数据，只是没有进入访问记录链路。

## 目标（两项都要）

1. **逐条**：每条访问记录携带该连接的上/下行字节数。
2. **聚合**：按域名（天 × 用户 × 节点 × `dest_host`）聚合的流量统计；
   「热门站点」支持按 **流量** 或 **次数** 两种指标排序/展示。

核心设计：访问记录从"连接建立时"改为"连接关闭时"生成，携带该连接最终的
上/下行字节。逐条字节是唯一数据源，按域名聚合在面板入库时顺带完成，
**不新增第二条上报通道**（无新端点、无新批次表、无新序号）。

## 行为变化（接受）

- 访问记录的时间戳从"连接建立"变为"连接关闭"（多数 HTTP 连接为秒级，差异可忽略）。
- 极短连接与长连接均只在关闭时出记录；agent 进程崩溃时未关闭连接的记录与字节丢失
  （与现有 (用户,节点) 流量在崩溃时的丢失语义一致）。
- 配置热更新/停机时连接被批量关闭，其记录通过 Runtime 的跨 tracker 尾巴缓冲
  （`visitTail`）保留，不丢失（见 design.md）。

## 非目标（明确不做）

- 不改动现有 (用户, 节点) 二元组流量统计口径（配额、账单仍用它）。
- 不做实时流量大屏；跟随现有 telemetry 周期（默认 60s）上报。
- 不为流量单独新增 agent 端点/批次去重表——复用 `/api/agent/visits` 与
  `visit_batches` 去重（字节随记录走，重放天然幂等）。

## 需求

1. 内核：连接关闭时生成访问记录，记录携带该连接累计的上/下行字节；
   Runtime 在 Start/Stop 替换 tracker 时不丢失已缓冲记录。
2. Agent 上报 payload（`/api/agent/visits` 的 records）增加 `upload`/`download`
   字段；批次、序号、重试语义完全不变。
3. 面板校验字节非负后入库：`visit_records` 落逐条字节；
   `visit_daily_domains` 入库时累加 `upload`/`download`（沿用同一 UPSERT，
   同 `collection.visits` 开关与 `visit_batches` 去重，重放不得重复累计字节）。
4. `GET /api/visits/top` 支持 `metric=hits|traffic`（默认 hits），响应增加
   `upload`/`download`/`total` 字节字段。
5. 前端：
   - 访问记录列表（访问记录页 / 服务器详情 / 用户详情）增加"流量"列，
     显示格式化字节（复用 `formatBytes`），无数据（0）显示 `—`。
   - 「热门站点」卡片增加 次数/流量 切换；流量模式按上/下行合计排序与展示。
6. 历史数据兼容：存量 `visit_records`/`visit_daily_domains` 字节视为 0，
   查询与 UI 正常展示（不报错、不误导）。
7. 聚合表清理沿用现有 janitor 路径（`retention.visit_days` /
   `retention.visit_aggregate_days`），无需新增清理逻辑。

## 验收标准

- AC1: 内核测试证明连接关闭后才产生记录，记录携带该连接累计字节；
  配置热更新（Start 替换 tracker）时旧连接的关闭记录不丢失。
- AC2: 面板 ingest 测试证明：同 key 二次上报 `visit_daily_domains` 字节累加；
  同 `batch_seq` 重放整批（含字节）不重复累计；`collection.visits=false` 时不入库。
- AC3: `GET /api/visits/top?metric=traffic` 按上/下行合计排序，响应含字节字段；
  默认 `metric=hits` 行为与现状一致。
- AC4: 访问记录列表显示每条流量；热门站点可切换 次数/流量，
  流量模式显示 GB/MB 格式字节数。
- AC5: `make vet` + `make test` 全部通过；前端 `npm run build` 通过。

## 约束

- 遵循 `.trellis/spec/backend/database-guidelines.md`（迁移幂等、批处理删除等）。
- 内核 visits 缓冲上限（`maxVisits`=10000）与 agent 待发队列上限
  （`maxPendingVisits`=10000）维持现状，溢出丢弃计数（对齐现有模式）。
- 上报语义与现有 `flushVisits` 一致：可重试错误冻结批次原样重放，永久拒绝推进序号。
