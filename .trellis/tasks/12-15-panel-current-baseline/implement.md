# 子任务 A — 在备份功能前完成

- [ ] 仅在临时目录使用项目 SQLite 驱动生成空库和含样本的原 0033 对照库；记录实际 DDL、自动递增、关键关系、复合唯一约束、流量触发器及索引。保留删除记录后的序列测试。
- [ ] 替换 `internal/db` 初始化与嵌入文件；将 `migration_*_test.go` 中的现行约束和行为测试迁入基线测试，再移除历史转换测试。测试空库重复运行、原库无改写、旧/未知/伪造版本/残缺库安全拒绝、失败回滚。
- [ ] 清理 `internal/web` 旧分支；同步 `docs/api-contract.md`、测试调用和部署说明。用缺字段、null、空数组和限定列表验证授权不会被意外扩大。回归首次安装、密钥读取与重置、订阅流量边界。
- [ ] `go test -count=1 ./internal/db ./internal/repo ./internal/web ./internal/subscription`，`go test -race -count=1 ./internal/db ./internal/web`，`go vet ./...`，`cd web && npm test && npm run typecheck`。对照两库，运行 `PRAGMA integrity_check` 和 `PRAGMA foreign_key_check`。检查新旧镜像回退说明。
- [ ] 检查通过后才能启动 B；结构或数据不一致则停止交付，回到未改动的原库和原版本排查，不通过重置版本号绕过检查。
