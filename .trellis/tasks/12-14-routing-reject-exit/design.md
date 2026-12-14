# 设计：分流规则新增拦截出口

## 1. 方案与边界

在现有「分流规则」的**规则级出口**里新增一种目标 `reject`（UI 文案「拦截」），命中后渲染为 sing-box 路由规则 `action: reject`，节点直接拒绝连接。

不改的部分：

- Agent（只解析加载面板渲染的配置）、内嵌 sing-box 版本、契约版本 `singbox-render-v4`。
- 数据库 schema（无迁移，见 D1）。
- 匹配器集合、默认出口枚举、优先级语义（沿用「自上而下首条命中」）。
- 不开启流量嗅探（sniff）。

## 2. 数据模型与存储

### 2.1 存储形式

`routing_rulesets.rules` 的 JSON 数组里，拦截规则与现有规则同构，只是 `exit` 变为 `{"type":"reject"}`，不带任何目标字段：

```json
{ "exit": { "type": "reject" }, "domains_suffix": ["ads.example.com"], "rule_sets": [], "geoip": [], "ip_cidr": [], "ip_is_private": false }
```

`default_exit` 不接受该类型（见 §3.2）。DTO 仍是 `json.RawMessage` 原样回显，无形状变化。

### 2.2 投影表（决策 D1）

`routing_ruleset_exits` 是 `default_exit` + `rules[].exit` 的关系投影，用途是 FK 删除保护、relay 注入、revision bump 面和环检测（`internal/db/migrations/0033_routing_rules.sql:29-45`）。拦截出口不引用任何节点或自定义线路，所有读取该表的查询都按 `node_id` / `custom_node_id` 过滤（`internal/repo/routing.go:343,377,410,446,494`、`internal/repo/custom_nodes.go:297,480`、`internal/repo/mutations.go:474,556,633,654`），因此**不为拦截出口写投影行**：

- 好处：不需要迁移，不改 `CHECK (exit_type IN (...))`，升级零 schema 风险。
- 代价：投影表不再"每个规则槽位一行"，`rule_index` 会出现空洞。更新路径本来就是先 `DELETE ... WHERE ruleset_id = ?` 再整体重写（`internal/repo/routing.go:180`），不会留下悬空行。
- 备选（未采用）：新增 `0034` 迁移按 `0033:51-94` 的范式重建表，把 `'reject'` 加进 CHECK。收益是数据库层枚举完整，代价是一次表重建和迁移回归测试。

## 3. 领域类型与校验

### 3.1 `internal/singbox/routing.go`

- 新增常量 `ExitReject ExitType = "reject"`（`:17-22`）。
- `ParseExitTarget`（`:101-126`）：把 `ExitReject` 并入 `case ExitDirect, ExitWarp`，即不得携带 `node_id` / `custom_node_id` / `entry_key`；未知类型的错误文案改为 `exit type must be "direct", "managed", "custom", "warp" or "reject"`。
- `ParseRuleSetRules`（`:145-176`）复用 `ParseExitTarget`，无需改动；匹配器校验、≤32 条、至少一个匹配器等约束对拦截规则同样生效。
- `validateRuleSetExitTarget`（`internal/web/routing.go:260-282`）无需改动：拦截不引用实体。

### 3.2 默认出口禁止拦截

限制放在保存路径 `buildRuleSetPayload`（`internal/web/routing.go:189-202`）：`ParseExitTarget` 之后、`validateRuleSetExitTarget` 之前，

```go
if defaultExit.Type == singbox.ExitReject {
    return nil, errValidation(`default_exit must not be "reject"`)
}
```

渲染期防御（D7）：`Render` 的默认出口 catch-all 条件从 `rs.DefaultExit.Type == ExitDirect` 扩为同时跳过 `ExitReject`。保存路径已禁止该状态，只有手工改库或未来放宽校验才会出现；此时按直连处理而不是把整台节点变成黑洞。

## 4. 渲染

`internal/singbox/singbox.go` `resolve`（`:265-288`）新增分支：

```go
case ExitReject:
    rule["action"] = "reject"
```

- 只写 `action`，不写 `outbound`；规则仍带 `inbound`（该策略绑定的本服务器节点 tag）和匹配器。
- 顺序：规则循环（`:317-341`）不变，拦截规则与同策略其他规则保持管理员配置的相对顺序。
- `exits` 不会收到拦截目标：`addTarget` 对非 `managed` / `custom` / `warp` 直接返回（`internal/web/agent_config.go:276-284`）；`Render` 的 outbound 循环（`:229-251`）无需改动。
- DNS：`ruleNeedsDNS`（`routing.go:281-283`）不变；拦截规则用 IP 类匹配器时照旧输出 `dns` 块。
- `reject` 的 `method` 使用 sing-box 默认值（TCP 回 RST、UDP 回 ICMP 端口不可达），不向管理员暴露。

渲染结果示例：

```json
{ "inbound": ["vless-3"], "domain_suffix": ["ads.example.com"], "action": "reject" }
```

## 5. 数据流

