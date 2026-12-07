# Snell v6 多用户 — 执行计划

## 前置

- 活动分支 main（与其他进行中任务同工作区，提交时仅取本任务文件）。
- 阅读顺序：implement.jsonl specs → prd.md → design.md。

## 有序清单

### A. 后端枚举与 DB
1. `internal/db/migrations/0013_nodes_http_protocol.sql`：CHECK 加入 `'snell'`（就地改）。
2. `internal/repo/nodes.go`：`ProtocolSnell = "snell"` 常量；协议相关 switch/map 对齐（grep `"anytls"`）。

### B. 渲染层
3. `internal/singbox/singbox.go`：`ProtocolSnell` 常量、`renderSnell`（含 users/relays、mode 省略规则）、`renderSnellOutbound`、`renderChainOutbound` switch、`Render` 的 inbound 分派点、`DeriveRelayUserkey`。
4. `internal/singbox/outbound.go`：`OutboundSupported("snell")`、`snellProxyOutbound` 转换器、`ProxyToOutbound` 分派。

### C. 校验
5. `internal/web/node_settings.go`：snell settings schema（psk secret / mode plain）+ `validateProtocolSettings` case（12–255、mode enum）。

### D. 订阅
6. `internal/subscription/render.go`：`renderProxy` snell case、general URI、`__SNELL_PROXIES__` 占位符。

### E. 契约与前端
7. `docs/api-contract.md`：协议枚举 + snell settings 形状（最小 diff）。
8. `web/src/api/types.ts`：`Protocol` 联合 + settings 形状。
9. `web/src/utils/labels.ts`：label + dot 颜色。
10. `web/src/components/NodeFormDialog.vue`：协议选项、mode 下拉、psk 密码框（blank=keep）、订阅兼容提示。

### F. 测试
11. 单测：`internal/web`（校验矩阵 + patch 保留）、`internal/singbox`（渲染 + 转换器 + 派生 key）、`internal/subscription`（Clash/URI/占位符/IPv6）。
12. e2e：`internal/e2e/integration_chain_test.go` 风格新增 managed snell 出口 + 自定义 snell 行出口（embedded parse+start）。

## 验证命令（全部必须过）

```bash
go build ./... && go vet ./... && gofmt -l .
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -tags integration,with_quic,with_utls ./...
cd web && npm run typecheck && npm run build && npm run lint
```

注意：工作区有并行任务的未提交改动，`git add` 仅取本任务文件清单（见 design.md 枚举点）。

## 风险文件 / 回滚点

- `internal/db/migrations/0013_nodes_http_protocol.sql`（就地改；回滚 = 还原文件 + 重建开发库）。
- `internal/subscription/render.go`（renderProxy 是所有协议共享路径——改动必须保持既有 case 字节不变，跑 render_test 全量）。
- 嵌入式 e2e 是唯一能暴露 config 级错误的门（Schema.Validate 不够），不得跳过。

## 完成前检查

- [ ] grep `"anytls"` 全仓确认无遗漏枚举点（docs 除外）。
- [ ] PRD 验收标准逐条核对。
- [ ] 派 trellis-check 全量复查。
