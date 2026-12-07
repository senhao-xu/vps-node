# 升级 sing-box 至 v1.14.8 及配套依赖

## Goal

将 Go 主模块的直接依赖升级到当前最新稳定版，重点是源码嵌入的 sing-box（v1.13.2 → v1.14.8），并保证嵌入式运行时行为不回归。

## Requirements

1. `go.mod` 直接依赖升级到目标版本：
   - `github.com/sagernet/sing-box` v1.13.2 → **v1.14.8**
   - `github.com/sagernet/sing` v0.8.2 → **v0.9.6**（v1.14.x 的配套要求；实际升级时修正为 v1.14.8 go.mod 钉住的 v0.9.7-pre 伪版本，MVS 不允许停在 v0.9.6）
   - `golang.org/x/crypto` v0.54.0 → **v0.60.0**
   - `modernc.org/sqlite` v1.59.0 → **v1.64.0**
   - Go 工具链：sing-box v1.14.8 的 go.mod 声明 `go 1.26.0`（v1.14.0 的 ≥1.25 仅为发布说明；补丁版提高了要求），故本模块 `go` 指令随 MVS 强制升到 **1.26.0**（原"保持 1.25.x"的要求据实修正）。
2. sing-box 1.13 → 1.14 的库级 API 变更需在源码中适配（涉及 `internal/kernel/singbox/`、`internal/singbox/` 等 `box.New`/`option`/`adapter`/`include` 调用点），不得改变现有渲染配置与运行时行为。
3. 不升级到 v1.15（alpha，且要求 Go ≥ 1.26）。Go 版本保持 go 1.25.x 不动。
4. `web/` 子模块不在本次范围内。
5. 仅同 PR 内完成依赖升级 + 必要的源码适配；不做功能扩展。

## Acceptance Criteria

- [ ] `go.mod` 中上述四个依赖为目标版本，`go mod tidy` 后无多余变更。
- [ ] `go build ./...` 编译通过。
- [ ] `go vet ./...` 无新增告警。
- [ ] 单元测试通过：`go test ./...`（至少覆盖 `internal/kernel/singbox`、`internal/singbox`）。
- [ ] e2e 回归通过：`internal/e2e` 嵌入式 sing-box 集成测试（integration_embed_test、integration_chain_test 等）。
- [ ] 渲染的 inbound/outbound 配置 JSON 结构与升级前语义一致（由 e2e 的 "embedded sing-box parsed/started" 断言保证）。

## Notes / 调查结论（已完成）

- 1.14 迁移指南中废弃项（TLS 内联 ACME、`independent_cache`/`store_rdrc`、`download_detour`、`domain_strategy`、Hysteria v1 调优字段、DNS legacy 地址过滤字段）在本仓库代码与渲染配置中均未使用（已 grep 确认），无配置迁移负担。
- 1.14.0 要求 Go ≥ 1.25；本模块 go 1.25.0，满足。
- v1.15 线要求 Go ≥ 1.26，明确不升。
- sing-box v1.14.8 官方配套 sing 版本为 v0.9.6（已用临时模块验证可共存）。
