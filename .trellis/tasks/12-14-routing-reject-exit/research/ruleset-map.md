# 分流规则（routing rulesets）端到端现状

来源：2026-12-14 对 `/root/vps-node` 的只读调研（主会话 + explore 子代理）。所有锚点为当日代码状态。

## 1. 存储

迁移目录 `internal/db/migrations/`，当前 head 为 `0033_routing_rules.sql`，下一个可用编号 `0034_`。

`0033_routing_rules.sql:7-45`：

```sql
CREATE TABLE routing_rulesets (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT    NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    position     INTEGER NOT NULL DEFAULT 0,
    default_exit TEXT    NOT NULL DEFAULT '{"type":"direct"}',
    rules        TEXT    NOT NULL DEFAULT '[]',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
-- routing_ruleset_nodes (ruleset_id, node_id) 多对多，无 UNIQUE(node_id)
-- routing_ruleset_exits：default_exit + rules[].exit 的关系投影
--   rule_index = -1 为默认出口，0..n-1 为规则槽位
--   exit_type TEXT NOT NULL CHECK (exit_type IN ('direct','managed','custom','warp'))
```

投影表的用途：FK 删除保护、relay 注入、revision bump 面、环检测，避免 JSON 路径查询。

Repo 层 `internal/repo/routing.go`：

- `RuleSet`（`:14-23`）：`DefaultExit` / `Rules` 以规范化 JSON 字符串存储。
- `writeRuleSetChildrenExec`（`:289-319`）：同一事务内写绑定行和投影行。
- `insertRuleSetExitExec`（`:321-337`）：`switch exit.Type`，`managed` 写 `node_id`，`custom` 写 `custom_node_id`，`direct` / `warp` 写空目标，**其他类型返回 `ErrInvalidRuleSetPayload`**。
- 环检测 `validateRuleSetCycleExec`（`:474-559`）：只有 `managed` 边构成图。
- bump：`CreateRuleSetAndBump` / `UpdateRuleSetAndBump` / `DeleteRuleSetAndBump` / `ReorderRuleSetsAndBump`（`:133-267`），bump 面 = 绑定节点 ∪ 出口目标节点所在服务器。

JSON 严格度：管理 API 入参用 `web.decodeJSON`（宽松，`internal/web/respond.go:81-94`）；存储值 → 领域类型用 `singbox.decodeStrict`（`DisallowUnknownFields` + 拒绝尾随内容，`internal/singbox/routing.go:81-96`）。

## 2. 领域类型与校验

`internal/singbox/routing.go`：

- `ExitType`（`:15-22`）：`direct | managed | custom | warp`。
- `ExitTarget`（`:26-31`）：`type` + `node_id?` / `custom_node_id?` / `entry_key?`。
- `RuleSetRule`（`:36-43`）：`exit` + `domains_suffix` / `rule_sets` / `geoip` / `ip_cidr` / `ip_is_private`。
- `maxRuleSetRules = 32`（`:46`）。
- 预设白名单：`geositePresets` 12 项（openai/netflix/youtube/telegram/google/microsoft/apple/github/spotify/tiktok/twitter/cn，`:53-66`），`geoIPPresets` 6 项（cn/us/jp/hk/tw/sg，`:69-76`），URL 指向 MetaCubeX/meta-rules-dat 的 `.srs`。
- `ParseExitTarget`（`:101-126`）：严格解码；`direct` / `warp` 不得带目标字段；`managed` 需 `node_id >= 1`；`custom` 需 `custom_node_id >= 1` 且 `entry_key` 为 64 位小写十六进制；其他类型报错。
- `ParseRuleSetRules`（`:145-176`）：必须是数组、≤32、每条严格解码、出口再校验、至少一个匹配器。
- `validateRuleMatchers`（`:181-240`）：`domains_suffix` ≤256 且域名形状合法；`ip_cidr` ≤256 且 `netip.ParsePrefix`（裸 IP 被拒）；`rule_sets` / `geoip` ≤32 且必须在白名单；`ip_is_private` 必须是布尔。
- `ruleNeedsDNS`（`:281-283`）：仅 `geoip` / `ip_cidr` / `ip_is_private` 需要 DNS。

