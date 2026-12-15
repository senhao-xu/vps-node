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
- **多协议与链式出口** — 支持 Shadowsocks 2022、VLESS Reality、Hysteria2、AnyTLS、Snell v6（多用户）、SOCKS5、HTTP(S)，并支持自定义节点/订阅源及链式代理转发。
- **用户与订阅分发** — 支持流量配额、有效期、限速、设备数限制、细粒度节点授权，以及 Clash Meta（YAML）与通用 Base64 分享链接两种订阅导出（Sing-box、Shadowrocket、v2rayN 等客户端均可导入同一订阅地址；自定义来源节点会按格式自动重编码，仅面板不支持的上游代理类型仍只出现在 Clash 格式中）。
- **监控统计与账单** — 实时 CPU/内存/磁盘心跳、全局/单服务器/用户流量趋势图、在线设备、携带逐连接字节数的访问记录与按站点聚合的流量统计（热门站点可按次数或流量排序），以及服务器费用周期与月流量统计。
- **线路质量检测** — 由面板按需触发 Agent 侧探测：IP 质量（4 数据源归属地与 ASN）、流媒体与 AI 服务解锁（Netflix / Disney+ / YouTube Premium / ChatGPT / Claude / Gemini）、三网回程路由识别（mtr TCP 探测 + Team Cymru/DoH 批量 ASN 解析：CN2 GIA / CTGGIA / 163、9929 / 4837 / 10099、CMIN2 / CMI Basic / CMI；不可见路径标记为「回程不可见」）。

## 快速开始

需要 Docker 与 Docker Compose v2：

```sh
cd deploy
cp .env.example .env                             # 设置 PANEL_ADMIN_PASSWORD（必填）
docker compose -f docker-compose.ghcr.yml up -d  # 或本地构建：docker compose up -d --build
```

```yaml
services:
  panel:
    image: ${PANEL_IMAGE:-ghcr.io/senhao-xu/vps-node-panel:latest}
    container_name: vps-node-panel
    restart: unless-stopped
    ports:
      - "${PANEL_PORT:-8080}:8080"
    environment:
      PANEL_LISTEN: ":8080"
      PANEL_DB_PATH: /data/panel.db
      PANEL_APP_KEY: "${PANEL_APP_KEY:-}"
      PANEL_ADMIN_USER: ${PANEL_ADMIN_USER:-admin}
      PANEL_ADMIN_PASSWORD: "${PANEL_ADMIN_PASSWORD:?set PANEL_ADMIN_PASSWORD}"
      PANEL_SECURE_COOKIES: "${PANEL_SECURE_COOKIES:-false}"
      PANEL_LOG_LEVEL: ${PANEL_LOG_LEVEL:-info}
    volumes:
      - panel-data:/data

volumes:
  panel-data:
```

启动面板后按步骤接入节点服务器：

1. 访问 `http://localhost:8080` 登录控制台。
2. 点击 **添加服务器**，创建后自动生成 **Agent Key** 并跳转至 **Agent** 标签页。
3. 复制生成的 `docker run` 或二进制一键安装命令，在目标 VPS 上执行即可上线。
4. 在服务器下添加协议节点并为用户分配授权。

## 本地开发

```sh
make build              # vet + test + 构建 panel 与 panel-agent
make ui                 # 构建 Vue 前端（web/dist）
make build-embed        # 将前端静态资源内嵌进 panel 二进制
make test               # 运行 Go 单元测试
```

## 更多文档

- 部署方式、systemd 服务、配置文件与环境变量说明：[`deploy/README.md`](deploy/README.md)
- HTTP 与 Agent API 契约文档：[`docs/api-contract.md`](docs/api-contract.md)
