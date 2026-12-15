# 执行与验收

## 执行顺序

- [x] 评审通过并启动任务后，先最小化更新 `docs/api-contract.md` 的匿名边界、字段、Cookie 和错误码；明确与既有登录兼容的差异。
- [x] 实现首次创建事务、旧库标记与会话复用。覆盖旧库、显式环境变量/YAML、状态读取失败、写会话失败回滚及文件库并发不同用户名的测试。无密码启动不应保存默认管理员。
- [x] 实现状态和创建路由、输入验证、同源保护、限流。测试 Cookie 可调用 `/api/admin/me`、退出后无法重新创建、重复/并发失败者没有 Cookie、错误与日志不泄密，原鉴权及 `/healthz` 不变。
- [x] 在认证页复用现有 UI 和 store，覆盖路由、失败重试、确认密码、过期表单、自动登录、正常登录深链接。检查窄屏、浅/深色及直接刷新。
- [x] 同步两份 Panel Compose、中英文 README 与 `deploy/README.md`，移除 `deploy/.env.example` 和失效引用；保护真实配置、卷、Agent、systemd 和本地构建。参照 `research/deploy-cleanup.md`。

## 检查

1. 定向：`go test -count=1 ./internal/adminauth ./internal/config ./internal/repo ./internal/web ./internal/webui ./cmd/panel ./deploy`，`go test -race -count=1 ./internal/repo ./internal/web`；`cd web && npm test && npm run typecheck && npm run lint && npm run build`。
2. 隔离验证：在临时目录用 `docker compose --env-file /dev/null -f <file> config` 分别检查两份面板文件和 README 示例，再用虚拟 `.env` 验证原密码、密钥、TLS、端口、镜像、日志透传与 Agent 密钥隔离；确认 Agent 仍要求三项凭据。检索 `git grep -n -E '\.env\.example|set PANEL_ADMIN_PASSWORD|PANEL_ADMIN_PASSWORD:-admin' -- README.md README.zh-CN.md deploy` 应无旧引用。
3. 只用临时库与隔离端口验证全新安装、显式初始化、既有加密数据升级、重启及 Cookie；不要操作正在使用的容器和卷。若无法运行 Docker 则明确区分配置解析与实际启动验证。
4. 全量：`go build ./... && go vet ./... && gofmt -l .`、`go test -count=1 ./...`、`go test -race -count=1 ./...`、`make test-integration`、`go build -tags with_quic,with_utls ./...`、`go build -tags embed_ui ./...`、`make build`（已有二进制时输出到临时位置）。最终检查 `git diff --check` 与文件删除列表。
5. 若出现旧密钥丢失、额外管理员、重开入口、Agent 凭据泄露或登录回归则停止发布，按设计回退。复核部署与鉴权规范，报告未执行的检查与契约变更。

## 本地验证结果

- Go 全量测试、竞态、集成、vet、构建、前端 49 项测试、类型检查、lint、构建和差异检查通过。复核补充了首个 JSON 后追加内容及超限尾部的回归用例。
- Chromium 访问临时嵌入式面板，验证桌面浅色与 320px 深色布局、状态失败重试、创建、会话刷新、过期表单、登录深链接与重启后关闭初始化入口。
- 用 `15aab8a` 面板生成两份隔离旧库，新版本保留账号且能读取原 Agent Key（显式密钥、自动密钥各一份）。显式凭据全新安装可跳过网页设置。
- 两份面板 Compose、双语 README 示例及 Agent 配置使用隔离输入运行 `docker compose config` 通过。未拉取或发布镜像、未启动 Docker 容器；运行时验证使用本地二进制。