Web 层 `internal/web/routing.go`：

- `buildRuleSetPayload`（`:179-254`）：name 1–128 字符；`default_exit` 必填且为对象；`rules` 必须为数组；`node_ids` ≤200、元素 ≥1、节点必须存在。
- `validateRuleSetExitTarget`（`:260-282`）：`managed` 目标必须存在且 active；`custom` 来源必须存在且 active。
- `mapRuleSetErr`（`:284-292`）：`ErrChainCycle` / `ErrInvalidRuleSetPayload` → `422 validation`。
- 错误信封 `internal/web/respond.go:18-72`：`{"error":{"code","message"}}`，code 集合见 `.trellis/spec/backend/error-handling.md:15`。

## 3. HTTP API

`internal/web/web.go:256-261`（均在 `registerAdminRoutes` 下，`h.requireAdmin`）：

```
GET    /api/routing-rulesets
POST   /api/routing-rulesets
PUT    /api/routing-rulesets/order      # 必须注册在 {id} 之前
GET    /api/routing-rulesets/{id}
PUT    /api/routing-rulesets/{id}
DELETE /api/routing-rulesets/{id}
```

处理器 `internal/web/routing.go`：`handleRuleSetList:43`、`handleRuleSetGet:56`、`handleRuleSetCreate:78`、`handleRuleSetUpdate:102`、`handleRuleSetDelete:130`、`handleRuleSetReorder:145`。

DTO：响应 `routingRuleSetDTO`（`:17-27`，`default_exit` / `rules` 为 `json.RawMessage` 原样回显）；请求 `saveRuleSetRequest`（`:70-76`，`enabled` 与 `node_ids` 为指针以区分缺省）。

## 4. 绑定与生效

`internal/web/agent_config.go` `routingConfig`（`:203-360`）：

1. `ListRuleSetsWithNodes` 按 `position, id` 排序；解析每个启用策略（`:217-242`）。
2. 每个 active 节点取**第一个**包含它的启用策略，把 inbound tag 归到该策略（`:244-261`）。
3. `addTarget`（`:276-322`）解析出口：`warp` 只置 `needsWarp`；非 `managed` / `custom` 直接返回；`managed` / `custom` 解析失败则跳过其规则（流量落到下一条 / 默认 / 直连）。
4. 组装 `singbox.RuleSetRender{RulesetID, InboundTags, DefaultExit, Rules}`（`:344-353`）。
5. 始终注入 relay 伪用户（`:356`）。

展示侧同样语义：`internal/web/nodes.go` `populateRoutingRefs`（`:40-63`）。

## 5. 渲染与下发

`singbox.Render`（`internal/singbox/singbox.go:214-376`）唯一生产调用点 `internal/web/agent_config.go:156`。

- outbounds：固定 `{"type":"direct","tag":"direct"}` + 去重后的 managed / custom 出口；非 managed / custom 目标进入 `exits` 会报错（`:229-251`）。
- `resolve`（`:265-288`）：`direct` → `outbound: direct`；`warp` 可用 → endpoint tag，不可用 → `action: reject`（fail-close）；`managed` / `custom` 未解析 → `ok=false` 跳过；其他 → `ok=false`。
- 规则循环（`:317-341`）：按策略顺序、策略内规则顺序输出；默认出口为 `direct` 时不输出 catch-all。
- `route = {"final":"direct"}`；引用远程规则集时输出 `rule_set` + `experimental.cache_file`；`dnsNeeded` 时输出 `dns` + `default_domain_resolver`。

下发链路：

