# vps-node

[English](README.md) | 简体中文

轻量级自托管多节点代理管理面板，由 **Go**、**SQLite**、**Vue 3** 与进程内嵌 **sing-box** 的无状态 Agent 构成。

```text
Browser ──▶ Panel（Web 控制台 + REST API + SQLite）
                  ▲
                  │ REST 轮询 + Agent Bearer Token
                  ▼
            Agent（每台 VPS 一个）──▶ 内嵌 sing-box（多协议入站）
```

## 核心特性

- **控制面与数据面分离** — Panel 作为唯一业务数据源；每台 VPS 仅运行一个无状态 Agent，进程内嵌 `sing-box` 执行配置热重建，无需额外安装或手工维护 sing-box 配置文件。
- **多协议与链式出口** — 支持 Shadowsocks 2022、VLESS（TCP、WebSocket、gRPC、HTTPUpgrade）、Trojan、VMess、NaiveProxy、Hysteria2、AnyTLS、Snell v6（多用户）、SOCKS5、HTTP(S)，并支持自定义节点/订阅源及链式代理转发。NaiveProxy 通过分享链接和通用订阅分发，Clash Meta 订阅会跳过该协议。
- **用户与订阅分发** — 支持流量配额、有效期、限速、设备数限制、细粒度节点授权，以及 Clash Meta（YAML）与通用 Base64 分享链接两种订阅导出（Sing-box、Shadowrocket、v2rayN 等客户端均可导入同一订阅地址；自定义来源节点会按格式自动重编码，仅面板不支持的上游代理类型仍只出现在 Clash 格式中）。
- **监控统计与账单** — 实时 CPU/内存/磁盘心跳、全局/单服务器/用户流量趋势图、在线设备、携带逐连接字节数的访问记录与按站点聚合的流量统计（热门站点可按次数或流量排序），以及服务器费用周期与月流量统计。
- **线路质量检测** — 由面板按需触发 Agent 侧探测：IP 质量（4 数据源归属地与 ASN）、流媒体与 AI 服务解锁（Netflix / Disney+ / YouTube Premium / ChatGPT / Claude / Gemini）、三网回程路由识别（mtr TCP 探测 + Team Cymru/DoH 批量 ASN 解析：CN2 GIA / CTGGIA / 163、9929 / 4837 / 10099、CMIN2 / CMI Basic / CMI；不可见路径标记为「回程不可见」）。

## 节点运维与监控

- 在「服务器」查看配置同步状态、收发速率和停用回执。升级 Agent 后，停用服务器会停止代理并保留心跳，重新启用时会拉取完整配置。
- 「实时连接」按连接或用户查看当前会话，可断开选中的连接。服务器、节点和用户详情也提供对应视图。每台服务器展示最近建立的 1,000 条，连接总数覆盖全部会话。
- 服务器详情的「运行监控」提供 1 小时、24 小时和 7 天趋势、心跳在线率与离线区间。节点详情支持流量趋势、管理授权和手动或定时测速。每次测速按该节点的分流策略向 Cloudflare 下载 4 MiB，直连丢包率单独通过 ICMP 测量。
- 公开状态页默认关闭。先确认服务器名称和「公开显示」范围，再从「设置 → 状态页与离线通知」开启并保存，访问 `/status`。

## 快速开始

**全新安装**只需要 Docker 和 Docker Compose v2。将以下内容保存为 `compose.yaml`，无需克隆仓库或创建 `.env` 文件。

