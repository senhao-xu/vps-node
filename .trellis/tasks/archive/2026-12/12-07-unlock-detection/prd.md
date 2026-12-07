# 解锁检测功能（流媒体/AI 服务）

> 父任务：`12-07-detection-suite`。**前置依赖**：`12-07-ip-detection` 已合入（共享检测框架可用）。

## Goal

为每台 Server 提供 Agent 侧服务解锁检测：对核心 6 平台（Netflix、Disney+、YouTube Premium、ChatGPT、Claude、Gemini）检测可用性（可用/不可用/受限 + 地区码），落库展示。

## Requirements

- R2.1 平台注册表化：`type → check 函数` 无状态注册，新增平台零侵入（照参考实现 `UnlockResult{Platform, Status, Region}` 三态语义）。
- R2.2 核心 6 平台检测逻辑对齐参考实现（`research/reference-project.md` §三）：
  - Netflix：双 title 页 + `Oh no!` 判定仅自制剧（reject），Region 取 `"country":"XX"`。
  - Disney+：四步 bamgrid 流程；cookies 模板从 GitHub 懒加载 + 进程内缓存，获取失败 → `unknown`（不阻塞其它平台）。
  - YouTube Premium：premium 页 + `INNERTUBE_CONTEXT_GL` 取 Region；`www.google.cn` → CN/不可用。
  - ChatGPT：compliance + ios 双探针组合三态（!r1&&!r2=true；r1&&r2=false；单侧=reject）。
  - Claude：重定向终态判定（anthropic.com/app-unavailable-in-region → false）。
  - Gemini：页面 JSON 开关正则（`45631641":true`）。
- R2.3 单平台失败（超时/解析失败/异常）→ `unknown`，绝不拖垮整个 run；平台间 goroutine 并发。
- R2.4 每 Server × 平台最新快照（`unlock_detection_results`），带 detected_at；同一 server 同时只允许一个未完成 unlock run（框架 partial index 保证）。
- R2.5 UI：解锁卡片三组展示（流媒体/AI），状态四色（true 绿/false 红/reject 黄/unknown 灰）+ 地区码；检测按钮走框架通用流程。
- R2.6 契约：results 里 unlock 快照对象的 schema 写入 `docs/api-contract.md`。

## Acceptance Criteria

- [ ] 6 平台各一个无状态 check 函数 + 注册表；单测用 httptest 假服务器覆盖每个平台的判定分支（true/false/reject/unknown）。
- [ ] run 执行时 6 平台并发；人为让 N 个平台失败，run 仍 completed 且失败平台记 unknown。
- [ ] Disney 模板不可达时：Disney=unknown，其余 5 平台结果正常。
- [ ] 快照 upsert 幂等；重复上报 no-op（框架行为）。
- [ ] UI：发起解锁检测、展示 6 平台状态/地区/最后检测时间、pending 轮询到终态。
- [ ] e2e 全链路通过；`go build/vet/test -race`、`web typecheck/lint/build`、`make build` 通过。

## Notes

- 检测逻辑是外网依赖型，单测必须全部走本地 httptest 假源（不允许真实外网请求进 CI）。
- 硬编码 Cookie/Token 随时间可能失效：在代码注释与本 PRD 记录来源（参考项目 unlock.go），失效时只需改单平台函数。
