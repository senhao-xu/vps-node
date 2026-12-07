# IP 检测功能（归属地/ASN）+ 检测框架

> 父任务：`12-07-detection-suite`（共享设计见父 `design.md`）。本子任务**第一个实现**，除 IP 检测本身外，还需搭建三类检测共享的框架（运行请求生命周期、epoch 感知、待办/结果协议、迁移、管理端 API、UI 页面骨架）。

## Goal

为每台 Server 提供 Agent 侧 IP 出口检测：查询归属地/ASN/IP 类型/原生性等信息并落库展示；同时交付其余两类检测赖以运行的共享检测框架。

## Requirements

- R1.1 数据源 4 个，与参考项目对齐：`ip.net.coffee`（默认）、`ip-api.com`、`ippure.com`、`ip2location.io`；各源查询逻辑照参考实现（含 ip.net.coffee 强制 tcp4 两步查询）。
- R1.2 归一化字段：IP、ASN、AS 组织、国家（大写码）、城市、经纬度、IP 类型（isp/hosting/mobile/proxy/空）、原生性（native/broadcast/空）；仅 IPv4。
- R1.3 每个 Server × 每源存一份最新快照（`ip_detection_results`），带 detected_at。
- R1.4 共享框架（详见父 design.md §2/§3/§4）：`detection_runs` 生命周期、`detection_epoch` 心跳扩展、`GET /api/agent/detections/pending`、`POST /api/agent/detection-results`、管理端 run/results API、`ServerDetectionsPage.vue` 页面骨架 + IP 卡片。
- R1.5 遵守规范：契约先行改 `docs/api-contract.md`；检测上报不改 last_seen_at/status/revision；幂等（重复上报 no-op）。

## Acceptance Criteria

- [ ] `0019_detection_framework.sql` 迁移可重复应用；三表 + epoch 表就绪。
- [ ] 管理端 `POST /api/servers/{id}/detections/ip/run` 创建 pending run 并 epoch+1；同类型已有未完成 run 时 409。
- [ ] Agent 心跳感知 epoch 后 ≤1 个心跳周期内拉取待办并执行；结果上报后 run 置 completed，快照 upsert 正确。
- [ ] Agent 离线时发起检测不报错，run 保持 pending；Agent 上线后自动补执行。
- [ ] 重复上报同一 run 结果幂等（200 no-op）；上报非本 server 的 run_id 得 404。
- [ ] 检测上报不改变 `servers.last_seen_at` / `status` / `server_revisions`（测试断言）。
- [ ] 某数据源失败时其余源不受影响；失败源结果不入库、run 报 error 但整体按部分成功处理（ok=true 且 error 汇总，或失败源跳过——实现时定，测试锁定行为）。
- [ ] UI：ServerDetectionsPage 可发起 IP 检测、展示 4 源快照 + 最后检测时间 + run 状态流转。
- [ ] e2e：fake agent 走完「触发→拉待办→上报→读结果」全链路。
- [ ] `go build/vet/test -race`、`web typecheck/lint/build`、`make build` 通过。

## Notes

- 技术设计：父任务 `design.md`（框架协议/数据模型/落点表），实现前再补本任务 `design.md`（仅 IP 检测器细节差异）+ `implement.md`。
- 参考实现细节：`research/reference-project.md` §二。