> **启动前**请先限制为仅自己的 IP 可访问，完成初始化后再开放。首次安装没有验证码，第一个成功提交表单的人会成为管理员。请使用 HTTPS 或可信的本地连接。
>
> **升级已有面板前**，请确认数据库或待恢复备份的结构版本为 0035。使用 NaiveProxy 作为链式出口前，请先升级入口服务器的 Agent。请保留原 Compose 项目、数据卷和手动配置的 `PANEL_APP_KEY`，不要直接替换为以下示例。详见[部署说明](deploy/README.md#panel-setup-and-upgrades)。

```yaml
services:
  panel:
    image: ghcr.io/senhao-xu/vps-node-panel:latest
    container_name: vps-node-panel
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - panel-data:/data

volumes:
  panel-data:
```

在同一目录下运行：

```sh
docker compose up -d
```

不用 Docker 时，可在任意带 systemd 的 Linux 主机（amd64/arm64，root 执行）上用一行命令把面板安装为 systemd 服务：

```sh
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh
```

脚本会下载最新 release、校验 SHA-256、把服务安装在 `/var/lib/panel` 下并等待健康检查通过。端口、无人值守创建管理员等选项写在 `sh` 前面（例如 `... | PANEL_PORT=8443 PANEL_ADMIN_PASSWORD='...' sh`）；同一条命令即可升级，`... | sh -s -- uninstall` 用于卸载。详见 [install-panel.sh](deploy/README.md#install-panelsh)。

1. 在本机打开 `http://localhost:8080` 或访问面板的 HTTPS 地址，填写管理员用户名、密码并确认密码。创建成功后自动登录控制台。
2. 点击 **添加服务器**，创建后自动生成 **Agent Key** 并跳转至 **Agent** 标签页。
3. 复制生成的 `docker run` 或二进制一键安装命令，在目标 VPS 上执行即可上线。二进制安装命令只有一行：`curl -fsSL https://<面板地址>/install-agent.sh | PANEL_URL=https://<面板地址> SERVER_ID=1 AGENT_KEY=<key> sh`。
4. 在服务器下添加协议节点并为用户分配授权。

## 从面板更新 Docker Agent

使用同一签名密钥构建的镜像时，在**服务器**页面勾选目标 VPS，点击**更新选中 Agent**，核对面板版本后确认。也可单台更新或更新全部可用服务器。每轮最多 5 台，切换时已有连接会中断；失败会取消本次尚未下发的任务。建议先试一台。

是否需要更新按 **Agent 代码**判断，而不是版本号：面板与 Agent 都内嵌 Agent 代码摘要（`deploy/agent-digest.sh`），只有摘要不同才会标记「版本不一致」并允许更新。面板发了版本而 Agent 代码没变时，运行中的 Agent 不会被标记也不会被要求更新；此时 Agent 镜像同样不会重新发布（agent 镜像只在 Agent 代码变化时构建）。

旧版容器需要用支持更新的镜像重建一次，保留原有 Agent Key、服务器 ID 和网络参数，使用 `--init --restart unless-stopped -v panel-agent-data:/data`。该卷只存放程序及更新状态。面板负责分发，节点不需要 Docker Socket 或访问 GitHub。更新的是容器内的 Agent，不会升级基础镜像。自行发布镜像前先配置 GitHub Actions Secret `AGENT_UPDATE_SEED`，见[发布与恢复说明](deploy/README.md#docker-agent-self-update)。

## 完整备份与恢复

进入 **设置 → 数据备份**，验证当前管理员密码并设置独立备份密码，下载 `.vnbak`。备份密码不能留空或全为空白，建议使用较长的随机密码。备份包含凭据和业务派生密钥，后者可能就是原 `PANEL_APP_KEY`。请将文件和密码分开保管；遗忘密码无法恢复。

在新面板先创建管理员，再上传备份、输入备份密码并预览。确认恢复将整体替换业务数据和业务设置，保留目标面板管理员及本机配置。恢复前自动副本位于数据库旁的 `backups/`，使用本次备份密码。详见[迁移和回退说明](deploy/README.md#full-backup-and-restore)。

## 本地开发

构建 Agent 和运行集成测试需要 Zig 0.14.1，用于静态链接 NaiveProxy 所需的 Cronet。将 `zig` 加入 `PATH`，或通过环境变量 `ZIG` 指定可执行文件的路径。

```sh
make build              # vet + test + 构建 panel 与 panel-agent
make ui                 # 构建 Vue 前端（web/dist）
make build-embed        # 将前端静态资源内嵌进 panel 二进制
make release             # 构建 panel 与 panel-agent 的 Linux release 包（dist/）
make test               # 运行 Go 单元测试
# 推送到 main 会自动发版：含 feat/fix 的推送会自动打下一个 vX.Y.Z tag
# （见 deploy/README.md#releases-and-version-tags）
```

## 更多文档

- 部署方式、systemd 服务、配置文件与环境变量说明：[`deploy/README.md`](deploy/README.md)
- HTTP 与 Agent API 契约文档：[`docs/api-contract.md`](docs/api-contract.md)
