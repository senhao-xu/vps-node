# WARP 出口节点

## Goal

管理员可在面板创建 WARP 出口节点：节点 = 普通入口（任意协议）+ WARP wireguard 出口。支持"全部流量走 WARP"与"按规则走 WARP（其余直连）"两种模式；规则支持域名、预设 geosite/geoip 分类（rule-set .srs）、CIDR、私网。WARP 账户池化管理，支持多账户（多 key），密钥可换绑；一期支持手填 wgcf profile，二期面板自动注册。

## Key Decisions（已拍板）

| # | 决策 | 结论 |
|---|------|------|
| D1 | 架构 | 方案 A：`warp_accounts` 账户池 + 节点链式出口；不用 wireproxy 旁路二进制（违反单二进制红线） |
| D2 | 多 key 语义 | 1 key ↔ 1 WARP 节点（key 可换绑 PATCH license，二期）；不做单节点多 key 轮询（sing-box 无 round-robin） |
| D3 | 规则模型 | 节点级有序规则数组：`domains_suffix` / `rule_sets`（预设分类）/ `geoip`（国家码）/ `ip_cidr` / `ip_is_private` + `default_exit`；IP/geo 一步到位 |
| D4 | geo 数据 | MetaCubeX/meta-rules-dat `sing` 分支远程 `.srs`（sing-box 自下载 + `experimental.cache_file` 缓存）；预设分类 allowlist（约 13 geosite + 6 geoip）；jsdelivr 备用 URL 由 sing-box 的 URL 字段直接写镜像，不自建切换逻辑 |
| D5 | 自动注册 | 二期实现（uTLS ClientHello + 注册参数数据化 + 429 退避，参照 mistgate 经验）；一期手填 wgcf profile 为唯一入口，也是永久兜底 |
| D6 | 失败语义 | WARP 断 → 该节点命中 WARP 的流量 fail-closed（不自动切路由）；心跳/探测标黄提示 |
| D7 | 账户绑定 | 账户与节点独占 1:1（同账户多节点并发使用会互踢） |

## Research（关键事实，已验证）

- 嵌入 sing-box v1.14.8 的 WireGuard 是 **endpoint**（`option.WireGuardEndpointOptions`），被 `with_wireguard` tag 门控；用户态 netstack 需 `with_gvisor`。依赖（wireguard-go / gvisor）已在 go.mod，只是编译开关。
- 内核从 JSON 反序列化 `option.Options`（`internal/kernel/singbox/runtime.go:100`），渲染层加 `endpoints` 数组无需改内核代码。
- legacy `geoip/geosite` 规则字段已弃用（无自动下载），正道是 `route.rule_set`：`inline`（自定义列表）+ `remote`（URL → .srs，`update_interval`，cache_file 持久化）。
- 远程 rule-set 缓存依赖 `experimental.cache_file.enabled`。
- geoip/IP 规则匹配域名目标需要 DNS：渲染时需附 `dns` 块 + `route.default_domain_resolver`。
- WARP 手填数据 → wireguard 字段映射：`client_id`(base64) 前 3 字节 = `reserved`；`interface.addresses.v4/v6` + `/32` `/128` = `address`；peer 公钥/端点（engage.cloudflareclient.com:2408）。
- 参照项目：mistgate（AGPL）验证了"每节点一账户 + 面板注册"的产品形态与 CF API 漂移风险；3x-ui 验证了"全局路由表 + 完整匹配器编辑器 + geo allowlist 原子更新"的规则模型（Xray 形态，我们用 rule-set 等价替换）。

## Requirements（批次 1：最小闭环）

- R1 构建层：`Makefile` `AGENT_TAGS` 与 `deploy/Dockerfile.agent` 加 `with_wireguard,with_gvisor`；集成测试命令同步。
- R2 迁移 `0030_warp_accounts.sql`：账户表（device_id、access_token、private_key、reserved、address_v4/v6、peer_public_key、endpoint、license_key、name、status）+ 与节点 1:1 绑定；密钥字段加密存储。
- R3 `nodes.settings` 新增受校验 `egress` 段：`{ "warp_account_id": <id> }`（批次 1 语义 = 全部流量走 WARP）；与 chain 三字段互斥。
- R4 渲染器：wireguard endpoint（tag `warp-<nodeID>`）+ route 规则（inbound → warp 出口，provenance 标记）+ `experimental.cache_file`；integration 测试真实起 box。
- R5 Web API：`/api/warp-accounts` CRUD + wgcf profile 导入（解析 .conf 文本）；节点 DTO 回显绑定；删除账户需先解绑（409）。
- R6 前端：设置页 WARP 账户管理卡片；节点表单"出口"选择（直连 / WARP 账户）。
- R7 契约：`docs/api-contract.md` 增补 warp-accounts API + egress 设置段。

## Out of scope（批次 2/3）

- 有序规则数组（domain_suffix / rule_sets / geoip / ip_cidr）与 DNS 块渲染 → 批次 2
- 面板自动注册（CF API 客户端）、一键创建节点 → 批次 3
- 出口健康探测、多 key 管理 UI、revoked 换户 → 批次 3
- 按用户路由（`user` 字段）→ 未排期

## Tests Required

- repo：warp_accounts CRUD、1:1 绑定唯一性、级联删除（节点先解绑或账户删除拒绝 409）。
- web：egress 段校验矩阵（未知字段 422、绑不存在账户 422、与 chain 互斥 422）；wgcf 导入解析（合法/缺字段/坏 base64）；DTO 回显。
- 渲染：含 egress 的节点渲染出 endpoints + rules + cache_file；wireguard 字段映射（reserved 三字节）。
- integration：`-tags integration,with_quic,with_utls,with_wireguard,with_gvisor` 起 box 加载 wireguard endpoint。
- 冒烟：现有构建命令全部加新 tag 后仍绿。
