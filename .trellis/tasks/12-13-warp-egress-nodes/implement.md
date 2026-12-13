# WARP 出口节点 — 实施记录

## 批次 1（本次会话完成）：最小闭环

### 已实现

**构建层**
- `Makefile` `AGENT_TAGS` 与 `deploy/Dockerfile.agent` 加 `with_wireguard,with_gvisor`；`deploy/README.md` 同步（二进制 ~43MB，+5MB gvisor/wireguard-go）
- CI 不跑 integration（tag 门控），docker.yml 走 Dockerfile.agent 自动生效

**数据库** `0030_warp_accounts.sql`
- `warp_accounts` 表：公开隧道参数（device_id/reserved/address_v4-v6/peer_public_key/endpoint/endpoint_port/status）+ `secret_enc`（AES-GCM JSON：private_key/access_token/license_key）
- `nodes.chain_warp_account_id` 列（REFERENCES warp_accounts）+ partial unique index 强制 1 账户 ≤ 1 节点

**Repo** `internal/repo/warp.go`
- CRUD + `GetWarpAccountByNode` + `ListWarpAccountBindings` + `UpdateWarpAccountAndBump`（改动 bump 绑定节点的 server revision）+ `SetWarpAccountStatus`（暂停/恢复）+ `DeleteWarpAccount`（绑定中 → `ErrWarpAccountBound` → 409）
- nodes.go 全部列清单更新（nodeSelect/nodeSelectWithServer/insertNodeExec/scanNode/scanNodeWithServerName/ListChainEntriesTargetingServer，spec §9 清单）+ `ChainWarpName` join

**渲染** `internal/singbox/singbox.go`
- `Render(appKey, nodes, chains, warps)` 新签名；`WarpExit` → wireguard endpoint（`endpoints` 数组，tag `warp-<nodeID>`，MTU 1280，reserved 字节）+ inbound 路由规则；endpoints 存在时附 `experimental.cache_file`
- 已验证：outbound manager 的 `Outbound(tag)` 回落 `endpoint.Get(tag)`，路由规则可直接引用 endpoint tag

**Web**
- `/api/warp-accounts` CRUD（`internal/web/warp_accounts.go` + web.go 路由）
- wgcf 导入：`parseWarpProfile` 支持 wgcf-profile.conf（INI）与 wgcf-identity.json（含 client_id → reserved 三字节）
- 节点创建/更新：`chain_warp_account_id` 三态字段，三目标互斥（显式目标胜过保留值）；未知账户 → 422 validation
- `warpExits`：config 构建时解密账户、渲染 endpoint；解析失败降级该节点直连（镜像 custom-chain 回退语义）
- DTO：`chain_warp_account_id`/`chain_warp_name`/`chain_warp`

**前端**
- `web/src/api/warp.ts` + `WarpAccount` 类型 + Node 类型链路字段
- `NodeChainExitFields.vue`：出口模式加"WARP"，账户下拉（他处绑定禁选、暂停态标注）
- `NodeFormDialog.vue`：warp 模式状态/回显/payload + 账户列表加载
- `WarpAccountsSection.vue`：设置页新 section「WARP 账户」（列表/新建/profile 导入/暂停恢复/删除确认）

**测试**
- repo：CRUD/1:1 绑定唯一索引/绑定中删除 409/解绑释放/链目标校验
- web：账户 API 矩阵、双格式 profile 导入、节点绑定 → agent config → endpoints+规则全链路、409 删除保护、三态解绑
- integration：`wireguard_integration_test.go`（新 tag 下真实起 box 加载 wireguard endpoint + 路由规则）
- 契约：api-contract.md 三处 diff（节点 DTO/chain 语义、POST /api/nodes 的 chain_warp_account_id、新增 WARP Accounts 章节四个端点）

### 验证记录

`go build/vet/gofmt`、全量 `go test`、`go test -tags integration,with_quic,with_utls,with_wireguard,with_gvisor ./...`、`go build -tags …with_wireguard,with_gvisor`、`go build -tags embed_ui`、`make build`、web typecheck/lint/build 全绿。（race 见会话记录后台任务）

### 实现要点备忘

- sing-box 1.14.8 wireguard 是 **endpoint**（`WireGuardEndpointOptions`），`with_wireguard` tag 门控；netstack 需 `with_gvisor`（system 栈需 CAP_NET_ADMIN，容器不可用）
- `reserved` = CF `client_id` base64 前 3 字节，缺失会黑洞
- MTU 固定 1280（wgcf 同款）
- 更新 UpdateNodeAndBump 签名时同步改了全部测试调用（含 chain_test.go 的单字面量 → 切片包装）
- web 测试注意：`TestWarpEgressNodeRendering` 里 inbound tag 用 `protocol-nodeID` 拼接，不要按 inbound 类型遍历（环境里有种子节点）

## 批次 2（本次会话完成）：规则引擎（IP/geo）

**已实现**
- `internal/singbox/egress.go`：
  - 预设 allowlist：12 geosite（openai/netflix/youtube/telegram/google/microsoft/apple/github/spotify/tiktok/twitter/cn）+ 6 geoip（cn/us/jp/hk/tw/sg），URL 全部实测 200（meta-rules-dat `sing` 分支）
  - `ParseEgress` 校验（exit 枚举/预设名/规则数≤32/匹配器非空/值长度）+ `Normalize`（规范存储形态）+ `ReferencesWarp`（绑定依赖判定）+ `NeedsDNS`（IP 匹配需解析）
  - `renderEgress`：有序规则（首条命中）→ 共享 remote rule-set 定义（tag `egress-geosite-<名>` / `egress-geoip-<码>`，download_detour=direct，24h 更新）+ default_exit catch-all
