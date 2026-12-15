# 单页初始化设计

## 部署与清理

- 中英文 README 给出仅适用于新装的可复制 Compose，保留镜像、容器名、重启策略、端口和 `panel-data:/data`，不含 `environment`。说明无需克隆或复制模板。启动前先提示限制来源、使用 HTTPS 或可信本地连接。无验证码时任何能访问端口的人都可能先创建管理员；同源检查、限流和事务不能确认部署者身份。
- 保留 `deploy/docker-compose.ghcr.yml`（拉取）与 `deploy/docker-compose.yml`（本地构建，`deploy/rebuild-dev.sh:61` 依赖）。这两份仓库文件兼顾旧用户：保留镜像、端口、构建参数、项目和挂载约定；去掉 `deploy/Dockerfile.panel:41` 已有的监听与路径，不设管理员默认密码或必填检查。用 Compose 无值变量名列表只转发已有的 `PANEL_ADMIN_USER`、`PANEL_ADMIN_PASSWORD`、`PANEL_APP_KEY`、`PANEL_SECURE_COOKIES`、`PANEL_LOG_LEVEL`，不整体导入混有 Agent 密钥的 `.env`。
- 删除受版本控制的 `deploy/.env.example`，不另建替代模板。将可选 Panel 变量及独立 Agent 的三个必填值留在 `deploy/README.md`；不动 YAML 示例、systemd、Agent 安装器、构建工具和忽略规则。旧 `.env` 中若有示例密码，空库想使用网页引导时只移除密码项，勿删整份文件。

## 数据与安全边界

1. 保持 `cmd/panel/main.go:83` 的迁移、密钥解析、启动顺序。沿用 `admins`、`admin_sessions`、`settings`，不新增表。初装仅在没有管理员且无已完成标记时开放；已存在管理员的旧库在启动时幂等补记内部 `setup_completed`，此键不开放设置接口读写。已标记但管理员缺失时关闭初始化并提示运维恢复，不自动重置。遇到数据库错误不得视作未安装。
2. `internal/web/web.go:310` 在空库有显式非空密码时继续自动创建，用户名及旧密码兼容规则不变；无密码时不再打印必须配置密码的旧提示。环境变量、YAML 和网页共用同一个事务内的首次创建约束。配置密码只在启动时使用，不留在长生命周期的 Handler 中。
3. 初步检查状态以避免已安装时执行昂贵哈希。网页使用 `adminauth.SameOrigin`、现有限流机制（按来源 IP 限制，独立于登录）、现有请求体限制及 bcrypt。事务外哈希，`repo.Tx` 内再检查状态、写入管理员与完成标记；网页路径同时写入会话，失败整体回滚。`internal/db/db.go` 已使用 `_txlock=immediate`；不能依靠用户名唯一索引阻止不同用户名并发创建。将现有 `Sessions.Create` 的插入逻辑抽为可用同一事务执行的形式，不在事务内另走连接；只在提交后发送现有 HttpOnly 会话 Cookie。自动初始化不创建会话。

## API 与前端

- `GET /api/setup/status` → `200 {"required":true|false}`，仅此布尔值，`Cache-Control: no-store`。不返回管理员、密钥、配置或环境来源。
- `POST /api/setup/initialize` 接受 `username`、`password`，确认密码仅前端比对。用户名去首尾空白后非空且不超过现有登录限制 128 字节。网页密码保留原值，至少 8 个字符、至多 72 UTF-8 字节，拒绝纯空白、现有弱密码及旧模板 `change-me`。成功 `201`，返回与登录相同的 `admin` 对象和 Cookie。沿用错误信封：`400/413` 请求、`422` 字段、`403` 跨站、`409` 已初始化、`429` 限流、`500` 内部错误。禁止记录密码及令牌；其他路由鉴权不变。
- 将两个端点作为明确的匿名例外写入 `docs/api-contract.md`。Vue 复用 `web/src/pages/LoginPage.vue` 的公共布局、主题和表单；`/setup` 与 `/login` 共用页面，不复制登录页。未登录访问受保护路径沿用 `web/src/router/index.ts:102` 的跳转；仅在公共认证页读取安装状态，不在正常业务导航中重复查询。按状态切换到正确地址，避免展示错误表单及循环跳转；查询失败只显示可重试错误，不从 `/me` 的失败推断安装状态。
- 通过 `web/src/api` 与 `web/src/stores/auth.ts` 复用 `setSession`；初装确认密码一致、提交期间禁用重复操作、成功后替换到 `/`。竞争失败或提交响应丢失时重查状态，若已完成则进入正常登录/恢复会话，不重放密码。保留普通登录的安全站内 `redirect`。不将密码放入 URL、长期状态或浏览器存储。

## 升级与回退

升级前备份并延用原 Compose 项目名、卷、外部密钥与反向代理设置。旧库不要直接换用新装极简片段：显式密钥未必存于数据库，丢失会影响解密。未嵌入 UI 的二进制仍可用显式凭据。前后端同版本发布；回退用原镜像及对应 Compose、原卷和原密钥，不删卷。旧版可忽略新增内部设置；未完成的新装回退时需要旧版显式初始化方式。
