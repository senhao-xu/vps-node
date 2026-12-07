# Snell v6 多用户 — 技术设计

## 边界

- 协议字符串 `snell`；渲染目标 sing-box v1.14.8（已嵌入，不升级内核）。
- 复用 singbox-render-v2 管道：`Render(appKey, nodes, chains...)` → inbound + `chain-<entryNodeID>` outbound + route rule；`route.final` 保持 `direct`。
- 凭据模型 A：per-user `userkey = user.UUID`；relay user `relay-<entryServerID>` + 派生 key。`name` 恒填（tracker 以 `metadata.User = users[].name` 归属，`internal/kernel/singbox/tracker.go:130`）。

## 数据与契约

### settings schema（allowlist）

| 字段 | 类型 | plain/secret | 约束 |
|---|---|---|---|
| `psk` | string | **secret**（`secret_enc`） | 必填，12–255 字节（v6 要求） |
| `mode` | string | plain | 可选，`default\|unshaped\|unsafe-raw`，缺省 `default` |

校验矩阵（`internal/web/node_settings.go` `validateProtocolSettings` 新增 case）：

| 条件 | 结果 |
|---|---|
| psk 缺失/空 | `422 validation` |
| psk <12 或 >255 字节 | `422 validation` |
| mode 非法枚举值 | `422 validation` |
| 未知设置键 | `422 validation`（现有 allowlist 框架） |
| 修改 protocol 至 snell | settings 从空校验，丢弃旧协议 secrets（现有语义） |

### 渲染契约

inbound（`internal/singbox/singbox.go` 新增 `renderSnell`）：

```json
{
  "type": "snell", "tag": "snell-<nodeID>", "listen": "::", "listen_port": <port>,
  "version": 6,
  "psk": "<secret psk>",
  "users": [
    {"name": "u-<userID>", "userkey": "<user UUID>"},
    {"name": "relay-<entryServerID>", "userkey": "<DeriveRelayUserkey>"}
  ],
  "mode": "<仅非 default 时输出>"
}
```

- users 为空（无合格用户且无 relay）时省略 `users` → sing-box 退化为 psk-only 开放模式（边界场景，文档化即可）。

chain-exit outbound（`renderSnellOutbound`，仅 managed snell 出口）：

```json
{"type":"snell","tag":"chain-<entryNodeID>","server":"<addr>","server_port":<port>,
 "version":6,"psk":"<出口 psk>","userkey":"<DeriveRelayUserkey>","mode":"<出口 mode>"}
```

- 派生函数：`DeriveRelayUserkey(appKey, exitNodeID, entryServerID) = hex(HMAC(appKey, "vps-node:relay-cred:userkey:<exit>:<sid>")[:16])`（32 hex，≤255，确定且唯一；域与 `DeriveRelayPassword` 不同避免歧义）。
- snell 无 TLS：不得走 `chainTLS`。

自定义行转换（`internal/singbox/outbound.go`）：

- `OutboundSupported` 加入 `"snell"`。
- `snellProxyOutbound`：Clash `psk`→`psk`、`version`（接受 4/6；其余 422/忽略→`chain_supported` 失败路径）、`userkey`（可选）、`mode`（v6 才映射）、`reuse`、v4 的 `obfs-opts:{mode,host}`→`obfs_mode/obfs_host`。

### 订阅契约（`internal/subscription/render.go`）

- `renderProxy` 新增 case：`{name, server, port, type:"snell", psk:<psk>, version:6, userkey:<user UUID>, mode, udp:true}`。
- URI（general 格式）：`snell://<psk>@<host>:<port>?version=6&mode=<mode>&userkey=<uuid>#<name>`；`userkey` 为面板扩展参数（文档标注）。
- 占位符：`placeholders` map（render.go:752）加 `"__SNELL_PROXIES__": singbox.ProtocolSnell`。
- IPv6：`expandIPv6` 对所有协议通用，无需改动；Clash 代理名唯一性由 `-v6` 后缀保证。

### DB（无生产数据，就地修改）

- `internal/db/migrations/0013_nodes_http_protocol.sql` CHECK 改为 `('shadowsocks','vless','hysteria2','anytls','socks','http','snell')`。不新增迁移；已应用旧 0013 的开发库需删除重建。

### 枚举点清单（实现时逐点 grep `"anytls"` 对齐）

`internal/repo/nodes.go`（ProtocolSnell 常量 + 协议校验）、`internal/web/node_settings.go`（schema + validate）、`internal/web/nodes.go`（handler 协议白名单，若有）、`internal/singbox/singbox.go`（常量 + render + renderChainOutbound switch + outbound switch）、`internal/singbox/outbound.go`（OutboundSupported + 转换器）、`internal/subscription/render.go`（renderProxy + URI + placeholders）、`web/src/api/types.ts`（Protocol 联合类型 + settings 形状）、`web/src/utils/labels.ts`、`web/src/components/NodeFormDialog.vue`、`docs/api-contract.md`（最小 diff）。

## 权衡

- **psk 出现在订阅里**：sing-box 多用户模型要求客户端持有 psk（传输密钥）+ userkey（身份）。psk 因此是节点级共享凭据，泄露面等同其他协议的节点地址——接受。
- **mode 下发策略**：入站 `mode` 仅在非 `default` 时输出（sing-box 默认值一致）；出口侧必须镜像出口节点的 mode，否则握手失败（v6 mode 双端一致是硬约束）。
- **v6-only**：不支持 v5（多用户下仅 sing-box 客户端可用，价值低）；将来若要加，版本进 settings 即可，schema 已预留版本维度心智模型。

## 兼容与回滚

- 既有 6 协议渲染路径零改动（新增 case + switch 分支），订阅输出字节不变由 render_test 现有断言保证。
- 回滚点：整任务单 PR；DB 为就地迁移修改，回滚 = 还原 0013 + 重建开发库。

## 测试设计

- handler 校验矩阵（psk 长度/mode/未知键/patch 保留语义）。
- 渲染：inbound users/name/userkey/mode 省略规则；chain outbound 派生 key 确定性；重复 userkey 不可能（UUID 唯一 + relay 域分离）。
- 订阅：Clash map、URI、占位符展开、IPv6 双条目。
- e2e（`integration,with_quic,with_utls`）：managed snell 出口链 + 自定义 snell 行出口链，embedded sing-box parse+start（config 级错误只有 runtime 才暴露，Schema.Validate 不兜底——沿用 Reality utls 的回归门模式）。
