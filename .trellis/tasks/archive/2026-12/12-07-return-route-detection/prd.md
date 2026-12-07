# 回程检测功能（三大运营商回程路由）

> 父任务：`12-07-detection-suite`。**前置依赖**：`12-07-ip-detection` 已合入（共享检测框架可用）。

## Goal

为每台 Server 提供 Agent 侧回程路由检测：mtr 探测到电信/联通/移动三大运营商（上海/北京/广州）共 9 组目标，按跳点 IP 段分类线路类型（CN2 GIA/GT/163、9929/4837/169、CMIN2/CMI Basic/CMI），落库展示。

## Requirements

- R3.1 执行方式：系统 `mtr` 二进制，`mtr --tcp --port 80 --report --report-cycles 5 --json <ip>`；9 组目标（城市×运营商）并发，每组 3 个备用 IP 依次尝试（目标表照参考实现，见 `research/reference-project.md` §四）。
- R3.2 分类规则对齐参考实现：
  - 电信：`59.43.*` 公网跳点 ≥2 → CN2 GIA；=1 → CN2 GT；否则 163。
  - 联通：`210.51.*|218.105.*` → 9929；`219.158.*` → 4837；否则 169。
  - 移动：`223.118-120.*` → CMIN2；`221.183.*|211.136.*|211.137.*` → CMI Basic；否则 CMI。
  - 仅统计公网跳点（过滤私网/环回/`???`/Loss≥100）。
- R3.3 mtr 不可用（`exec.LookPath` 失败）→ run failed 且 error 说明「mtr 未安装」；单组目标全 IP 失败 → 该组记「检测失败」，不拖垮整 run。
- R3.4 每 Server × 城市最新快照（`backroute_detection_results`：telecom/unicom/mobile），带 detected_at。
- R3.5 UI：回程卡片按城市分组 × 3 运营商行；配色（GIA/9929/CMIN2 绿、GT/4837/CMI 黄、其余红、失败/未知灰）；检测按钮走框架通用流程。
- R3.6 部署适配：`deploy/agent.docker-compose.yml` / agent 镜像补 mtr + `NET_RAW`/`CAP_NET_RAW` 说明；README 安装依赖章节补 `mtr-tiny`（Debian）/`mtr`（RHEL）。
- R3.7 单 run 超时由框架控制（90s）；9 组并发 mtr 合计耗时预期 < 40s。

## Acceptance Criteria

- [ ] mtr JSON 解析 + 9 组目标 + 三运营商分类逻辑单测（用 mtr 输出样例 fixture + fake ip 段），覆盖 GIA/GT/163、9929/4837/169、CMIN2/CMI Basic/CMI 分支。
- [ ] mtr 二进制缺失时 run failed + 明确错误信息；单组失败只影响该组。
- [ ] 每 Server 同时只允许一个未完成 back_route run；快照 upsert 幂等。
- [ ] UI：发起回程检测、按城市展示 3×3 结果 + 最后检测时间、pending 轮询到终态。
- [ ] deploy/README 适配完成；Docker 形态下文档可指导用户启用检测。
- [ ] e2e 全链路通过（e2e 中 mtr 用 stub 脚本替代）；`go build/vet/test -race`、`web typecheck/lint/build`、`make build` 通过。

## Notes

- Docker 内 mtr 需要 `NET_RAW` capability + 二进制存在； inability 时优雅降级已在 R3.3 覆盖。
- 分类纯靠 IP 前缀匹配，运营商段可能随时间漂移：段表集中定义在一个文件，便于后续维护。
