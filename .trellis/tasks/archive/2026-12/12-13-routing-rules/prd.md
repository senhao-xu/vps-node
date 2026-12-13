# 分流规则模块（出口与节点解耦）

## Goal

把「出口」从节点属性中拆出，成为独立的一等实体「分流规则」（UI 名，路由 `/routing`）。创建节点时不再出现出口模式，节点默认直连；管理员在分流规则页选择入站节点、出站目标并配置有序规则，统一获得原有四种出口（直连/托管节点/自定义线路/WARP）的全部能力——托管与自定义线路由此首次获得规则分流能力，WARP 的规则能力与节点解绑。

产品价值：一个策略可复用到多个节点；节点创建流程大幅简化；规则能力不再局限于 WARP 节点。

## Confirmed Facts（仓库证据）

- 出口模式现状：`web/src/components/node-form/NodeChainExitFields.vue` 分段控件（direct/managed/custom/warp），四种模式互斥存储于 `nodes.chain_node_id` / `chain_custom_node_id`+`chain_custom_entry_key` / `chain_warp_account_id`。
- WARP 规则引擎已存在：`internal/singbox/egress.go` `ParseEgress`/`renderEgress`（预设 allowlist：12 geosite + 6 geoip；≤32 条；匹配器 domains_suffix/rule_sets/geoip/ip_cidr/ip_is_private；exit 仅 direct|warp），存储于 `protocol_settings.egress`，仅 WARP 节点可用。
- 渲染管线：`internal/web/agent_config.go` `buildAgentConfigPayload` 组装 nodes/chains/warps → `singbox.Render`（`internal/singbox/singbox.go`）；route.final=direct；远程 rule_set 挂 `route.rule_set`；IP 匹配器触发 dns 块；`ContractVersion = singbox-render-v3`。
- WARP 隧道在 Agent 侧：每台服务器配置各自渲染 wireguard endpoint（`renderWarpEndpoint`）；账户参数存 `warp_accounts`（`0030_warp_accounts.sql`），绑定关系是 `nodes.chain_warp_account_id` partial unique（1 账户↔1 节点）。
- revision 同步面：`UpdateNodeAndBump` bump 拥有服务器+新旧出口服务器+引用该节点的链上服务器（`internal/repo/mutations.go`）；`chainReferencingServerIDsExec` 为引用查询范式。
- 环检测：`ValidateNodeChain`（`mutations.go`）自环+任意深度遍历，返回 `ErrChainCycle` → 422。
- 失败语义（沿用）：托管/自定义出口不可用 → 不渲染该规则（回落直连）；WARP 暂停/注销 → 命中 WARP 的规则 `action: reject`（fail-close），不回退直连。
- 迁移范式：rebuild nodes 表删列已有先例（0011/0013/0016），配套迁移回归测试（`migration_*_test.go`）。

## Key Decisions（已拍板）

| # | 决策 | 结论 |
|---|------|------|
| D1 | WARP 绑定上移 | 机器级绑定：`warp_accounts.server_id`（创建账户时即指定服务器）；策略出口类型 `warp` 不带参数 =「经所在服务器的 WARP 隧道」，渲染时按绑定节点所在服务器解析；无账户/暂停 → fail-close reject；服务器删除 → 账户释放为未绑定回池。同机多 WARP 账户（节点级差异出口）不做，留作后续扩展 |
| D2 | 旧出口字段 | 一步到位：迁移自动转换存量（见 Requirements R7），rebuild `nodes` 删除 `chain_node_id`/`chain_custom_node_id`/`chain_custom_entry_key`/`chain_warp_account_id` 与 `protocol_settings.egress`，不留双轨 |
| D3 | 策略重叠语义 | 策略有序（position，可拖拽排序），节点允许出现在多个启用策略中；生效规则 = 排序最靠前的启用策略整体生效（其规则首条命中生效，未命中走其默认出口），靠后策略对同一节点不生效；UI 对多策略命中节点标注「按排序以策略 X 为准」 |
| D4 | 匹配粒度 | 按节点匹配，不做用户维度（sing-box `user` 匹配器不暴露） |
| D5 | 命名 | UI「分流规则」，路由 `/routing`，代码/表名用 routing（`routing_rulesets` 等）；避免「规则集」（与 sing-box `route.rule_set` 预设分类术语撞车，本项目规则内 `rule_sets` 字段已占用该含义） |

## Requirements

### R1 数据模型（0033 迁移）
- `routing_rulesets`：id、name、enabled、position（策略排序）、default_exit（JSON：`{type: direct|managed|custom|warp, node_id?, custom_node_id?, entry_key?}`）、rules（JSON 数组 ≤32：`{exit, domains_suffix[], rule_sets[], geoip[], ip_cidr[], ip_is_private}`，exit 枚举同 default_exit）、created_at、updated_at。
- `routing_ruleset_nodes (ruleset_id, node_id)`：唯一 `(node_id, ruleset_id)`；FK 保证删节点/删策略先解绑。
- `warp_accounts` 增 `server_id`（nullable + partial unique，1 服务器↔1 账户）；`nodes` 删 4 个 chain 列（rebuild）。
- 策略出口与规则出口统一 4 种目标枚举；managed/custom 目标带 FK 完整性校验（JSON 内 id 需应用层校验存在性与状态，WARP 不带参数）。

### R2 校验（复用 `internal/singbox/egress.go`）
- 匹配器校验复用 `ParseEgress`（预设 allowlist、域名/CIDR 合法性、非空匹配器、≤32 条），exit 枚举扩为 4 种目标。
- 出口目标存在性与状态校验（managed 目标 active、custom 来源 active、entry_key 64-hex 形状），语义对齐现有 chain 校验（`internal/web/nodes_custom_chain_test.go` 矩阵）。
- 环检测改图：基于「节点 → 所在策略（按 position 取首个启用）→ 出口目标节点」遍历，覆盖规则级与默认出口的 managed 目标，复用 `ErrChainCycle` → 422。

