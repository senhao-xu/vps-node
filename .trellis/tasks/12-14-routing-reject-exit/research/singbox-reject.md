# sing-box v1.14.8：reject 动作、匹配器与嗅探

来源：2026-12-14 直接读取 Go 模块缓存 `/root/go/pkg/mod/github.com/sagernet/sing-box@v1.14.8/`（`go.mod:7` 锁定该版本）。

## 路由规则动作

`option/rule_action.go:17-25`：

```go
type _RuleAction struct {
    Action string `json:"action,omitempty" enum:"route,route-options,bypass,reject,hijack-dns,sniff,resolve"`
    ...
    RejectOptions RejectActionOptions `json:"-"`
}
```

`option/rule_action.go:262-265`：

```go
type _RejectActionOptions struct {
    Method string `json:"method,omitempty" enum:"default,drop,reply"`
    NoDrop bool   `json:"no_drop,omitempty"`
}
```

结论：

- 拦截应渲染为 `{"action": "reject"}`，不需要任何 outbound。旧的 `outbound: "block"` 写法在该版本已不存在，仓库里也没有 `block` 出站。
- 仓库已有先例：`internal/singbox/singbox.go:276,283` 的 WARP fail-close；`internal/kernel/singbox/wireguard_integration_test.go:61-89` 证明内嵌运行时接受该规则形状。
- `method` 默认 `default`（TCP 回 RST、UDP 回 ICMP 端口不可达，客户端快速失败）；`drop` 静默丢包；`reply` 为 1.14 新增。MVP 不向管理员暴露。

## 可用匹配器

`option/rule.go:140-187` `RawDefaultRule`（节选）：

| 字段 | 说明 |
|---|---|
| `domain` | 精确域名 |
| `domain_suffix` | 域名后缀（现有规则集已用） |
| `domain_keyword` | 域名关键字 |
| `domain_regex` | 域名正则 |
| `ip_cidr` | 目标 IP 段（现有已用） |
| `ip_is_private` | 私网地址（现有已用） |
| `rule_set` | 远程规则集 tag（现有已用，对应 geosite / geoip 预设） |
| `port` / `port_range` | 目标端口 |
| `network` | `tcp` / `udp` / `icmp` |
| `protocol` | `tls,http,quic,dns,stun,bittorrent,dtls,ssh,rdp,ntp` |
| `source_ip_cidr` / `source_port` | 来源维度 |
| `inbound` | 入站 tag（现有规则用它在节点维度限定） |
| `invert` | 反选 |

域名类匹配器（`domain` / `domain_suffix` / `domain_keyword` / `domain_regex`）直接匹配连接的目标域名，不需要 DNS 解析块；`ip_cidr` / `geoip` / `ip_is_private` 需要先解析域名，现有 `ruleNeedsDNS`（`internal/singbox/routing.go:281-283`）已处理。

## 流量嗅探（sniff）

`option/rule_action.go:46-47,296-297`：`action: "sniff"` 存在，`RouteActionSniff{Sniffer: tls,http,quic,dns,stun,bittorrent,dtls,ssh,rdp,ntp; Timeout}`。

当前状态：全仓库未输出任何 sniff 规则（`docs/api-contract.md:1186` 明确"no sniffing is enabled"；归档任务 `12-13-routing-rules/prd.md:84` 把 sniff 配置暴露列为范围外）。

影响：不开 sniff 时，域名匹配器只在客户端把目标域名交给节点（SS / VLESS / Hysteria2 等协议携带域名）时命中；客户端本地解析后只发 IP 的连接不会命中域名规则，只能靠 `ip_cidr` / `geoip` 拦。开启 sniff 会改变所有现有规则的行为，并使渲染配置形状变化（契约版本需从 `singbox-render-v4` 升级）。

## 远程规则集

现有渲染对 geosite / geoip 预设输出 `{"type":"remote","tag":"ruleset-<kind>-<name>","format":"binary","url":...,"download_detour":"direct","update_interval":"24h"}`，并开启 `experimental.cache_file`（`internal/singbox/singbox.go:293-315,353-362`）。拦截规则复用预设时沿用同一机制。