```
管理员保存 → POST/PUT /api/routing-rulesets
  → buildRuleSetPayload：ParseExitTarget / ParseRuleSetRules（严格解码）+ 默认出口限制 + 目标存在性
  → repo 事务：routing_rulesets JSON 列 + routing_ruleset_nodes + 投影行（拦截跳过）+ 环检测 + bump 绑定服务器
  → GET /api/agent/config：routingConfig 重新解析存储 JSON → RuleSetRender
  → singbox.Render：拦截规则 → {"action":"reject"}
  → Agent：kernel.Start 加载（失败则保留上一份配置）
```

revision bump：拦截规则不贡献出口节点，只 bump 绑定节点所在服务器（`bumpRuleSetServersExec`，`internal/repo/routing.go:349-369`）。

## 6. API 契约（`docs/api-contract.md`）

- `:587` 概述：规则级出口在四种目标之外新增 `reject`；默认出口仍为四种；说明命中即拒绝、不产生 outbound。
- `:606`：补上拦截出口与默认出口的限制，并顺带修正过期描述（现写"`default_exit` supports `direct` and `warp` only"，代码实际支持四种）；补充 `default_exit` 为 `reject` 返回 `422 validation`。
- 列表示例（`:593-604`）加一条拦截规则。
- 其余端点语义不变。

## 7. 前端

- `web/src/api/types.ts:413-418`：`RoutingExit` 联合新增 `| { type: 'reject' }`。
- `web/src/components/routing/RuleEditor.vue`：
  - `ExitKind`（`:53`）加 `'reject'`；`exitKindItems`（`:121-126`）加 `{ value: 'reject', label: '拦截' }`。
  - 默认出口的 `SegmentedControl`（`:271-276`）改用不含拦截的列表（如 `defaultExitKindItems`），因为默认出口不接受拦截。
  - `setExitKind`（`:59-63`）的兜底分支 `rule.exit = { type: kind }` 已覆盖 `reject`；`setDefaultExitKind`（`:66-71`）保持四种。
  - `exitLabel`（`:241-248`）返回「拦截」。
  - 规则出口为拦截时，在出口选择器下方显示提示：「命中后直接拒绝连接；需排在会命中同一流量的规则之前才会生效。」
- `web/src/pages/RoutingPage.vue`：`exitSummary`（`:74-91`）加 `case 'reject': return '拦截'`；`validate`（`:176-202`）无需新增分支（拦截没有目标字段），但类型收窄要保持穷尽。
- 编辑回显（`openEdit` / `toRawExit`）与 CSV 草稿逻辑不受影响。

## 8. 兼容性与回滚

- 旧 Agent：无需升级。`action: reject` 已在 v4 契约内使用（WARP fail-close），内嵌运行时已验证接受（`internal/kernel/singbox/wireguard_integration_test.go:61-89`）。
- 旧数据：不含 `reject`，解析与渲染行为不变；无迁移，升级前后 schema 相同。
- 回滚：移除代码即可，但**若库里已有拦截规则，回滚后的面板在渲染时会因未知出口类型报错**（`routingConfig` 返回错误 → Agent 保留上一份配置）。回滚前需确认没有拦截规则，或临时保留枚举解析。

## 9. 关键决策

| # | 决策 | 结论 |
|---|------|------|
| D1 | 投影表 | 拦截出口不写 `routing_ruleset_exits` 行，无迁移 |
| D2 | 命名 | JSON `reject`（对齐 sing-box 动作），UI 文案「拦截」；不叫 `block`（本版本 sing-box 没有 block 出站） |
| D3 | 优先级 | 沿用「自上而下首条命中」；拦截规则排在会命中同一流量的规则之后则不生效，属预期行为，前端提示 |
| D4 | 默认出口 | 禁止 `reject`，保存返回 `422 validation` |
| D5 | 嗅探 | 不开启 sniff；域名拦截只在客户端把域名交给节点时生效 |
| D6 | 匹配器 | 沿用现有五种，不新增 |
| D7 | 渲染期防御 | 默认出口若为 `reject`（非法存量），按直连处理并跳过 catch-all |

## 10. 风险

- **顺序误配**：拦截规则放在宽泛规则（如「国内网站」预设）之后会静默不生效。缓解：前端提示 + 验收时用真实规则顺序验证。
- **域名匹配依赖客户端**：未开 sniff，客户端本地解析后只发 IP 的连接拦不到，只能用 IP 段或 geoip 拦。
- **覆盖范围**：未绑定任何分流规则的节点无法被拦截（方案 A 的固有边界）；拦截对节点上所有用户生效。
- **回滚后存量规则**：见 §8。

## 11. 验证策略

- `internal/singbox/routing_test.go`：解析矩阵（`reject` 合法；带目标字段非法）、渲染断言（`action: reject`、无 `outbound`、顺序保持、默认出口防御）。
- `internal/repo/routing_test.go`：含拦截规则的策略不写投影行、不 bump 出口服务器、删除保护不受影响。
- `internal/web/routing_http_test.go`：生命周期（保存 → agent config 含 reject 规则 → revision bump）；`default_exit` 为 `reject` 返回 422；`{"type":"reject","node_id":1}` 返回 422。
- 前端：`npm run typecheck && npm run lint && npm run build`；`web/tests/regressions.test.mjs` 可加一条拦截出口选择回归。
- 集成：`make test-integration`（内嵌 sing-box 接受含拦截规则的渲染配置）。
