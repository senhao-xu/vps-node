# 顺序与联合验收

- [ ] 评审父子任务的范围和密钥携带风险；确认后仅启动第一项子任务。
- [ ] A：执行 `12-15-panel-current-baseline/implement.md`，验证基线结构、旧库拒绝和当前接口。通过后再启动 B。
- [ ] B：执行 `12-15-panel-full-backup/implement.md`，以基线库执行跨密钥导出、预览、恢复、重启、再次导出及自动备份回退演练。
- [ ] 对比迁移前后同一域名下的既有订阅、Agent 鉴权、受限线路、路由和流量；对比初始目标与回退后目标业务内容，不要求临时状态和修订号相同。
- [ ] 执行 `go test -count=1 ./...`、`go vet ./...`、`cd web && npm test && npm run typecheck && npm run lint && npm run build` 及后端质量规范的构建、竞态和集成检查。核对部署、接口文档和规范，记录未能执行项。不要使用真实业务库演练。
