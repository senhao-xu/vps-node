# 分流规则模块 — 技术设计

## 架构与边界

```text
Panel
├─ internal/web/routing.go          # /api/routing-rulesets CRUD + 排序 + 校验（新）
├─ internal/web/warp_accounts.go    # 账户绑定从 node 级改 server 级（改）
├─ internal/repo/routing.go         # 策略 CRUD + 绑定表 + bump 面（新）
├─ internal/repo/warp.go            # server_id 绑定/释放（改）
├─ internal/repo/mutations.go       # 删 chain 列相关逻辑、环检测改图（改）
├─ internal/singbox/routing.go      # 策略渲染：规则+默认出口 → route rules（新，吸收 egress.go）
├─ internal/singbox/singbox.go      # Render 签名 v4、endpoint/outbound 复用（改）
├─ internal/web/agent_config.go     # 策略→出口解析组装（改）
└─ web/src/pages/RoutingPage.vue    # 分流规则页（新）
```

不变量：Agent 零改动——渲染产物仍是标准 sing-box JSON（inbounds/outbounds/endpoints/route/rule_set），revision 驱动同步；Panel 是唯一真相源。

## 数据模型

```sql
-- 0033_routing_rules.sql
CREATE TABLE routing_rulesets (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  position INTEGER NOT NULL DEFAULT 0,
  default_exit TEXT NOT NULL,        -- JSON: {"type":"direct|managed|custom|warp","node_id":?,"custom_node_id":?,"entry_key":"?"}
  rules TEXT NOT NULL DEFAULT '[]',  -- JSON 数组 ≤32，元素同 egress.go + exit 目标
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE routing_ruleset_nodes (
  ruleset_id INTEGER NOT NULL REFERENCES routing_rulesets(id) ON DELETE CASCADE,
  node_id INTEGER NOT NULL REFERENCES nodes(id),
  UNIQUE(ruleset_id, node_id)
);
-- warp_accounts: ADD server_id INTEGER REFERENCES servers(id); partial unique(server_id)
-- nodes: rebuild 删 chain_node_id / chain_custom_node_id / chain_custom_entry_key / chain_warp_account_id
```

注意：
- ruleset_nodes 不加 `UNIQUE(node_id)`——D3 允许节点出现在多个策略，生效序由 position 决定；`ON DELETE CASCADE` 仅兜底 FK 层，应用层删除策略/节点前强制先解绑（409 conflict，对齐 custom_nodes/warp_accounts 惯例）。
- default_exit/rules 中 managed/custom 目标 id 无 DB 级 FK（JSON 列），存在性/状态校验在应用层（写路径校验 + 渲染时二次防御），对齐 custom chain 现状。
- exit 目标 JSON 形态与 `Egress.Normalize` 风格一致：`{"type":"managed","node_id":3}` / `{"type":"custom","custom_node_id":1,"entry_key":"<64hex>"}` / `{"type":"warp"}` / `{"type":"direct"}`。

## 生效语义（D3）

```text
resolveEffectiveRuleset(node) = min(position) where enabled AND node ∈ ruleset_nodes
```

- 命中策略整体生效：其 rules 首条命中决定出口，未命中走 default_exit。
- 未命中任何策略 → 直连（route.final=direct 天然覆盖，不渲染任何规则）。
- position 取整型，UI 拖拽/上下移提交全量顺序；并发写以最后提交为准（管理面板单管理员场景可接受）。

## 渲染管线（v4）

`Render(appKey, nodes, rulesetExits, warps)` —— chains 由策略推导：

1. `agent_config.go`：对服务器 active 节点解析生效策略 → 去重出口目标：
   - managed/custom 目标 → 复用现 `chainExits` 的 outbound 构建（含缓存读取、失败跳过=回落直连），tag 由 `chain-<entryNodeID>` 改为 `chain-<rulesetID>`（同策略多节点共享一条 outbound）。
   - warp 目标 → 按 `warp_accounts.server_id == 本服务器` 解析账户，每服务器至多一个 endpoint（tag `warp-<serverID>`）；无账户/暂停 → 不渲染 endpoint 且规则 fail-close reject（对齐现语义）。
2. 路由规则：每个生效策略按顺序渲染 `{inbound: [该策略绑定且在本服务器的节点 tag], ...matchers, outbound: <目标 tag|"direct">}`；规则级 exit 为 direct 时写 `outbound: "direct"`。
3. 默认出口 catch-all：`{inbound: [...], outbound: <default 目标>}`；warp 且不可用 → `action: reject`。
4. IP 匹配器 → dns 块 + `default_domain_resolver`（沿用）；远程 rule_set 定义共享去重（沿用 `seenRuleSets`）。
5. `ContractVersion = "singbox-render-v4"`。

出口目标不可用的判定保持与现状一致：managed 目标非 active → 该节点回落直连（无规则）；custom 线路解析失败 → 回落直连；只有 warp 是 fail-close。

## 环检测

图边：节点 n → effectiveRuleset(n) → 每个 managed 出口目标节点 m（规则级 + 默认出口）。遍历时沿 m 的生效策略继续走，depth 上限同现有实现；自环/环路 → `ErrChainCycle` → 422 validation。custom/warp 目标不产生边（无环风险）。校验在策略写路径（repo 事务内）执行，防止并发改绑绕过。

## revision bump 面

策略写操作（create/update/delete/排序/启停/绑定变更）需 bump：
- 所有绑定节点所在服务器；
- 所有 managed 出口目标节点所在服务器；
- 引用这些目标节点的链上节点所在服务器（`chainReferencingServerIDsExec` 同款查询，改为按目标节点集合查询）。
WARP 账户绑定变更 bump 其 server；账户暂停/恢复 bump（沿用 `UpdateWarpAccountAndBump` 思路）。

## 兼容与迁移（已简化：无存量部署）

1. 0033 单迁移：建新表（routing_rulesets / routing_ruleset_nodes）→ warp_accounts 加 server_id + partial unique → rebuild nodes 删 4 个 chain 列。**不做旧出口转换**：无生产部署，旧出口一律直连；节点 `protocol_settings.egress` 残留无害（渲染层不再读取）。
2. 迁移运行器在迁移事务前对本连接 `PRAGMA foreign_keys=OFF`（`migrations.go:98`），DROP TABLE nodes 不触发子表级联；事务末尾 `foreign_key_check` 兜底悬空引用。子表（user_nodes/online_devices/group_nodes）无需备份重建，与 0016 同法。
3. nodes 重建后恢复索引 `idx_nodes_server` / `idx_nodes_port_active`，并按 0016 惯例修复 `sqlite_sequence`。
4. 迁移测试：0032 后种子数据（含子表行）→ Migrate → 断言新表、列删除、索引、子表存活、FK check 干净、幂等重放。
5. API 兼容：节点请求体中的 chain 字段直接移除（不做兼容别名），与 D2 一步到位一致；`docs/api-contract.md` 标注 breaking。

## 权衡记录

- **rules 存 JSON 列** vs 逐行规则表：体量 ≤32、整存整取、校验整体化 → JSON；代价是无法对单条规则建索引/统计（无此需求）。
- **首个命中策略整体生效** vs 全局规则扁平排序：前者语义可预测、默认出口归属清晰；后者实现直观但跨策略 default 语义模糊（PRD Out of Scope 已排除）。
- **warp 出口不带账户参数**：换取无跨机并发互踢；代价是同机无法按节点区分 WARP 账户（PRD 已声明取舍）。
- **回滚**：迁移不可逆（列删除）；上线前全量备份提示（部署文档既有惯例），渲染层 v4 与 v3 无共存需求。
