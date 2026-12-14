# 分流规则新增拦截出口

## Goal

让管理员能在现有「分流规则」（`/routing`）里把指定网站或网段拦截掉：新增一种规则出口「拦截」，命中后节点直接拒绝连接，不允许访问。

产品价值：只改面板配置即可对绑定节点生效，不需要登录机器、不需要升级内核或 Agent；复用现有分流规则的有序规则、节点绑定和生效语义。

## Background（已核实的仓库事实）

- 分流规则现状：每条规则 = 匹配条件 + 命中后出口；出口四种 `direct | managed | custom | warp`（`internal/singbox/routing.go:17-22`）；规则 ≤32 条，匹配器 `domains_suffix / rule_sets / geoip / ip_cidr / ip_is_private` 为 OR 关系，首条命中生效（`internal/singbox/routing.go:36-46`、`internal/singbox/singbox.go:317-341`）。
- 节点生效策略 = 排序最靠前的启用策略（`internal/web/agent_config.go:244-261`）；未绑定任何策略的节点保持直连（`route.final=direct`）。
- 内嵌 sing-box v1.14.8（`go.mod:7`），路由规则原生支持 `action: reject`（模块缓存 `option/rule_action.go:18,262-265`，`method: default|drop|reply`），没有 `block` 出站类型。渲染层已有先例：WARP 出口不可用时 fail-close 即 `action: reject`（`internal/singbox/singbox.go:276,283`）。
- 配置由面板渲染（唯一生产调用点 `internal/web/agent_config.go:156`），Agent 只解析并加载（`internal/kernel/singbox/runtime.go:106-123`）；契约版本 `singbox-render-v4`（`internal/singbox/singbox.go:16`）。
- 出口投影表 `routing_ruleset_exits` 带 `CHECK (exit_type IN ('direct', 'managed', 'custom', 'warp'))`（`internal/db/migrations/0033_routing_rules.sql:29-45`）；写入处对未知类型返回 `ErrInvalidRuleSetPayload`（`internal/repo/routing.go:321-337`）。
- 出口解析：`addTarget` 只为 `managed` / `custom` 解析 outbound，其余类型直接返回（`internal/web/agent_config.go:276-284`）；环检测只有 `managed` 边（`internal/repo/routing.go:474-559`）。
- 前端：API 类型集中在 `web/src/api/types.ts:413-457`，编辑器 `web/src/components/routing/RuleEditor.vue`（出口文案「直连 / WARP / 托管节点 / 自定义线路」，`:121-126`；默认出口与规则出口共用同一组选项，`:271-276`、`:388-393`），页面 `web/src/pages/RoutingPage.vue`（`:74-91` 摘要、`:176-202` 校验）。
- 全仓库未开启流量嗅探（无 `sniff`）；域名匹配只在客户端把域名交给节点时命中（`docs/api-contract.md:1186`）。
- 命名约定（归档任务 `12-13-routing-rules` 的 D5）：UI 用「分流规则」，避免「规则集」（与 sing-box `route.rule_set` 预设术语撞车）。

## Key Decisions

| # | 决策 | 结论 |
|---|------|------|
| K1 | 范围 | 方案 A：在分流规则里新增规则级出口「拦截」；不做独立的全局 / 服务器级拦截列表 |
| K2 | 优先级 | 沿用「自上而下首条命中」，不为拦截规则特殊排序；排在会命中同一流量的规则之后则不生效，属预期行为，前端须提示 |
| K3 | 默认出口 | 不允许选「拦截」，保存返回 `422 validation` |
| K4 | 匹配条件 | 沿用现有五种，不新增匹配器 |
| K5 | 嗅探 | 不开启 sniff；域名拦截只在客户端把域名交给节点时生效 |
| K6 | 命名 | JSON 字段 `reject`（对齐 sing-box 动作），UI 文案「拦截」 |

## Requirements

- R1 规则级出口新增「拦截」：保存、读取、渲染全链路支持；渲染为 sing-box 路由规则 `action: reject`，不生成任何 outbound、不生成 endpoint。
- R2 拦截不是出口目标：不进入 `exits` 列表，不参与环检测、节点 / 自定义线路引用保护和出口节点的 revision bump 集合；不在 `routing_ruleset_exits` 投影表写行。
- R3 默认出口不允许为「拦截」：保存时返回 `422 validation`；规则级出口不受此限制。
- R4 优先级：沿用现有「自上而下首条命中」语义，不为拦截规则做特殊排序。
- R5 匹配条件：沿用现有五种，不新增匹配器；现有匹配器校验、≤32 条、至少一个匹配器等约束对拦截规则同样生效。
- R6 前端：规则出口选择器新增「拦截」，默认出口选择器不出现「拦截」；`web/src/api/types.ts` 的 `RoutingExit` 联合扩展；编辑、摘要逻辑同步；拦截规则的出口选择器下方提示顺序语义。
- R7 `docs/api-contract.md` 的 Routing Rulesets 章节同步（含修正 `:606` 关于 `default_exit` 的过期描述）。
- R8 测试：解析矩阵、渲染断言、repo 写入、HTTP 生命周期；前端类型检查、lint、构建。
- R9 不改 Agent、不升级 sing-box、不升级契约版本（`singbox-render-v4` 保持不变）；无数据库迁移。

## Acceptance Criteria

- [ ] AC1（R1/R2/R4）创建含拦截规则的分流规则并绑定节点后，`GET /api/agent/config` 渲染出的 `route.rules` 含 `action: "reject"` 规则且匹配条件正确，拦截规则与同策略其他规则保持管理员配置的相对顺序；配置中没有因此多出 outbound；绑定节点所在服务器 revision 递增。
- [ ] AC2（R1）内嵌 sing-box 接受含拦截规则的渲染配置（集成测试通过）。
- [ ] AC3（R2）含拦截规则的策略保存 / 更新后，`routing_ruleset_exits` 没有对应规则槽位的行，也没有悬空行；只 bump 绑定节点所在服务器。
- [ ] AC4（R3/R5）非法输入返回 `422 validation`：空匹配器、未知字段、未知预设、非法域名 / CIDR、超 32 条、默认出口为拦截、拦截出口携带目标字段。
- [ ] AC5（R6）前端可创建、编辑、查看拦截规则；默认出口选择器不含「拦截」；拦截规则处有顺序语义提示；`npm run typecheck && npm run lint && npm run build` 通过。
- [ ] AC6（R7/R8）Go 全量测试通过，`docs/api-contract.md` 同步。
- [ ] AC7（R9）既有分流规则行为不变：无 schema 迁移；已存在的策略渲染结果一致；旧 Agent 无需升级。

## Out of Scope

- 独立的全局 / 服务器级拦截列表（方案 B）。
- 默认出口为拦截（白名单模式）。
- 按用户或用户组拦截。
- 精确域名、域名关键字、域名正则、端口等新匹配器。
- 流量嗅探（sniff）配置暴露。
- 拦截命中日志、计数或审计。
- 向管理员暴露 reject 的 `method`（`drop` / `reply`）或 `no_drop`。
- 客户端订阅侧的拦截规则。

## Risks

- 拦截规则排在宽泛规则（如「国内网站」预设）之后会静默不生效（K2 的预期行为，靠前端提示缓解）。
- 未开启 sniff，客户端本地解析后只发 IP 的连接拦不到，只能用 IP 段或 geoip 拦（K5）。
- 未绑定任何分流规则的节点无法被拦截（方案 A 的固有边界）。
- 拦截在节点侧生效，对该节点所有用户生效。
- 回滚：若库里已有拦截规则，回滚后的面板渲染会因未知出口类型报错，Agent 保留上一份配置。
