# 三大检测功能：IP检测/解锁检测/回程检测（父任务）

## Goal

参考 [slinxlink/node](https://github.com/slinxlink/node) 的检测能力，为 vps-node 增加 **IP 检测**、**解锁检测**、**回程检测** 三大功能。检测在每台 Server 的 **Agent** 上执行，结果上报 Panel 存储，并在 Web UI 按 Server 维度展示。

## 背景

- vps-node 是 Panel + Agent 架构：Panel 是唯一数据源，Agent 逐台部署在 VPS 上（内嵌 sing-box），通过 Bearer Token 轮询心跳/配置、上报遥测。
- 参考项目为单机面板（Panel 即节点机），检测是「同步触发 + SQLite 缓存」模式；本项目的检测必须改造为「Panel 下发请求 → Agent 执行 → 结果上报」的分布式模式。
- 参考实现分析见 `research/reference-project.md`；现有架构集成点见 `research/current-architecture.md`。

## 需求集（源需求）

### R1 IP 检测
- 支持多数据源查询 Server 出口 IPv4 的归属信息：IP、ASN、AS 组织、国家、城市、经纬度、IP 类型（isp/hosting/mobile/proxy）、原生性（native/broadcast）。
- 数据源与参考项目对齐：ip.net.coffee（默认）、ip-api.com、ippure.com、ip2location.io。
- 每个 Server 每源保存一份最新快照，展示「最后检测时间」。

### R2 解锁检测
- 检测 Server 出口对主流服务的可用性，状态三态：可用（true）/ 不可用（false）/ 受限（reject），并尽量给出地区码。
- 核心平台集（MVP 6 个）：Netflix、Disney+、YouTube Premium、ChatGPT(OpenAI)、Claude、Gemini。
- 平台注册表化，后续可低成本增加平台。
- Disney+ 的 cookies 模板依赖外部 GitHub 资源：懒加载 + 本地缓存，获取失败时该平台优雅降级（unknown），不阻塞其它平台。

### R3 回程检测
- 检测 Server 到电信/联通/移动三大运营商（上海/北京/广州 3 城市 × 3 运营商 = 9 组目标）的回程线路类型。
- 线路分类与参考项目对齐：电信 CN2 GIA / CN2 GT / 163；联通 9929 / 4837 / 169；移动 CMIN2 / CMI Basic / CMI。
- 执行依赖系统 `mtr` 二进制（TCP 模式 report 5 cycles JSON）；mtr 不可用时返回明确的失败状态，不崩溃。
- Docker 部署形态需同步补充 mtr 依赖说明/镜像调整。

### R0 检测框架（跨子任务共享）
- 检测触发为 **按需手动**（Panel 管理端点击「开始检测」），MVP 不做定时调度。
- 生命周期：Panel 创建检测请求 → Agent 心跳感知（epoch）→ Agent 拉取待办 → 执行 → 上报结果 → Panel 落库（运行记录 pending/running/completed/failed + 各类型最新结果快照）。
- 协议、鉴权、幂等遵守现有规范（server_id 从 key 派生、run 只能归属本 server、结果落库幂等、契约文档先行）。

## 任务地图（子任务）

| 子任务 | 交付物 | 顺序依赖 |
|---|---|---|
| `12-07-ip-detection` | 检测框架（请求生命周期 + epoch + 待办/结果协议 + 迁移 + 管理端 API + UI 骨架）+ IP 检测全链路 | 无（第一个实现） |
| `12-07-unlock-detection` | 解锁检测平台注册表（6 平台）全链路 | 依赖检测框架（ip-detection 已合入） |
| `12-07-return-route-detection` | 回程检测 mtr 集成 + Docker/部署适配全链路 | 依赖检测框架（ip-detection 已合入） |

共享设计决策统一在父任务 `design.md`，各子任务 PRD 只写自身差异与验收标准。

## 跨子任务验收标准（父任务收口）

- [x] 三个子任务全部完成并归档；Panel 与 Agent 协议变更已同步进 `docs/api-contract.md`（契约先行）。
- [x] 任一 Server 详情的检测页可对三类检测发起检测、看到 pending/running/failed 状态流转与最新结果快照。
- [x] Agent 离线时发起检测不报 500：请求保持 pending，Agent 上线后自动执行。
- [x] 重复点击检测、Agent 重复上报同一 run 结果均幂等，不产生脏数据。
- [x] `go build/vet/test -race`、`web typecheck/lint/build`、`make build` 全部通过（三个子任务收口时逐次验证）；e2e 用例覆盖三类检测的 agent→panel 全链路。
- [x] 检测上报不翻转服务器在线状态（liveness 只归 heartbeat，quality-guidelines 红线）。

## 非目标

- 不做定时/周期自动检测（MVP 仅手动触发）。
- 不做 IPv6 出口检测（对齐参考项目，仅 IPv4）。
- 不做检测历史曲线/多版本结果留存（只存最新快照 + 最近一次运行状态）。
- 不做检测项的细粒度权限（管理端统一入口）。
- 不追求解锁平台数量堆砌（核心 6 平台，注册表留扩展口）。
