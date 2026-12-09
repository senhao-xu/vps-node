# Add linux/arm64 multi-arch Docker support

## Goal

使 `vps-node-panel` 与 `vps-node-agent` 两个 Docker 镜像同时支持 `linux/amd64` 与 `linux/arm64` 双架构构建及 GHCR 多架构 Manifest 发布，使 ARM64 VPS / 服务器可直接通过现有 `docker compose -f deploy/docker-compose.ghcr.yml`、一键 `docker run` 命令或本地构建无缝运行面板与 Agent。

## Confirmed Facts

- **Agent 二进制发布已支持 ARM64**：[Makefile](file:///root/vps-node/Makefile#L42-L51)（`release-agent`）、[release.yml](file:///root/vps-node/.github/workflows/release.yml#L24-L26) 与 [install-agent.sh](file:///root/vps-node/deploy/install-agent.sh#L30-L35) 已覆盖 `amd64`、`arm64`（`aarch64|arm64`）与 `386`。
- **Docker CI 仅构建单架构**：[docker.yml](file:///root/vps-node/.github/workflows/docker.yml#L13-L55) 在 `ubuntu-latest` 上执行 `docker/build-push-action@v6`，未配置 `platforms` 与 QEMU，目前推送至 GHCR 的镜像仅含 `linux/amd64`。
- **Dockerfile 交叉编译尚未解耦构建宿主与目标架构**：
  - [Dockerfile.panel](file:///root/vps-node/deploy/Dockerfile.panel#L5-L33) 的 `ui`（`node:22-alpine`）和 `build`（`golang:${GO_VERSION}`）阶段未声明 `--platform=$BUILDPLATFORM`，多架构构建时会不必要地在 QEMU 下模拟运行 `npm ci`/`npm run build` 和 Go 编译器；Go 构建命令本身已使用 `CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH`。
  - [Dockerfile.agent](file:///root/vps-node/deploy/Dockerfile.agent#L5-L37) 的 `build` 阶段未声明 `--platform=$BUILDPLATFORM`；`mtr` 阶段（`debian:bookworm-slim`）安装 `mtr-tiny` 并通过 `ldd` 收集 `/usr/bin/mtr`、`/usr/bin/mtr-packet` 及其动态链接库，该阶段必须按 `$TARGETPLATFORM` 运行以产出匹配目标架构的 ELF 二进制与共享库。
- **Go 代码与依赖已兼容 `linux/arm64`**：`cmd/` 与 `internal/` 无架构特定 `unsafe` 或不兼容系统调用（唯一 `syscall.Statfs_t` 在 [metrics_linux.go](file:///root/vps-node/internal/agentruntime/metrics_linux.go#L163-L181)）；实测 `CGO_ENABLED=0 GOOS=linux GOARCH=arm64` 已可直接编译 `./cmd/panel`、`./cmd/panel-healthcheck` 和 `./cmd/agent`（`-tags with_quic,with_utls`），全部生成 `EM_AARCH64`（ELF64）可执行文件；`modernc.org/sqlite@v1.64.0` 原生包含 `sqlite_linux_arm64.go`。
- **现有部署入口无需改动镜像标签**：[docker-compose.ghcr.yml](file:///root/vps-node/deploy/docker-compose.ghcr.yml#L3) 与 [installCommands.ts](file:///root/vps-node/web/src/utils/installCommands.ts#L24-L34) 均拉取无架构后缀的 GHCR 标签（`:latest`），发布多架构 OCI Manifest Index 后 Docker 会按宿主机架构自动选择对应镜像。

## Requirements

### R1：优化 Dockerfile 多架构交叉编译

- **R1.1 Panel Dockerfile（[Dockerfile.panel](file:///root/vps-node/deploy/Dockerfile.panel)）**：
  - `ui` 阶段改为 `FROM --platform=$BUILDPLATFORM node:22-alpine AS ui`（前端产物为架构无关静态文件）。
  - `build` 阶段改为 `FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build`，保持 `CGO_ENABLED=0` 与 `GOOS=$TARGETOS GOARCH=$TARGETARCH` 交叉编译 `panel`（`-tags embed_ui`）和 `panel-healthcheck`。
  - 最终 `FROM scratch` 保持按 `$TARGETPLATFORM` 产出，复制目标架构二进制及架构无关的 `ca-certificates.crt`。
- **R1.2 Agent Dockerfile（[Dockerfile.agent](file:///root/vps-node/deploy/Dockerfile.agent)）**：
  - `build` 阶段改为 `FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build`，保持 `CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH` 与 `-tags with_quic,with_utls` 交叉编译 `panel-agent`。
  - `mtr` 阶段（`FROM debian:bookworm-slim AS mtr`）显式保持在 `$TARGETPLATFORM`（不可加 `--platform=$BUILDPLATFORM`），并补充注释说明原因，确保 `mtr`、`mtr-packet` 及其动态链接库（如 `arm64` 的 `/lib/ld-linux-aarch64.so.1` 与 `/lib/aarch64-linux-gnu/*.so*`）匹配目标镜像架构。
  - 最终 `FROM scratch` 保持按 `$TARGETPLATFORM` 产出。

### R2：GitHub Actions 多架构构建与推送

- **R2.1 启用多架构构建（[docker.yml](file:///root/vps-node/.github/workflows/docker.yml)）**：
  - 在 `Set up Docker Buildx` 之前新增 `docker/setup-qemu-action@v3`（限定 `platforms: arm64`），为 `agent` 的 `mtr` 目标架构阶段提供 `arm64` 仿真支持（对公有与私有仓库均可用，且无需拆分子任务手动合并 Manifest）。
  - 在 `docker/build-push-action@v6` 中配置 `platforms: linux/amd64,linux/arm64`，使推送到 `ghcr.io/<owner>/vps-node-panel` 与 `ghcr.io/<owner>/vps-node-agent` 的所有标签（`latest`、semver、sha）均包含 `linux/amd64` 与 `linux/arm64` 双架构 Manifest Index。
  - 保持现有触发条件（`main` 分支、`v*` 标签、`workflow_dispatch`）、权限与 GHA 缓存配置兼容多架构单次构建。

### R3：本地构建支持与部署文档同步

- **R3.1 Makefile 本地多架构支持（[Makefile](file:///root/vps-node/Makefile)）**：
  - `docker-panel` 与 `docker-agent` 默认行为保持不变（构建当前宿主机架构），新增可选变量 `DOCKER_PLATFORM`（如 `make docker-panel DOCKER_PLATFORM=linux/arm64`），设置时透传 `--platform $(DOCKER_PLATFORM)`。
- **R3.2 文档同步（[deploy/README.md](file:///root/vps-node/deploy/README.md)）**：
  - 说明 GHCR 预构建的 `vps-node-panel` 与 `vps-node-agent` 镜像支持 `linux/amd64` 与 `linux/arm64` 多架构自动拉取，以及本地指定目标架构构建方式。

## Out of Scope

- 32 位 ARM（`linux/arm/v7`、`linux/arm/v6`）的 Docker 镜像、Agent 二进制归档及 `install-agent.sh` 支持。
- 在 GitHub Release（`release.yml` / `Makefile`）中新增 `panel` 二进制预编译压缩包。
- 修改 `docker-compose.ghcr.yml`、`agent.docker-compose.yml` 或前端生成的 `docker run` 命令（多架构 Manifest 已自动透明适配）。
- 更改 CI 触发策略或引入自托管 / 付费 `ubuntu-24.04-arm` runner。

## Acceptance Criteria

- [x] [Dockerfile.panel](file:///root/vps-node/deploy/Dockerfile.panel) 的 `ui` 与 `build` 阶段使用 `FROM --platform=$BUILDPLATFORM`，且通过 `GOOS=$TARGETOS GOARCH=$TARGETARCH` 产出 `linux/amd64` 与 `linux/arm64` 目标镜像，无需 QEMU 即可交叉构建 `panel` 与 `panel-healthcheck`。
- [x] [Dockerfile.agent](file:///root/vps-node/deploy/Dockerfile.agent) 的 `build` 阶段使用 `FROM --platform=$BUILDPLATFORM` 交叉编译 `panel-agent`，`mtr` 阶段保持在 `$TARGETPLATFORM` 并附清晰注释说明其不可切换为 `$BUILDPLATFORM`。
- [x] [docker.yml](file:///root/vps-node/.github/workflows/docker.yml) 配置了 `docker/setup-qemu-action@v3`（`platforms: arm64`）与 `platforms: linux/amd64,linux/arm64`，YAML 语法与动作参数有效。
- [x] [Makefile](file:///root/vps-node/Makefile) 的 `docker-panel` 与 `docker-agent` 支持可选 `DOCKER_PLATFORM`，未设置时与原命令等价。
- [x] [deploy/README.md](file:///root/vps-node/deploy/README.md) 准确记录了 GHCR 镜像的 `linux/amd64` + `linux/arm64` 多架构支持。
- [x] 本地验证通过：`CGO_ENABLED=0 GOOS=linux GOARCH=arm64` 已成功编译 `panel`（标准与 `embed_ui`）、`panel-healthcheck` 和 `panel-agent`（`-tags with_quic,with_utls`）且 ELF 架构均为 `AArch64`；`go vet ./...`、`gofmt` 与 `deploy` 及除沙箱 `/` 0% 占用引发的预存 `TestMetricsCollectorSaneValues` 外的全部 Go 测试通过（当前沙箱无 Docker daemon，实际多架构容器镜像构建在 GitHub Actions 推送触发验证）。
