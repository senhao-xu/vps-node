# Deploy

- `panel.service` / `panel-agent.service` — hardened systemd units (non-root users, `ProtectSystem=strict`). The agent unit grants `CAP_NET_BIND_SERVICE` so embedded sing-box can listen on ports ≤1024.
- `install-agent.sh` — idempotent agent installer (arch detection, release tarball download, config bootstrap, systemd enable). See the root README for usage.
- `release-agent` Makefile target builds linux amd64/arm64/386 tarballs containing `panel-agent`, `panel-agent.service` and `install-agent.sh`.

The panel embeds and serves `GET /install-agent.sh` in both UI and API-only binaries. Fresh installs require `PANEL_URL`, `SERVER_ID` and `AGENT_KEY`; existing config files are preserved. The default `PANEL_VERSION=latest` downloads `panel-agent-latest-linux-<arch>.tar.gz` from the project's latest GitHub Release. A pinned version such as `PANEL_VERSION=1.2.3` uses tag `v1.2.3`; `PANEL_DOWNLOAD_BASE` can override the asset directory for a mirror.

`.github/workflows/release.yml` publishes versioned and `latest` aliases for Linux amd64/arm64/386 when a `v*` tag is pushed. Binary installation requires these published assets. `make release-agent VERSION=1.2.3` builds the versioned archives locally with the correct target architecture.

`.github/workflows/docker.yml` publishes multi-arch Docker images (`linux/amd64` and `linux/arm64`) for both `vps-node-panel` and `vps-node-agent` to GHCR on `main` pushes and `v*` tags, so ARM64 hosts pull the default image tags automatically. For local cross-arch builds, pass `DOCKER_PLATFORM=linux/arm64` to `make docker-panel` or `make docker-agent` (cross-building the agent image requires QEMU `arm64` binfmt support for the target-platform `mtr` stage).

The panel scratch image includes the system CA bundle for verified HTTPS upstream subscriptions.

The agent embeds sing-box as a Go library and runs it in-process. There is **no external sing-box install, no config file under `/etc/sing-box`, and no reload helper**: the agent forces a config re-apply at startup and rebuilds the instance on every revision change. Agent builds must use `-tags with_quic,with_utls` (hysteria2 QUIC + VLESS Reality uTLS); the resulting binary is ~38 MB. `release-agent` and the agent Dockerfile already pass these tags.

Back-route detection probes carrier paths with the system `mtr` (`mtr --tcp --port 80 --report --report-cycles 5 --json <ip>`, raw sockets required). The agent Docker image bundles `mtr`/`mtr-packet` and `agent.docker-compose.yml` grants `cap_add: [NET_RAW]`; binary/systemd installs must install `mtr-tiny` (Debian) or `mtr` (RHEL) themselves. When `mtr` is missing, only back-route runs fail with an explanatory error — IP/unlock detection and node serving are unaffected.

Compose files:

- `docker-compose.yml` — panel only, builds the image locally (default).
- `docker-compose.ghcr.yml` — panel only, pulls the prebuilt image from GHCR (`ghcr.io/senhao-xu/vps-node-panel:latest`, override with `PANEL_IMAGE`); no local build.
- `agent.docker-compose.yml` — agent only, for node servers. Start the panel first, create a Server and generate its Agent Key, then run this on the node.
- `rebuild-dev.sh` — local dev helper that rebuilds both panel and agent images and restarts both containers while preserving the `panel-data` volume.

The panel is always started first: the Agent Key can only be issued by a running panel, so there is intentionally no one-shot panel+agent compose. Create the agent from the panel's Server detail page, which emits a ready-to-run install command.

Example configuration files:

- `panel.example.yaml` — copy to `panel.yaml` next to the panel binary (or configure via `PANEL_*` environment variables).
- `agent.example.yaml` — copy to `/etc/panel-agent/agent.yaml` (or configure via `AGENT_*` environment variables). Contains the full key reference and collection switches.

`app_key` is a 32-byte hex string that encrypts protocol secrets at rest. It is **optional**: when neither `PANEL_APP_KEY` nor yaml `app_key` is set, the panel generates one on first start and persists it in the database `settings` table (so the key then lives next to the data it protects). To manage it yourself:

```sh
openssl rand -hex 32
```

Never commit real `panel.yaml` / `agent.yaml`; both are git-ignored because they contain secrets.
