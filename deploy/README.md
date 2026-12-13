# Deploy

- `panel.service` / `panel-agent.service` — hardened systemd units (non-root users, `ProtectSystem=strict`). The agent unit grants `CAP_NET_BIND_SERVICE` so embedded sing-box can listen on ports ≤1024 and `CAP_NET_RAW` so the bundled `mtr` back-route probe can open raw sockets.
- `install-agent.sh` — idempotent agent installer (arch detection, release tarball download, config bootstrap, systemd enable). Usage below.
- `release-agent` Makefile target builds linux amd64/arm64/386 tarballs containing `panel-agent`, `panel-agent.service` and `install-agent.sh`.
- `rebuild-dev.sh` — local dev helper (not a compose file) that rebuilds both panel and agent images and restarts both containers while preserving the `panel-data` volume.

## install-agent.sh

Binary install on a node server (run as root; get `SERVER_ID` and `AGENT_KEY` from the panel's Server detail page):

```sh
PANEL_URL=https://panel.example.com \
SERVER_ID=1 \
AGENT_KEY=<agent key> \
sh install-agent.sh
```

The panel itself serves the installer at `GET /install-agent.sh`, which the UI's binary install command downloads and runs the same way. Fresh installs require `PANEL_URL`, `SERVER_ID` and `AGENT_KEY`; an existing `/etc/panel-agent/agent.yaml` is preserved, so re-runs are idempotent.

Installer environment variables:

- `PANEL_URL` — panel base URL the agent dials; use `https://` in production (TLS terminates at your reverse proxy). Required for a fresh install.
- `SERVER_ID` — server id shown in the panel. Required for a fresh install.
- `AGENT_KEY` — long-lived agent key generated on the Server detail page. Required for a fresh install.
- `PANEL_VERSION` — release tag to download: `latest` (default) fetches `panel-agent-latest-linux-<arch>.tar.gz` from the project's latest GitHub Release; a pinned version such as `1.2.3` uses tag `v1.2.3`.
- `PANEL_DOWNLOAD_BASE` — override the asset directory (e.g. a mirror).

`.github/workflows/release.yml` publishes versioned and `latest` aliases for Linux amd64/arm64/386 when a `v*` tag is pushed. Binary installation requires these published assets. `make release-agent VERSION=1.2.3` builds the versioned archives locally with the correct target architecture.

`.github/workflows/docker.yml` publishes multi-arch Docker images (`linux/amd64` and `linux/arm64`) for both `vps-node-panel` and `vps-node-agent` to GHCR on `main` pushes and `v*` tags, so ARM64 hosts pull the default image tags automatically. For local cross-arch builds, pass `DOCKER_PLATFORM=linux/arm64` to `make docker-panel` or `make docker-agent` (cross-building the agent image requires QEMU `arm64` binfmt support for the target-platform `mtr` stage).

## Environment variables

Copy `deploy/.env.example` to `deploy/.env` (auto-loaded by docker compose) and fill it in; never commit `.env` — it is git-ignored and docker-ignored.

Panel (`docker-compose.yml` / `docker-compose.ghcr.yml`):

| Variable | Default | Purpose |
| --- | --- | --- |
| `PANEL_ADMIN_PASSWORD` | *(required)* | Bootstrap admin password; required on first start (the ghcr compose hard-fails without it). |
| `PANEL_ADMIN_USER` | `admin` | Bootstrap admin username. |
| `PANEL_APP_KEY` | auto-generated | 32-byte hex key encrypting protocol secrets at rest; leave empty to auto-generate on first boot and persist in the database volume. |
| `PANEL_PORT` | `8080` | Host port for the admin UI (the container always listens on 8080). |
| `PANEL_LOG_LEVEL` | `info` | Panel log level. |
| `APP_VERSION` | `dev` | Git revision baked into the UI footer (CI passes the tag name / short SHA). |
| `PANEL_IMAGE` | built locally | Image override to pull a prebuilt panel image instead of building. |

`PANEL_DB_PATH` and `PANEL_LISTEN` are fixed inside the container (`/data/panel.db` on the `/data` named volume, listening on `:8080`).

YAML alternatives (`panel.example.yaml` → `panel.yaml`) mirror the `PANEL_*` variables; environment variables win over the yaml file.

Agent (`agent.docker-compose.yml` or `install-agent.sh`; start the panel first and create a Server so it can issue the key):

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENT_PANEL_URL` | *(required)* | Panel URL the agent dials; use `https://` in production. |
| `AGENT_SERVER_ID` | *(required)* | Server id shown in the panel. |
| `AGENT_KEY` | *(required)* | Long-lived agent key from the Server detail page. The agent is stateless, so this is the only identity to keep. |
| `AGENT_LOG_LEVEL` | `info` | Agent log level. |
| `NODE_PORT` | `8388` | Host port published for the first node (tcp+udp; compose only). |
| `AGENT_IMAGE` | `vps-node-agent:latest` | Image override for node deployments that pull a prebuilt image. |

YAML alternatives (`agent.example.yaml` → `/etc/panel-agent/agent.yaml`) contain the full key reference and collection switches.

The panel is always started first: the Agent Key can only be issued by a running panel, so there is intentionally no one-shot panel+agent compose. Create the agent from the panel's Server detail page, which emits a ready-to-run install command.

## Compose files

- `docker-compose.yml` — panel only, builds the image locally (default).
- `docker-compose.ghcr.yml` — panel only, pulls the prebuilt image from GHCR (`ghcr.io/senhao-xu/vps-node-panel:latest`, override with `PANEL_IMAGE`); no local build.
- `agent.docker-compose.yml` — agent only, for node servers. Start the panel first, create a Server and generate its Agent Key, then run this on the node.

Example configuration files:

- `panel.example.yaml` — copy to `panel.yaml` next to the panel binary (or configure via `PANEL_*` environment variables).
- `agent.example.yaml` — copy to `/etc/panel-agent/agent.yaml` (or configure via `AGENT_*` environment variables). Contains the full key reference and collection switches.

`app_key` is a 32-byte hex string that encrypts protocol secrets at rest. It is **optional**: when neither `PANEL_APP_KEY` nor yaml `app_key` is set, the panel generates one on first start and persists it in the database `settings` table (so the key then lives next to the data it protects). To manage it yourself:

```sh
openssl rand -hex 32
```

Never commit real `panel.yaml` / `agent.yaml`; both are git-ignored because they contain secrets.

The panel scratch image includes the system CA bundle for verified HTTPS upstream subscriptions.

The agent embeds sing-box as a Go library and runs it in-process. There is **no external sing-box install, no config file under `/etc/sing-box`, and no reload helper**: the agent forces a config re-apply at startup and rebuilds the instance on every revision change. Agent builds must use `-tags with_quic,with_utls,with_wireguard,with_gvisor` (hysteria2 QUIC + VLESS Reality uTLS + WARP-egress WireGuard tunnel with the userspace netstack); the resulting binary is ~43 MB. `release-agent` and the agent Dockerfile already pass these tags.

Back-route detection probes carrier paths with the system `mtr` (`mtr --tcp --port 80 --report --report-cycles 5 --json <ip>`, raw sockets required). The agent Docker image bundles `mtr`/`mtr-packet` and `agent.docker-compose.yml` grants `cap_add: [NET_RAW]`; the panel-emitted `docker run` command passes `--cap-add NET_RAW` for the same reason. Binary/systemd installs must install `mtr-tiny` (Debian) or `mtr` (RHEL) themselves; `panel-agent.service` grants `CAP_NET_RAW` so `mtr-packet` can open raw sockets (add it to your own unit's `CapabilityBoundingSet`/`AmbientCapabilities` if you use a custom one). When `mtr` is missing or the capability is absent, only back-route runs fail with an explanatory error — IP/unlock detection and node serving are unaffected.
