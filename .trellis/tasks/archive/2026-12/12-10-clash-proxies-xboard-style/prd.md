# PRD: 订阅 Clash Meta 的 proxies 段对齐 Xboard 单行样式

## Goal

公开订阅 `flag=clash-meta` 返回的 YAML 里，`proxies` 段改成「一个节点一行」的流式写法，对齐 Xboard 订阅的观感：字段顺序固定、emoji（国旗等）原样显示、缩进与 Xboard 一致，方便人工查看和比对。

## Background

以下为已从代码与依赖库确认的事实，锚点见 `research/yaml-v3-emitter-quirks.md`。

- 订阅 YAML 由 `subscription.RenderClashFilteredMerged` → `assembleClash`（`internal/subscription/render.go`）产出，最后一步是 `yaml.Marshal(config)`（`gopkg.in/yaml.v3 v3.0.1`）。
- 现状：`proxies` 是块状输出（每个字段一行）、键按字母序、4 空格缩进；`yaml.v3` 的 emitter 把 ≥ U+10000 的字符判为不可打印，节点名里的 emoji 被输出成 `"\U0001F1ED\U0001F1F0 香港01 | 直连"`。
- 管理端「自定义节点 → 分享」的 Clash 片段（`RenderProxiesFragment`）已经是一行一节点，其格式写进了 `docs/api-contract.md:649` 与 `.trellis/spec/backend/error-handling.md:234`。
- 仓库里没有测试断言订阅 YAML 的文本排版；`internal/web` 的订阅测试都是解析 YAML 后断言字段。
- 需求方已于 2026-12-10 确认按「现状 / 改后」示例实施。

## Requirements

### R1 一行一节点

- `proxies:` 下每个代理单独占一行，形如 `  - { … }`；嵌套的 `reality-opts`、`ws-opts`、`alpn` 等留在同一行。

### R2 固定字段顺序

- 已知字段按此顺序输出，缺失的跳过：`name`, `type`, `server`, `port`, `uuid`, `cipher`, `alterId`, `password`, `psk`, `username`, `udp`, `network`, `flow`, `encryption`, `tls`, `sni`, `servername`, `skip-cert-verify`, `client-fingerprint`, `reality-opts`, `obfs`, `obfs-password`, `ports`。
- 其余字段（上游订阅带来的任意字段）按字典序排在上列字段之后。
- `reality-opts` 内部 `public-key`、`short-id` 在前，其余字典序。

### R3 emoji 原样输出

- 订阅 YAML 中不再出现因 ≥ U+10000 字符产生的 `\U000XXXXX` 转义，包括 `proxy-groups` 里引用的节点名。
- 值里本来就是字面量文本 `\U0001F1ED` 的字符串保持原值，不被改写。

### R4 与 Xboard 一致的排版

- 每行写作 `  - { name: …, type: … }`（花括号内侧各一个空格）。
- 整份文档缩进由 4 空格改为 2 空格。

### R5 内容不变

- 改动只影响文本排版：解析后的文档与改动前完全等价（字段、值、节点顺序、分组展开、规则）。
- 节点列表为空时仍输出 `proxies: []`。
- 响应头与 `Content-Type` 不变。

### R6 管理端分享片段不变

- `RenderProxiesFragment`（`GET /api/custom-nodes/{id}/share` 的 `clash` 字段）输出逐字节不变；允许为复用而做不改变行为的内部重构。

## Acceptance Criteria

- [ ] AC1（R1/R4）渲染包含 hysteria2 / vless / shadowsocks / anytls / socks / http 节点与自定义节点来源的订阅，`proxies:` 之后恰好是 N 行（N = 代理数），每行匹配 `^  - \{ .+ \}$`，下一行即下一个顶层键。
- [ ] AC2（R2）hysteria2 节点行与 trojan 节点行的字段顺序与 R2 一致（测试断言整行文本），未知字段排在已知字段之后。
- [ ] AC3（R3）节点名含 🇭🇰 时，`proxies` 行与 `proxy-groups` 列表中原样出现该 emoji，输出中不存在对应的 `\U0001F1ED` 转义；名称含字面量文本 `\U0001F1ED` 时解析后原值不变。
- [ ] AC4（R5）对包含引号、反斜杠、emoji、字面量 `\U0001F1ED`、私用区字符、多行字符串、嵌套 map/list 的输入，新输出经 `yaml.Unmarshal` 得到的文档与旧的块式输出（同一份数据交给 `yaml.Marshal`）深度相等。
- [ ] AC5（R5）没有可渲染节点时输出 `proxies: []`。
- [ ] AC6（R4）`dns:` 下一层的键以 2 个空格缩进（如 `  enable: true`）。
- [ ] AC7（R6）`internal/subscription/custom_test.go` 中 `RenderProxiesFragment` 的既有断言不改一字即可通过。
- [ ] AC8 `internal/subscription` 与 `internal/web` 测试通过；`go build ./... && go vet ./... && gofmt -l .` 无输出。

## Out of Scope

- Xboard 订阅里的流量 / 到期 / 官网信息伪节点（`剩余流量：…`、`套餐到期：…` 等）。
- `proxy-groups` 与其它顶层段的排版（仍为块状、键仍按 `yaml.v3` 排序，不恢复模板里的书写顺序）。
- `RenderProxiesFragment` 的排版与字段顺序，以及 `docs/api-contract.md` 的示例。
- `flag=general`（Base64 分享链接）订阅。
- 给各协议补默认字段（如统一加 `udp: true`）。