- 渲染集成（singbox.go Render）：egress 从入口节点 `settings.egress` 读取；有 IP/geo 匹配器时渲染 `dns`（udp 1.1.1.1）+ `route.default_domain_resolver`；无 egress 段 = 批次 1 全隧道语义（向后兼容）
- `node_settings.go`：`egress` 段注入全协议 schema（init 合并），校验失败即 422 带管理员可读信息
- `nodes.go`：egress↔绑定耦合校验（创建时 egress 引 warp 但未绑定 → 422；更新时解绑但保留的 egress 仍引 warp → 422，settingsJSON 为合并后终态所以两个方向都覆盖）
- 前端：`WarpEgressEditor.vue`（默认出口切换 + 规则卡片：预设分类/geoip chips、域名/CIDR 输入、私网开关、上下移/删除，≤32 条）+ NodeChainExitFields 挂载（选中账户后出现）+ 对话框状态/回填/settingsPayload 合并（非 warp 模式提交 `{default_exit:'direct',rules:[]}` 确定性重置）
- 测试：渲染 3 例（有序规则+rule_set+dns、default_warp catch-all+无 dns、全隧道回退）、ParseEgress 校验 6 例、web e2e（校验矩阵/未绑定拒绝/未知预设/解绑耦合/部分更新保留 + config 渲染断言）

## 批次 3（本次会话完成）：自动注册

**已实现**
- `internal/warp/client.go`：CF 注册客户端（Register/SetLicense/Delete），**uTLS `HelloAndroid_11_OkHttp` ClientHello** 模仿 Android 1.1.1.1；请求常量（API version `v0a2158`/UA/CF-Client-Version）= `warp.Params` 数据化，默认值可被 settings `warp_api_params` 覆盖（mistgate 教训：常量会漂移）；429 返回类型化 `APIError`
- `POST /api/warp-accounts/register`（`internal/web/warp_register.go`）：生成 X25519 keypair → 注册（429 退避 3s/9s 共两次，耗尽即报）→ 可选 SetLicense → 存账户（token/private_key/license 加密）
- **license 拒绝语义**：注册成功但 key 被拒 → 账户以免费档保留 + 响应 `license_error` 字段（不丢弃注册结果；UI toast 以 danger 展示）
- 注入点：`Options.WarpAPIURL`（fake API base）+ `Handler.warpClientFactory`（测试专用）；`testutil` 增 `newTestEnvWithOptions`
- 前端：设置页「在线注册（推荐）」按钮（条款文案 + license 可选）+ 节点表单「注册新账户」按钮（自动命名 `warp-<时间戳>`、注册→刷新→自动选中 = 一键绑定）
- 测试：fake CF API（httptest）覆盖注册成功/429 重试/license 拒绝保留免费档/401 未登录/空名校验；DTO 断言 reserved/地址前缀/endpoint 来自 peer config

### 验证记录（批次 2+3）

`go build/vet/gofmt`、全量 `go test`、`integration,with_quic,with_utls,with_wireguard,with_gvisor`、`make build`、web typecheck/lint/build 全绿；race（web/warp/singbox）后台确认。

### 收尾修复（实现审查后）

- **rule-set 位置修正**：sing-box 1.14 的远程 rule_set 属于 `route.rule_set`（不在顶层）；此前写在顶层会导致配置解析被忽略。已修 + 测试同步。
- **ParseEgress 严格化**：未知字段（egress/rule 两级）、非字符串数组、非法域名后缀、非法 CIDR（netip 校验+归一化）、exit 缺失 → 全部 422；拼写错误的分类不再被静默忽略。
- **注册参数与 wgcf v2.3.0 对齐**：API version `v0a5641`、UA `1.1.1.1/6.38.9-5641 (Android 16.0.0)`、`CF-Client-Version a-6.38.9-5641`、TOS 用 RFC3339Nano、`key_type=curve25519`/`tunnel_type=wireguard`/`os_version=16.0.0`、`install_id`/`fcm_token` 留空（同 wgcf）；peers endpoint 增加 v4/v6 回落。
- **TLS 指纹**：从预置 `HelloAndroid_11_OkHttp` 换成 wgcf v2.3.0 的 custom ClientHello（TLS1.2、AES-256-GCM 双套件、http/1.1、空 session id）——CF 在 2026-07~09 对普通 Go hello 回 429 的同款规避方案。
- **参数校验**：`Params.Validate`（version 形状、header 可打印 ASCII ≤200）在注册入口执行；设置页「注册参数（高级）」可覆盖/重置。
- **license 脱敏**：CF 错误文本若回显 license key 会被替换为 `***`。
- **设备清理**：注册成功但后续步骤失败时 best-effort DELETE 掉刚注册的设备，避免账户池泄漏设备额度。

## 未做（后续任务候选）

- 出口健康探测（127.0.0.1 隐藏 socks 入站 → warp 出口 → 心跳标黄）：需要内核渲染隐藏入站 + agent 探测通路，独立任务
- revoked 半自动换户（默认关，≤1 次/小时/节点）
- 注册设备数展示（GET /reg/:id 读取 quota）
- jsdelivr 备用源自动切换（当前 rule_set 固定 raw.githubusercontent.com；大陆中转机拉取可能受限，必要时在 `egressRuleSetPresets` 换镜像）
