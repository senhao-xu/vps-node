# Implementation Plan

## Constraints

- 工作区同时有另一个会话（任务 `12-10-server-public-ip-refresh`）在跑 `go test`，且 `internal/web/*`、`internal/agent*`、`internal/janitor/*`、`docs/api-contract.md`、`web/src/*` 有它未提交的改动：**这些路径一律不碰**。
- 因为对方随时可能跑 `go test ./...`，`internal/subscription` 在每一步编辑之后都要保持可编译、测试可过。
- 不改 `RenderProxiesFragment` 的输出，不改 `docs/api-contract.md`，不改前端。

## Steps

1. **提取共用的排序函数**（`internal/subscription/render.go`）
   - 新增 `orderedProxyMapping(proxy, preferred) (*yaml.Node, error)`，内容来自 `RenderProxiesFragment` 循环体（`orderedYAMLMapping` + `reality-opts` 置前）。
   - `RenderProxiesFragment` 改为调用它，字段列表沿用现有那份。
   - 验证：`go test -count=1 ./internal/subscription/` 全绿，`custom_test.go` 不改一字。

2. **新增 `internal/subscription/clashdoc.go`**
   - `subscriptionProxyFields`、`marshalClash`、`proxiesFlowSequence`、`eachScalar`、`isAstral`、`maskAstralRunes`、`spaceFlowItems`，按 `design.md` 实现。
   - 只有掩码那段的「为什么」需要注释（`yaml.v3` emitter 把 4 字节 UTF-8 当作不可打印），其余靠命名自解释。

3. **新增 `internal/subscription/clashdoc_test.go`**
   - `TestRenderClashProxiesAreSingleFlowLines`：hysteria2 / vless / shadowsocks / anytls / socks / http + 一个自定义链接来源 + 一个上游 Clash 来源；断言 `proxies:` 后恰好 N 行、每行匹配 `^  - \{ .+ \}$`、hysteria2 与 trojan 行的完整文本、`dns:` 下一层 2 空格缩进。
   - `TestRenderClashEmitsAstralRunesLiterally`：节点名含 🇭🇰，断言 `proxies` 行与 `proxy-groups` 列表原样包含 emoji、不含 `\U0001F1ED`；名称含字面量 `\U0001F1ED` 时解析后原值不变。
   - `TestMarshalClashMatchesBlockMarshal`：表驱动，输入含引号 / 反斜杠 / emoji / 字面量 `\U0001F1ED` / 私用区字符 U+F8FF / emoji 键 / 多行字符串 / 嵌套 map+list / 形似数字的字符串；断言 `yaml.Unmarshal(marshalClash(...))` 与 `yaml.Unmarshal(yaml.Marshal(同一份 config 且 proxies 为块状))` `reflect.DeepEqual`。
   - `TestMarshalClashEmptyAndSparseProxies`：空列表 → `proxies: []\n`；`[{}]` → `  - {}\n`。
   - 每个测试先在未接入 `marshalClash` 的代码上确认编译/断言方式可行，再进入下一步。

4. **接入 `assembleClash`**（`internal/subscription/render.go`）
   - 删除 `config["proxies"] = proxies`，改为 `return marshalClash(config, proxies)`。
   - 既有 `render_test.go` / `render_snell_test.go` / `custom_test.go` 全部不改。

5. **Spec 同步**（`.trellis/spec/backend/`，只改与本任务相关的条目）
   - 在 `error-handling.md` 的「Custom node share & content echo」场景旁补充：公开订阅 `proxies` 段的排版契约、`subscriptionProxyFields` 顺序、`yaml.v3` 对 ≥ U+10000 字符的转义行为与掩码方案、`RenderProxiesFragment` 与订阅排版有意不同。
   - 若 `index.md` 的指南描述需要体现该条目则同步。

## Validation

```bash
go build ./... && go vet ./... && gofmt -l .
go test -count=1 ./internal/subscription/
go test -count=1 ./internal/web/
go test -count=1 ./...
go test -race -count=1 ./internal/subscription/ ./internal/web/
```

- 本任务不涉及前端与构建标签：`cd web && npm …`、`-tags integration,with_quic,with_utls`、`embed_ui`、`make build` 由主会话在收尾时按 `quality-guidelines.md` 的清单补跑。
- 若全量测试出现失败，先判断是否来自另一会话未提交的改动（它的路径），不要去修那些文件。

## Rollback points

- 每一步结束时包都可编译且测试通过；步骤 1、2、3 各自独立可保留。
- 全量回滚：`git checkout -- internal/subscription/render.go` 并删除 `clashdoc.go`、`clashdoc_test.go`。
