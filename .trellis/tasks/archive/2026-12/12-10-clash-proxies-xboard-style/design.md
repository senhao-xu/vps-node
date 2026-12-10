# Design: 订阅 Clash Meta proxies 段单行流式输出

## Boundary

只替换 `assembleClash` 的最后一步（`yaml.Marshal(config)`）。模板校验、分组展开、代理构建、重名处理全部不动；`marshalClash` 的输入就是今天交给 `yaml.Marshal` 的同一份 `config` + `proxies`。

事实依据见 `research/yaml-v3-emitter-quirks.md`。

## Pipeline

```
assembleClash
  └─ marshalClash(config, proxies)                         internal/subscription/clashdoc.go
       1. config["proxies"] = nil                          // 占位：让 "proxies" 落在排序后的正确位置
       2. var root yaml.Node; root.Encode(config)          // 顶层/嵌套键顺序与 yaml.Marshal 一致
       3. seq := proxiesFlowSequence(proxies)              // 块状序列 + 流式映射条目
       4. 把 root 里 "proxies" 键的值节点替换为 seq
       5. masks := maskAstralRunes(&root)                  // 原 rune -> 私用区占位符
       6. yaml.NewEncoder(buf) + SetIndent(2) 编码 &root
       7. doc := spaceFlowItems(text, len(proxies))        // `  - {…}` -> `  - { … }`
       8. 逐个把占位符换回原 rune
```

## Components

### `marshalClash(config map[string]any, proxies []map[string]any) ([]byte, error)`

新文件 `internal/subscription/clashdoc.go`（包内小写单词命名，见 `.trellis/spec/backend/directory-structure.md`）。

- 步骤 1 用 `nil` 占位，代理不会被编码两遍；随后必须找到 `proxies` 键并替换，找不到即返回错误（内部不变量，不能静默丢掉代理）。
- 步骤 6 使用 `(*yaml.Encoder).Encode` 与 `Close`，两者的错误原样返回，和现在 `yaml.Marshal` 的错误处理一致。

### 字段顺序 `subscriptionProxyFields`

```
name, type, server, port,
uuid, cipher, alterId, password, psk, username,
udp,
network, flow, encryption,
tls, sni, servername, skip-cert-verify, client-fingerprint, reality-opts,
obfs, obfs-password, ports
```

未列出的键由 `orderedYAMLMapping` 按字典序追加。这个顺序与 `RenderProxiesFragment` 的既有顺序（`render.go:381`，由 `docs/api-contract.md:649` 与 spec 固定）不同，属于有意的：订阅按「身份 → 端点 → 凭据 → 传输 / TLS → 其它」阅读，分享片段保持原样。

### `proxiesFlowSequence(proxies []map[string]any) (*yaml.Node, error)`

返回 `Kind: SequenceNode`（不带 `FlowStyle`，否则整串会被写在 `proxies:` 同一行，见 research §3），每个条目是 `orderedProxyMapping` 产出的 `FlowStyle` 映射。

### `orderedProxyMapping(proxy map[string]any, preferred []string) (*yaml.Node, error)`

从 `RenderProxiesFragment` 的循环体（`render.go:380-399`）提取：`orderedYAMLMapping(proxy, preferred)` + `reality-opts` 内 `public-key`、`short-id` 置前。`RenderProxiesFragment` 改为调用它并沿用原来的字段列表，输出必须逐字节不变（现有 `custom_test.go:151,178` 的断言就是回归测试）。

### `maskAstralRunes(root *yaml.Node) map[rune]rune`

```go
used := map[rune]bool{}                 // 第一遍：文档里所有标量出现过的 rune
eachScalar(root, func(n *yaml.Node) { for _, r := range n.Value { used[r] = true } })

masks := map[rune]rune{}                // 原 rune -> 占位符
next := rune(0xF8FF)
eachScalar(root, func(n *yaml.Node) {
    if n.Kind != yaml.ScalarNode || !utf8.ValidString(n.Value) || !strings.ContainsFunc(n.Value, isAstral) { return }
    n.Value = strings.Map(func(r rune) rune {
        if !isAstral(r) { return r }
        if _, ok := masks[r]; !ok {
            for used[next] { next-- }   // 跳过文档里已在使用的私用区字符
            masks[r], used[next] = next, true
        }
        return masks[r]
    }, n.Value)
    n.Style = 0                         // 见 Pitfalls #2
})
```

- `isAstral(r)`：`r >= 0x10000`。
- `eachScalar` 递归遍历 `MappingNode` / `SequenceNode` / `DocumentNode` 的 `Content`，其余节点交给回调。
- 还原：`for original, placeholder := range masks { doc = strings.ReplaceAll(doc, string(placeholder), string(original)) }`。

### `spaceFlowItems(doc string, count int) string`

按行切分，找到唯一的一行 `proxies:\n`，其后 `count` 行逐行处理：仅当行匹配前缀 `  - {` 且后缀 `}\n` 时改写为 `  - { <inner> }\n`；`inner` 为空时写成 `  - {}\n`。不匹配的行原样保留。`count == 0` 直接返回。

## Correctness argument

- `yaml.v3` 仍是唯一的 emitter，文档结构永远合法；排版只经过三处受控改动：缩进、占位符替换、`proxies` 行的空格。
- 占位符替换发生在**值**层面：占位符只取文档中任何标量都未使用的私用区字符，所以还原是纯逆操作。值里的字面量文本 `\U0001F1ED` 不含 ≥ U+10000 字符，不会被触碰；需要引号时 emitter 会把它的反斜杠转义成 `\\U0001F1ED`。
- 被改写的标量 `Style` 归零是安全的：`encoder.node`（`encode.go:432`）会重新解析标签，普通标量会改变类型时强制双引号。
- 空格处理只作用于顶层 `proxies:` 之后的 N 行，且这 N 行由 emitter 保证每行恰是一个流式映射（`best_width` 无上限，research §3）。

## Pitfalls（原型阶段实际踩到）

1. **映射方向**：`masks` 以原 rune 为键、占位符为值。还原时遍历得到的是 `(original, placeholder)`，必须替换 `placeholder -> original`；写反会把 emoji 换成私用区字符。
2. **必须把被改写节点的 `Style` 归零**：`Node.Encode` 是「编码再解析」，emoji 字符串解析回来时带 `DoubleQuotedStyle`；不归零则输出 `"🇭🇰 …"` 而不是 Xboard 那样的裸文本。
3. **代理序列保持块状**，只给条目映射加 `FlowStyle`。
4. **不能对输出文本做 `\U000XXXXX` 正则替换**：纯文本 / 单引号标量里可能有同名的字面量文本，无法仅凭文本区分标量边界。
5. 占位符分配前要先扫一遍全文使用的 rune，不能边扫边分配。

## Alternatives rejected

- 正则改写输出里的 `\U000XXXXX`：见 Pitfalls #4。
- 手写流式序列化器：要为上游订阅带来的任意值重新实现 `yaml.v3` 依赖上下文的引号规则（流式纯文本、simple key），风险更高。
- 升级 / 替换 `yaml.v3`：v3.0.1 已是最新 tag，且依赖变更超出本任务范围。

## Compatibility / rollback

- 输出仍是合法 YAML，解析结果与改动前完全一致，客户端无感知。
- 可见的文本变化：缩进 4 → 2、`proxies` 一行一节点、emoji 原样。仓库内没有任何代码依赖这些排版。
- 无持久化数据、无迁移；回滚 = revert 提交。
