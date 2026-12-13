# 分流规则模块 — 实施计划

## 批次 1：后端闭环（迁移 → 渲染 → API）✅ 已完成

实现纪要（本会话）：
- 0033 迁移按 prd R7 简化落地（无存量转换）；新增 `routing_ruleset_exits` 投影表（design.md 未含，实施时补进：出口目标的关系投影，FK 完整性/反向查询白拿，写路径同事务从 JSON 重建）。
- `internal/singbox/routing.go`（ExitTarget/RuleSetRule/解析校验）+ Render v4（`Render(appKey, nodes, exits, warp, rulesets)`；warp 出口 tag `warp-<serverID>`；出口 outbound tag `exit-managed-<nodeID>` / `exit-custom-<sourceID>-<key>`）；egress.go 删除。
- repo：routing.go（CRUD+绑定+环检测+bump 面）、warp.go（server 级绑定）、custom_nodes.go（引用换表）、mutations.go（节点变更 bump 引用规则集服务器；删除保护改查 exits 表）、DeleteServerCascade 释放 WARP 账户+清 exits 引用。
- web：agent_config.go routingConfig（生效策略=首个启用 position 命中；**关键修复：grouped 为空仍需注入 relay 用户**）、routing.go CRUD、warp_accounts.go server 绑定、nodes.go 去 chain、node_settings.go 去 egress 注入、web.go 路由、dto.go 加 routing_ruleset（populateRoutingRefs）。
- 测试：db/repo/web 全量适配 + routing 新测试（migration_routing_rules_test、repo/routing_test、web/routing_http_test）+ e2e 改 ruleset 驱动。

## 批次 1：后端闭环（迁移 → 渲染 → API）

1. 迁移 `0033_routing_rules.sql`（简化：无存量转换）
   - [ ] 建 `routing_rulesets` + `routing_ruleset_nodes`；`warp_accounts.server_id` + partial unique
   - [ ] rebuild `nodes` 删 4 个 chain 列，重建 `idx_nodes_server`/`idx_nodes_port_active`，修复 `sqlite_sequence`
   - [ ] 迁移回归测试（0032 后种子 → 断言新表/删列/索引/子表存活/FK check/幂等）
2. Repo 层
   - [ ] `internal/repo/routing.go`：CRUD + 绑定 + 事务内环检测 + bump 面（对齐 `mutations.go` 范式）
   - [ ] `internal/repo/warp.go`：server 级绑定/释放/按服务器解析；nodes.go 列清单与扫描全量更新（spec §9 清单纪律）
   - [ ] `mutations.go`：移除 chain 三态与 `chain_warp_account_id` 相关逻辑、`ValidateNodeChain` 改图
3. 渲染层
   - [ ] `internal/singbox/routing.go`：出口目标校验/归一化（吸收 egress.go，exit 扩 4 种）；策略→规则渲染
   - [ ] `singbox.go` Render v4：rulesetExits 输入、endpoint `warp-<serverID>`、共享 rule_set 去重、dns 触发
   - [ ] `agent_config.go`：生效策略解析 + 出口去重组装（复用 chainExits/warpExits 构建逻辑）
4. Web 层
   - [ ] `internal/web/routing.go`：CRUD + 校验矩阵（422）+ 409 语义；`respond.go` 错误映射
   - [ ] 节点 API 删 chain 字段与 `egressNeedsWarp`；WARP 账户 API 加 `server_id`；server 删除释放账户
   - [ ] 测试：策略 CRUD/校验矩阵/环 422/渲染断言/fail-close/revision bump 面；`web.go` 注册路由

验证：`go build ./... && go vet ./... && gofmt -l .`、全量 `go test ./...`、`go test -tags integration,with_quic,with_utls,with_wireguard,with_gvisor ./...`

## 批次 2：前端 + 契约 ✅ 已完成

实现纪要（本会话）：
- `api/routing.ts` + types（RoutingRuleSet/RoutingRule/RoutingExit，Node 删 chain 加 routing_ruleset，WarpAccount server_id）。
- `pages/RoutingPage.vue`（列表/排序/启停/删除 + 表单：名称/入站多选/RuleEditor）+ `components/routing/RuleEditor.vue`（WarpEgressEditor 泛化：出口 4 选、entriesBySource 多来源线路缓存）。
- NodeFormDialog 精简（出口模式区/状态/加载器/chainPayload 全删）；NodeChainExitFields/WarpEgressEditor 删除；节点列表/详情/服务器详情显示 routing_ruleset。
- WarpAccountsSection：创建/注册表单加服务器必选下拉，列表显示绑定服务器 + 释放按钮，删除保护文案更新；warp.ts register 加 server_id。
- 路由 `/routing` + 导航「分流规则」（资源组，Split 图标）；api-contract.md：Nodes/WARP/Custom Nodes 章节 diff + 新增 Routing Rulesets 章节 + renderer v4。
- 回归沙箱：3 个旧 egress/chain 测试删除或改写（RuleEditor CSV 草稿、stale detail），44/44 绿。

## 批次 2：前端 + 契约

1. API 层 `web/src/api/routing.ts` + types（镜像 DTO）
2. `RoutingPage.vue`：列表（排序/启停/绑定数/生效提示）+ `RoutingRuleSetDialog.vue`（名称/启用/入站多选/默认出口/规则编辑器）
3. `WarpEgressEditor.vue` 泛化为共享 `RuleEditor`（出口 4 选），新旧页复用
4. `NodeFormDialog.vue` 移除出口模式区与相关状态（chainMode/egressPolicy/账户加载）；`NodeChainExitFields.vue` 退役；节点详情只读策略归属 + 跳转
5. 服务器详情「WARP 出口」卡片（绑定/解绑/注册）；设置页账户池显示绑定去向；策略页无账户警告
6. `navigation.ts` + `router/index.ts` 加 `/routing`
7. `docs/api-contract.md`：Routing Rulesets 章节 + 节点/账户 DTO breaking diff

验证：`npm run typecheck && npm run lint && npm run build`（web/）、`make build`

## 风险文件与回滚点

- `internal/repo/nodes.go` 列清单（nodeSelect/nodeSelectWithServer/insert/scan/chain 查询）——漏一处即运行期 SQL 错，改完全局 grep `chain_node_id|chain_warp_account_id` 应仅剩迁移与测试
- `internal/singbox/singbox.go` Render 签名变更波及全部调用点（singbox_test 30+ 处字面量 `Render(appKey, nodes, chains, warps)` 需同步）
- 迁移不可逆：批次 1 合并前跑升级回归 + `make build`
- 前端 NodeFormDialog 是回归沙箱直跑文件（tests/regressions.test.mjs），删除状态后需跑该测试

## task.py start 前检查

- [ ] prd.md / design.md / implement.md 就绪且收敛
- [ ] implement.jsonl / check.jsonl 若走子代理分发需补真实条目；内联工作流经 trellis-before-dev 加载上下文
