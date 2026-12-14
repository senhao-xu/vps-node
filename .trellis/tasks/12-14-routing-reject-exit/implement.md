# 实施计划：分流规则新增拦截出口

按批次推进，每批完成后跑对应测试；任何一批失败先修本批，不跨批堆积改动。

## 批次 1：领域类型与渲染（`internal/singbox`）

- [ ] `routing.go`：新增 `ExitReject ExitType = "reject"`；`ParseExitTarget` 把 `ExitReject` 并入无目标字段的分支；更新未知类型错误文案。
- [ ] `singbox.go`：`resolve` 新增 `case ExitReject: rule["action"] = "reject"`；默认出口 catch-all 同时跳过 `ExitReject`（D7）。
- [ ] `routing_test.go`：解析矩阵补 `reject`（合法 / 带 `node_id` / 带 `custom_node_id` / 带 `entry_key` / 未知类型）；渲染断言（拦截规则 `action == "reject"` 且无 `outbound` 键；与同策略规则的相对顺序；默认出口为 `reject` 时不输出 catch-all）。
- [ ] 验证：`go build ./... && go vet ./... && gofmt -l . && go test -count=1 ./internal/singbox/...`

## 批次 2：存储写入与 API 校验（`internal/repo`、`internal/web`）

- [ ] `internal/repo/routing.go` `insertRuleSetExitExec`：`case "reject": return nil`，注释说明拦截不引用实体、不写投影行（D1）。
- [ ] `internal/web/routing.go` `buildRuleSetPayload`：`default_exit` 解析后拒绝 `reject`，返回 `422 validation`（D4）。
- [ ] `internal/repo/routing_test.go`：含拦截规则的策略创建 / 更新后投影表无对应 `rule_index` 行；只 bump 绑定服务器；拦截不参与环检测与引用保护。
- [ ] `internal/web/routing_http_test.go`：创建含拦截规则的策略 → `GET /api/agent/config` 的 `route.rules` 含 `action: "reject"`、无多余 outbound、revision 递增；`default_exit: {"type":"reject"}` → 422；规则出口 `{"type":"reject","node_id":1}` → 422；详情 / 列表回显保留 `{"type":"reject"}`。
- [ ] 验证：`go test -count=1 ./internal/repo/... ./internal/web/... ./internal/db/...`

## 批次 3：前端（`web/src`）

- [ ] `api/types.ts`：`RoutingExit` 联合新增 `| { type: 'reject' }`。
- [ ] `components/routing/RuleEditor.vue`：`ExitKind` 与 `exitKindItems` 加 `reject`（「拦截」）；默认出口改用不含拦截的列表；`exitLabel` 返回「拦截」；拦截规则的出口选择器下方加顺序语义提示。
- [ ] `pages/RoutingPage.vue`：`exitSummary` 加 `case 'reject'`。
- [ ] `web/tests/regressions.test.mjs`：加一条"规则出口切换为拦截后 `exit` 为 `{type:'reject'}`、默认出口列表不含拦截"的回归（沿用现有 harness）。
- [ ] 验证：`cd web && npm run typecheck && npm run lint && npm run build && npm test`

## 批次 4：契约文档与全量验证

- [ ] `docs/api-contract.md`：更新 Routing Rulesets 概述（`:587`）、匹配器与 `default_exit` 段落（`:606`，顺带修正过期描述）、列表示例加一条拦截规则。
- [ ] 全量验证（`.trellis/spec/backend/quality-guidelines.md`）：

```bash
go build ./... && go vet ./... && gofmt -l .
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -tags integration,with_quic,with_utls ./...
go build -tags with_quic,with_utls ./...
go build -tags embed_ui ./...
cd web && npm run typecheck && npm run build && npm run lint
make build
```

- [ ] 手工核对：面板上创建"拦截规则排在宽泛规则之后"的策略，确认前端提示可见、渲染顺序与配置一致。

## 风险文件与回滚点

| 批次 | 关键文件 | 回滚 |
|------|----------|------|
| 1 | `internal/singbox/routing.go`、`internal/singbox/singbox.go` | 纯代码，回退提交即可；此时库里尚无拦截规则 |
| 2 | `internal/repo/routing.go`、`internal/web/routing.go` | 同上；注意若已写入拦截规则，回退后渲染会报错（见 `design.md` §8） |
| 3 | `web/src/api/types.ts`、`RuleEditor.vue`、`RoutingPage.vue` | 纯前端，独立回退 |
| 4 | `docs/api-contract.md` | 文档，随代码一起回退 |

## `task.py start` 之前的检查

- [ ] `prd.md` / `design.md` / `implement.md` 已评审。
- [ ] `implement.jsonl` / `check.jsonl` 各至少一条真实条目。
- [ ] 确认工作区没有与本任务无关的未提交改动。
