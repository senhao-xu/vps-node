# 新增 Snell 协议支持（v6 多用户）

## Goal

面板新增第七种节点协议 `snell`：**仅 Snell v6、sing-box 多用户模式**。管理端配置 → 嵌入式 sing-box inbound/outbound 渲染 → 订阅输出 → 前端表单，复用现有协议接入范式。

## 背景与决策（已确认）

- **版本/认证模式（用户决策）**：仅 v6 + 多用户。理由：多用户才有按用户流量统计（面板计费核心）；v6 是唯一能让 mihomo 新内核 + sing-box 客户端都发送 userkey 的版本（v5 多用户仅 sing-box 客户端可用；单 psk 全兼容但无法按用户归属）。
- **无生产数据（用户确认）**：DB 部分直接改既有迁移中的 CHECK，不新增 widening 迁移。
- sing-box v1.14.8 原生支持 snell v6（inbound version 5/6、outbound 4/6），内核无需升级。

## 已确认事实（源码证据）

- sing-box snell v6 inbound：`psk`（必填，12–255 字节）+ `users[]: {name, userkey}`；`mode: default|unshaped|unsafe-raw`（默认 default）；多用户认证按客户端 `userkey`(ClientID) 查表；`metadata.User = users[].name`（name 为空则不写 → tracker 归属要求 name 必填）。
- sing-box snell outbound：`version: 4|6`、`psk` + 可选 `userkey`（多用户服务端必带）；v6 `mode` 须与服务端一致；userkey ≤255 字节；重复 userkey 启动报错。
- 订阅端兼容：mihomo `userkey` **仅 v6**；Surge 客户端无 userkey 配置项 → 无法使用多用户节点（表单需提示兼容面）；sing-box 系客户端全支持。
- 客户端 userkey 上限 255 字节 → user UUID（36 字符）与派生 relay key（32 hex）均安全。
- `snell://` URI 无官方标准（Potatso 惯例 `snell://psk@host:port?version=…&obfs=…#name`，无 userkey 惯例）。

## Requirements

1. 协议字符串 `snell` 进入全部协议枚举点（repo 常量、web 校验 switch、渲染 switch、订阅、前端类型/表单）。
2. DB：就地修改 `internal/db/migrations/0013_nodes_http_protocol.sql` 的 `nodes.protocol` CHECK，加入 `'snell'`（不新增迁移；开发库需重建）。
3. 节点设置（settings allowlist）：
   - secret：`psk`（必填，12–255 字节，AES-GCM 加密存储，DTO 永不回显）
   - plain：`mode`（可选，enum `default|unshaped|unsafe-raw`，缺省 `default`）
   - 无 TLS/obfs 字段（v6 无混淆）
4. sing-box inbound 渲染（多用户恒开）：`version: 6` + `psk` + `users[]`（每个合格用户 `{name: "u-<id>", userkey: <user UUID>}`；每个 relay 入口 `{name: "relay-<sid>", userkey: DeriveRelayUserkey(appKey, exitNodeID, sid)}`）；`mode` 非 default 时输出。
5. chain-exit outbound 渲染（snell 作为被链出的出口）：`{type: snell, version: 6, server, server_port, psk: <出口 psk>, userkey: DeriveRelayUserkey(...), mode: <出口 mode>}`；无 TLS。
6. 自定义节点行转换：`OutboundSupported` 加入 `"snell"`；Clash `{type: snell}` → sing-box outbound（psk/version/userkey/mode/reuse + v4 的 obfs-opts 映射）。
7. 订阅输出：
   - Clash：`{type: snell, server, port, psk, version: 6, userkey: <user UUID>, mode, udp: true}`
   - 通用 URI：`snell://<psk>@<host>:<port>?version=6&mode=<mode>&userkey=<user UUID>#<name>`（`userkey` 参数为本面板扩展，非标准）
   - 模板占位符 `__SNELL_PROXIES__`
   - IPv6 双条目走既有 `expandIPv6` 自动生效
8. 前端：协议选项、`mode` 下拉、psk secret 输入（blank=keep 语义）、订阅兼容提示（mihomo 需较新内核；Surge/Stash 不可用）。
9. `docs/api-contract.md` 协议枚举补充 `snell`（最小 diff）。

## Acceptance Criteria

- [ ] 全部协议枚举点含 `snell`；`go build ./...`、`go vet ./...`、`gofmt -l .` 通过。
- [ ] 创建/更新 snell 节点：psk 缺失、<12 字节、>255 字节、mode 非法 → `422 validation`；未知设置键 → `422`；psk 存 `secret_enc` 且不出现在任何通用 DTO/日志（JSON-sweep 测试通过）。
- [ ] 渲染的 inbound 含 `version:6`、`psk`、每用户 `{name:"u-<id>", userkey:UUID}`；embedded sing-box 能 parse + start（e2e runtime 断言）。
- [ ] snell 作为 chain exit：入口配置含 `chain-<id>` outbound（psk + userkey + mode），e2e embedded runtime parse + start 通过；relay userkey 确定且互不重复。
- [ ] 自定义 Clash 行 `{type: snell}` 可作为外部 chain exit（`chain_supported=true`），转换后的 outbound 被 embedded sing-box 接受。
- [ ] 订阅：Clash 输出含 `psk/version/userkey/mode/udp`；URI 含 `version=6&userkey=…`；`__SNELL_PROXIES__` 正确展开；IPv6 `-v6` 条目正确；既有 6 协议输出字节不变。
- [ ] 前端表单可创建/编辑 snell 节点（mode/psk），typecheck + build + lint 通过。
- [ ] 单测 + race + `integration,with_quic,with_utls` e2e 全绿。

## Out of Scope

- Snell v5 / v4 / v1–v3（含 v5 QUIC proxy——sing-box 不实现）。
- mihomo 特有外层伪装（shadow-tls/restls/jls）。
- `snell://` 分享链接解析（ParseShareURI 不加 snell 分支——链接格式无标准）。
- Surge 兼容模式（单 psk）与其他版本扩展。
