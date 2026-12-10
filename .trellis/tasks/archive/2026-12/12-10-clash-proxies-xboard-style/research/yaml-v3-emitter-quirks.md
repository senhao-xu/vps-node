# Research: yaml.v3 emitter behavior behind the Clash subscription format

Date: 2026-12-10 · Library: `gopkg.in/yaml.v3 v3.0.1` (`go.mod:11`, latest tag)

## 1. Where the current output comes from

- `internal/subscription/render.go` `assembleClash` (render.go:642-662): unmarshals the template into `map[string]any`, expands `proxy-groups`, sets `config["proxies"] = proxies` (`[]map[string]any`) and finishes with `yaml.Marshal(config)`.
- `yaml.Marshal` of a Go map sorts keys alphabetically, uses block style and a fixed 4-space indent, so `proxies` renders as one multi-line block per proxy with alphabetized keys:

  ```yaml
  proxies:
      - name: "\U0001F1ED\U0001F1F0 香港01 | 直连"
        password: uuid
        port: 443
        ports: 20000-50000
        server: 42.200.173.250
        skip-cert-verify: true
        sni: www.example.cn
        type: hysteria2
  ```

  (Verified by running `RenderClashFilteredMerged` through a `go test -overlay` dump.)

## 2. Why emoji are escaped as `\U0001F1ED`

- `yaml_emitter_analyze_scalar` (`emitterc.go:1255`) sets `special_characters` when `!is_printable(value, i)` (`emitterc.go:1332`).
- `is_printable` (`yamlprivateh.go:85`) only accepts 1–3 byte UTF-8 sequences (leading bytes up to `0xEF`). Every 4-byte sequence — code points ≥ U+10000: emoji flags 🇭🇰, mathematical letters, CJK ext-B — is treated as non-printable.
- Effect (`emitterc.go:1387-1394`): plain and single-quoted styles are disallowed, `yaml_emitter_select_scalar_style` (`emitterc.go:1004`) falls back to double quotes, and `yaml_emitter_write_double_quoted_scalar` (`emitterc.go:1727`) writes `\U0001F1ED`.
- `(*yaml.Node).Encode` (`yaml.go:259`) marshals to text and parses that text back, so a node produced from an emoji string keeps `Style = DoubleQuotedStyle` afterwards. Leaving that style set forces quotes even after the value becomes printable.
- Private-use characters U+E000–U+F8FF are 3-byte, pass `is_printable`, and are emitted raw in plain, single- and double-quoted styles (verified: `"\uf8ff【亚洲】x"` marshals as the plain scalar `name: <raw>`).

## 3. Flow style details

- A flow **sequence** used as a mapping value is written inline on the key line (`proxies: [{...}, {...}]`): `yaml_emitter_emit_flow_sequence_item` (`emitterc.go:532`) opens with `[`. To get one item per line the sequence must stay block style and only the item mappings get `FlowStyle` — what `RenderProxiesFragment` already does (render.go:377-407).
- A flow mapping is written `{name: a, type: b}` with no padding inside the braces (`yaml_emitter_emit_flow_mapping_key`, `emitterc.go:615`; `yaml_emitter_write_indicator`, `emitterc.go:1517`). Xboard (Symfony Yaml) writes `{ name: a, type: b }`, so padding has to be a text pass.
- No line wrapping: the default `best_width` is `1<<31-1` (`emitterc.go:331-335`), so a flow mapping never breaks across lines. Multi-line strings inside a flow mapping are emitted double-quoted with `\n` escapes.
- Indentation: `Encoder.SetIndent(2)`; `yaml.Marshal` is fixed at 4.

## 4. Reference: the Xboard output the user showed

Screenshot of an Xboard-generated subscription:

```yaml
proxies:
  - { name: '剩余流量：59.99 GB', type: trojan, server: 13.196.200.56, port: 443, password: …, udp: true, sni: www.bing.com, skip-cert-verify: true }
  - { name: 🇭🇰【亚洲】香港01 | 直连, server: 42.200.173.250, port: 20000, ports: 20000-50000, …, type: hysteria2, password: … }
```

Properties: one proxy per line, flow mapping, 2-space indentation, emoji printed literally, strings quoted only when needed. Xboard itself does not keep one key order across protocols; the regularity comes from the one-line layout.

## 5. Consumers and blast radius

- `RenderClashFilteredMerged` has exactly one caller: `internal/web/subscriptions.go:216` (public subscription, `flag=clash-meta`). The handler writes the bytes unchanged with `Content-Type: text/yaml; charset=utf-8`.
- `RenderProxiesFragment` (admin share preview, `internal/web/custom_nodes.go:537`) is pinned by `docs/api-contract.md:649`, `.trellis/spec/backend/error-handling.md:234` and exact-string assertions in `internal/subscription/custom_test.go:151,178`.
- No test asserts the subscription YAML's text layout: `internal/web` tests parse the YAML and assert fields; `{name: …}` strings in fixtures are upstream *input*, not expected output.
- `docs/api-contract.md` "Subscriptions" (lines 826-865) describes payloads and placeholders, not the YAML text layout.
- Concurrency: another session (task `12-10-server-public-ip-refresh`) has uncommitted changes in `internal/web/*`, `internal/agent*`, `internal/janitor/*`, `docs/api-contract.md`, `web/src/*` and was running `go test -race ./internal/web/...` while this was written. Those paths must not be touched, and the package has to keep compiling between edits because that session runs `go test ./...`.

## 6. Prototype

A `go test -overlay` prototype of the design produced the intended output and parsed back to a document equal to the block-style marshal (`fmt.Sprint` comparison of the decoded `proxies`, including names with quotes, backslashes, a literal `\U0001F1ED` text and mixed emoji). Two bugs found while prototyping are recorded in `design.md` → Pitfalls.