1. 面板 `GET /api/agent/config`（`internal/web/web.go:202`，`h.requireAgent`）→ `handleAgentConfig`（`agent_config.go:18-60`）：`?version=` 等于当前 revision 时返回 `{"status":"current"}`；否则返回 `renderer_version`（`singbox-render-v4`）+ `config.singbox` + `users`。
2. Agent `agentclient.Client.Config`（`internal/agentclient/client.go:291-301`）→ `agentruntime/loop.go` `syncPass`（`:468-552`）→ `kernel.Start`。
3. 内核 `internal/kernel/singbox/runtime.go`：`buildInstance`（`:106-123`）用 `singJSON.UnmarshalExtendedContext[option.Options]` 解析后 `box.New`；失败则恢复上一份配置；`Validate`（`:292-300`）仅解析。

无协议版本协商：`revision` 是唯一配置变更信号；`renderer_version` 只被 Agent 记录日志。

## 6. 前端

- `web/src/api/routing.ts`：6 个端点函数。
- `web/src/api/types.ts:413-457`：`RoutingExit` 判别联合（`direct | warp | managed | custom`）、`RoutingRule`、`RoutingRuleSet`、`CreateRoutingRuleSetInput`。
- `web/src/components/routing/RuleEditor.vue`：`ExitKind`（`:53`）、`exitKindItems`（`:121-126`）、`setExitKind` / `setDefaultExitKind`（`:59-71`）、`exitLabel`（`:241-248`）、CSV 草稿处理（`:193-229`）。
- `web/src/pages/RoutingPage.vue`：`exitSummary`（`:74-91`）、`validate`（`:176-202`）、`effectiveRulesetID`（`:94-100`）。
- 路由 `web/src/router/index.ts:59-61`，导航 `web/src/router/navigation.ts:41-43`。

## 7. 测试

- `internal/singbox/routing_test.go`：解析矩阵、规则顺序与 DNS、WARP fail-close。
- `internal/repo/routing_test.go`：bump、环检测、引用保护。
- `internal/web/routing_http_test.go`：HTTP 生命周期、agent config 渲染断言。
- `internal/db/migration_routing_rules_test.go`：`applyMigrationsThrough(N-1)` → `Migrate` → 断言。
- `internal/e2e/integration_chain_test.go` 等（`//go:build integration`）：内嵌 sing-box `Validate` 渲染配置。
- `internal/kernel/singbox/wireguard_integration_test.go:61-89`：证明内嵌运行时接受 `{"action":"reject"}`。
- `web/tests/regressions.test.mjs:1303-1334`：RuleEditor CSV 回归。

## 8. 文档与规范

- `docs/api-contract.md:585-626`：Routing Rulesets 章节；`:606` 关于 `default_exit` 只支持 direct / warp 的描述已过期（代码支持四种）。
- `.trellis/spec/backend/`：`database-guidelines.md`（迁移与表重建）、`error-handling.md`（错误信封与校验矩阵）、`quality-guidelines.md`（校验命令、契约优先、内嵌 sing-box 升级）、`directory-structure.md`（新表追加 `NNNN_name.sql`；影响运行时配置的变更必须走 `internal/repo/mutations.go`；新 Agent 载荷先改契约文档；`:28` 的 `singbox-render-v2` 已过期）。
- `.trellis/spec/frontend/type-safety.md`：后端载荷类型只在 `web/src/api/types.ts` 维护，与契约文档同步。
- 归档任务 `.trellis/tasks/archive/2026-12/12-13-routing-rules/`：`prd.md`（D1–D5、Out of Scope）、`design.md`、`implement.md`。

## 9. 迁移机制

`internal/db/migrations.go`：

- `//go:embed migrations/*.sql`，按文件名字典序（零填充编号）逐个应用；`schema_migrations` 记录版本。
- `applyMigration`（`:79-155`）：专用连接关闭 FK → 事务内整文件执行 → `PRAGMA foreign_key_check` → 写版本行。
- 改 CHECK 约束必须重建表（create-copy-drop-rename + 重建索引 + 修 `sqlite_sequence`），`0033:51-94` 是仓库内范式；`database-guidelines.md:71-77` 是书面规则。
- 新增列用 `ALTER TABLE ... ADD COLUMN`；新表直接 `CREATE TABLE` + `CREATE INDEX`。