### R3 渲染集成
- `Render` 输入扩展：按服务器收集绑定到本服务器节点的启用策略（每个节点取 position 最靠前者）→ 出口目标去重渲染 outbound（managed 复用 chain outbound 渲染）或 wireguard endpoint（warp：`warp_accounts.server_id` 解析，每服务器至多一个 endpoint）；路由规则 inbound 填该策略全部绑定节点 tag；默认出口 catch-all。
- `ContractVersion` 升 `v4`；失败语义沿用现状（见 Confirmed Facts）。
- revision bump：策略 CRUD/启停/排序变更 bump 所有绑定节点所在服务器 + 出口目标节点所在服务器 + 引用该目标节点的链上服务器。

### R4 API
- `GET/POST/PUT/DELETE /api/routing-rulesets`（+ 排序端点或 PUT position），DTO：name/enabled/position/nodes[]/default_exit/rules[]；校验失败 422 validation；删除被节点绑定的策略返回 409 conflict（先解绑再删，对齐 custom_nodes/warp_accounts 现有惯例）。
- 节点创建/更新 API 移除 `chain_node_id`/`chain_custom_node_id`/`chain_custom_entry_key`/`chain_warp_account_id` 三态字段与 egress↔绑定耦合校验（`egressNeedsWarp`）。
- WARP 账户 API：创建/导入支持 `server_id`（必选）；服务器删除时释放账户绑定；DTO 显示绑定去向。
- `docs/api-contract.md`：新增 Routing Rulesets 章节；节点 DTO/WARP 账户 DTO diff。

### R5 前端
- 新页 `/routing`（`navigation.ts` 资源组）：策略列表（排序拖拽/上下移、启停、绑定节点数）+ 创建/编辑对话框（名称、启用、入站节点多选、默认出口 4 选、规则编辑器）。
- `WarpEgressEditor.vue` 泛化为共享规则编辑器：规则「命中后出口」从 direct/warp 扩为 4 种目标选择器；节点表单与新页复用。
- `NodeFormDialog.vue` 删除出口模式区（`NodeChainExitFields.vue` 移除/退役）；节点详情只读展示「由 XX 策略管理（跳转）/直连」。
- WARP 账户管理：创建/导入表单含服务器下拉；服务器详情页增「WARP 出口」绑定卡片（绑定/解绑/在线注册）；设置页账户池显示绑定去向；无账户服务器的策略给出警告标注。
- 节点列表/详情显示策略归属徽标；多策略命中时标注生效策略。

### R6 WARP 账户 UI 迁移
- 节点表单的 WARP 账户选择与「注册新账户」按钮移除；注册入口移至服务器详情（创建时已绑服务器）。

### R7 存量迁移（0033，已简化）
- **无存量部署**：迁移只做 schema 变更——建策略两张表、`warp_accounts.server_id`、rebuild `nodes` 删 4 个 chain 列；不做旧出口转换，旧出口一律变直连（`settings.egress` 段残留无害，渲染层不再读取）。
- 迁移幂等可重放，配套迁移回归测试（新表存在、列已删、索引重建、子表数据存活、FK check 干净）。

## Acceptance Criteria

- [ ] 创建节点表单无出口模式区块；新建节点默认直连（渲染配置 route.final=direct、无额外规则）。
- [ ] 策略 CRUD 全链路：创建含 4 种出口目标的策略 → 绑定节点 → agent config 含正确 outbounds/endpoints/route.rules/rule_set；`ContractVersion` v4。
- [ ] 节点同时命中多策略时，仅 position 最靠前的启用策略产生路由规则；调整 position/启停后 agent config 相应变化并 bump revision。
- [ ] 环检测：策略出口引用形成环 → 422；删除被策略引用的出口节点 → 409 或阻断（对齐现有语义），解绑后可删。
- [ ] WARP：账户创建即绑定服务器；1 服务器↔1 账户（重复绑定 422/409）；策略 warp 出口在账户暂停/未绑定时渲染 reject（fail-close）。
- [ ] 校验矩阵：未知预设/非法域名/非法 CIDR/空匹配器/超 32 条/目标不存在或非 active → 422。
- [ ] 存量迁移回归：新表存在、`nodes` 无 chain 列、索引重建、子表数据（授权/在线设备）存活、`foreign_key_check` 干净；升级测试通过。
- [ ] 全量验证绿：`go build/vet/gofmt`、全量 `go test`、integration tags、`make build`、web typecheck/lint/build；`docs/api-contract.md` 同步。

## Out of Scope

- 按用户/用户组分流（sing-box `user` 匹配器）。
- 同服务器多 WARP 账户、出口指定账户。
- 跨策略规则交错生效（采用「首个命中策略整体生效」，不做规则级全局扁平排序）。
- DNS 规则分流、sniff 配置暴露。
- 出口健康探测（原 WARP 任务遗留候选，独立任务）。

## Risks / Deferred

- 迁移期间订阅与分享链接不变（节点仍是节点），但出口变化会改变落地——需在 PR 说明升级后出口由策略接管。
- 自定义线路出口的解析仍是 config 构建时无网络 IO（缓存未建则回落直连），策略化后语义不变。
- 策略删除语义定为 409（先解绑再删），对齐 custom_nodes（`SELECT 1 FROM nodes WHERE chain_custom_node_id` → ErrConflict）与 warp_accounts（`ErrWarpAccountBound`）现有惯例，渲染层无悬空引用风险。
