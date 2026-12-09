# 自定义节点支持编辑IP与名称及查看流量信息

## Goal

增强自定义节点管理的两项核心能力：
1. **查看上游订阅流量信息**：针对 `subscription` 类型来源，解析并持久化上游订阅返回的 HTTP 响应头 `Subscription-Userinfo`，在管理面板中展示上传、下载、已用/总量及到期时间。
2. **编辑单条线路的 IP 与名称**：通过独立覆盖层支持在面板内修改自定义节点单条线路的显示名称与服务器地址（IP/域名），覆盖对 `subscription` 和 `links` 两种来源均适用、刷新订阅后保留、不破坏既有线路授权与链式代理引用，并统一生效于所有下游输出。

## Confirmed Facts（代码证据）

- **数据表与迁移**：`custom_nodes`（[0006_custom_nodes.sql](file:///root/vps-node/internal/db/migrations/0006_custom_nodes.sql)、[0008_custom_nodes_user_agent.sql](file:///root/vps-node/internal/db/migrations/0008_custom_nodes_user_agent.sql)、[0009_custom_nodes_insecure_tls.sql](file:///root/vps-node/internal/db/migrations/0009_custom_nodes_insecure_tls.sql)）存来源元信息与订阅缓存（`cached_content`、`fetched_at`）；`user_custom_node_entries`（[0010_user_custom_node_entries.sql](file:///root/vps-node/internal/db/migrations/0010_user_custom_node_entries.sql)）与 `nodes.chain_custom_entry_key`（[0012_nodes_chain_custom_exit.sql](file:///root/vps-node/internal/db/migrations/0012_nodes_chain_custom_exit.sql)）均以稳定 `entry_key` 引用单条线路。当前最新迁移号为 `0019`。
- **稳定线路标识**：[entrykey.go](file:///root/vps-node/internal/subscription/entrykey.go) 的 `EntryKey(appKey, proxy)` 对移除 `name` 后的规范化 proxy JSON 计算 HMAC-SHA256 hex。
- **上游订阅拉取**：[fetch.go](file:///root/vps-node/internal/subscription/fetch.go) 的 `FetchSubscription` 被两处生产路径调用——手动刷新（[custom_nodes.go:298](file:///root/vps-node/internal/web/custom_nodes.go#L298)）与订阅渲染懒拉取（[subscriptions.go:350](file:///root/vps-node/internal/web/subscriptions.go#L350)），目前未读取 `Subscription-Userinfo` 响应头。
- **线路消费方**：
  - 节点条目接口与弹窗：[custom_nodes.go:135](file:///root/vps-node/internal/web/custom_nodes.go#L135)、[CustomNodeNodesDialog.vue](file:///root/vps-node/web/src/components/CustomNodeNodesDialog.vue)、[CustomNodeEntryPickerDialog.vue](file:///root/vps-node/web/src/components/user/CustomNodeEntryPickerDialog.vue)、[NodeFormDialog.vue](file:///root/vps-node/web/src/components/NodeFormDialog.vue)。
  - 用户订阅渲染（Clash Meta + General 明文链接）：[subscriptions.go:267](file:///root/vps-node/internal/web/subscriptions.go#L267)、[render.go:250](file:///root/vps-node/internal/subscription/render.go#L250)。
  - 管理员分享导出：[custom_nodes.go:189](file:///root/vps-node/internal/web/custom_nodes.go#L189)、[CustomNodeShareDialog.vue](file:///root/vps-node/web/src/components/CustomNodeShareDialog.vue)。
  - 链式代理外部出站：[agent_config.go:227](file:///root/vps-node/internal/web/agent_config.go#L227)、[outbound.go:11](file:///root/vps-node/internal/singbox/outbound.go#L11)。

## Requirements

### R1：上游订阅流量信息（`Subscription-Userinfo`）

- **R1.1 拉取解析**：抓取 `subscription` 上游时（包含手动刷新 `POST /api/custom-nodes/{id}/refresh` 与订阅渲染懒拉取 `fetchCustomNodeContent`），大小写不敏感读取 HTTP 响应头 `Subscription-Userinfo`，解析 `upload`、`download`、`total`（字节数，非负整数，兼容常见浮点/科学计数法表示）与 `expire`（Unix 秒，`0` 或缺省视为不过期）。忽略未知键与非法项；若响应头缺失或无任何合法字段，则视作无流量信息。
- **R1.2 持久化与缓存生命周期**：
  - 成功拉取时将规范化后的流量信息与 `cached_content`、`fetched_at` 一并持久化；上游拉取失败时保持旧缓存与旧流量信息不变。
  - 修改来源的订阅 URL、`user_agent` 或 `insecure_skip_verify` 触发缓存失效时，同步清空已缓存的流量信息。
  - `links` 类型来源始终不返回流量信息（`traffic: null`）。
- **R1.3 接口与前端展示**：
  - 自定义节点列表/详情 DTO 与线路列表/刷新响应均返回可选 `traffic` 对象（`upload_bytes`、`download_bytes`、`used_bytes`、`total_bytes`、`expires_at`），无数据时为 `null`。
  - [CustomNodesPage.vue](file:///root/vps-node/web/src/pages/CustomNodesPage.vue) 的订阅卡片展示流量摘要（`total_bytes > 0` 时展示已用/总量与进度条；`total_bytes == 0` 时展示已用与“不限”；展示上传/下载与到期日期/剩余状态）。
  - [CustomNodeNodesDialog.vue](file:///root/vps-node/web/src/components/CustomNodeNodesDialog.vue) 在顶部展示完整流量信息条（上传、下载、已用/总量进度条、到期时间），刷新后即时更新并同步刷新列表卡片。

### R2：单条线路 IP 与名称覆盖编辑

- **R2.1 覆盖存储模型**：新增独立覆盖表，以 `(custom_node_id, entry_key)` 为主键存储 `name_override` 与 `server_override`（空字符串表示保持上游/原始值），对 `subscription` 与 `links` 两种来源均适用。删除自定义节点时级联清理覆盖记录。
- **R2.2 稳定标识与刷新保留**：
  - `entry_key` 始终基于**覆盖前的原始解析结果**计算，确保修改 IP 或名称不会导致用户单条线路白名单（`user_custom_node_entries`）与托管节点链式出口引用（`nodes.chain_custom_entry_key`）失效。
  - 刷新上游订阅后，只要原始 `entry_key` 仍存在，既有覆盖继续生效；上游移除对应线路时旧覆盖自然失效（不报错）。
- **R2.3 校验与恢复默认**：
  - `name`（可选）：trim 后最长 128 字符，禁止控制字符；留空或等于原始名称时清除名称覆盖。
  - `server`（可选）：trim 后最长 255 字符，支持 IPv4、IPv6（允许带方括号输入并规范化为裸 IPv6）与域名，禁止空白/控制字符/协议前缀/路径/查询串/片段/端口后缀；留空或等于原始地址时清除地址覆盖。
  - 两者均为空时自动删除该覆盖记录；同时提供显式删除接口一键恢复原值。
- **R2.4 全链路生效**：
  - 线路列表接口（`GET /api/custom-nodes/{id}/nodes`、`POST /api/custom-nodes/{id}/refresh`）返回生效后的 `name`、`server`，并附带 `original_name`、`original_server`、`has_override`，使线路列表弹窗、用户线路授权选择器、托管节点链式出口选择器自动显示编辑后的名称与 IP。
  - 用户公开订阅：Clash Meta（`flag=clash-meta`）与 General 明文链接（`flag=general`，需对支持的分享链接协议无损改写主机与名称片段/VMess JSON）均输出覆盖后的名称与 IP；白名单过滤仍按原始 `entry_key` 匹配。
  - 管理员分享导出（`GET /api/custom-nodes/{id}/share`）：Clash 片段与 V2 明文链接均应用覆盖。
  - 链式代理外部出站（`agent_config.go`）：sing-box 出站使用覆盖后的 `server` 拨号；修改或重置覆盖后自动递增引用该自定义节点的服务器配置版本（`bumpServersChainingCustomNode`）。
- **R2.5 前端编辑体验**：
  - [CustomNodeNodesDialog.vue](file:///root/vps-node/web/src/components/CustomNodeNodesDialog.vue) 表格新增操作列，每行支持点击“编辑”修改名称与 IP/服务器地址（弹窗展示原值参考与校验反馈），被覆盖的行展示修改提示与“恢复默认”操作。

## Out of Scope

- 面板内链式出口流量的 `traffic_records` 聚合统计。
- 终端用户直连外部自定义节点的流量/在线设备统计。
- 修改单条线路的端口、协议凭据、TLS/SNI 或批量正则重命名。
- 自动解析机场“剩余流量/到期时间”伪节点名称替代 `Subscription-Userinfo` 响应头。

## Acceptance Criteria

- [x] 拉取或刷新 `subscription` 来源时，若上游返回合法 `Subscription-Userinfo` 头，`GET /api/custom-nodes`、`GET /api/custom-nodes/{id}/nodes` 与 `POST /api/custom-nodes/{id}/refresh` 均返回正确的 `traffic` 字段；无该头或头格式无效时返回 `traffic: null` 且不报错。
- [x] 上游刷新失败时，已缓存的 `traffic` 与旧线路缓存均保持不变；修改订阅 URL / `user_agent` / `insecure_skip_verify` 清空缓存时，`traffic` 同步清空。
- [x] `links` 来源始终返回 `traffic: null`。
- [x] 可对 `subscription` 与 `links` 来源的任意已解析线路编辑名称与 IP/域名（含 IPv4、IPv6、域名），非法输入返回 `422 validation`，未知来源或未知线路返回 `404 not_found`，未登录返回 `401 unauthorized`。
- [x] 覆盖后的名称与 IP 同步生效于：线路列表弹窗、用户线路授权选择器、托管节点链式选择器、管理员分享导出（Clash + V2 链接）、用户公开订阅（`flag=clash-meta` + `flag=general`）以及链式代理 sing-box 出站配置。
- [x] 编辑单条线路 IP 或名称后，既有用户单条线路白名单授权与托管节点链式出口绑定保持有效；引用该自定义节点的服务器 `revision` 递增。
- [x] 刷新上游订阅后，既有线路的 IP 与名称覆盖保留；点击“恢复默认”或填回原值/清空后恢复为上游原值并清除覆盖记录。
- [x] 自定义节点卡片与查看线路弹窗正确展示流量进度、上传/下载、到期状态，并支持编辑与恢复线路 IP/名称；Go 单元测试与前端 `typecheck` / `lint` / `build` 全部通过。
