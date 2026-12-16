# Deploy

- `panel.service` / `panel-agent.service` — hardened systemd units (non-root users, `ProtectSystem=strict`). The agent unit grants `CAP_NET_BIND_SERVICE` so embedded sing-box can listen on ports ≤1024 and `CAP_NET_RAW` so the bundled `mtr` back-route probe can open raw sockets.
- `install-agent.sh` — idempotent agent installer (arch detection, release tarball download, config bootstrap, systemd enable). Usage below.
- `release-agent` Makefile target builds linux amd64/arm64/386 tarballs containing `panel-agent`, `panel-agent.service` and `install-agent.sh`.
- `rebuild-dev.sh` — local dev helper (not a compose file) that rebuilds both panel and agent images and restarts both containers while preserving the `panel-data` volume.

## Panel setup and upgrades

**Before starting a new panel**, restrict access to your IP until setup is complete. There is no verification code: whoever completes setup first becomes the administrator. Use HTTPS or a trusted local connection.

From `deploy/`, run `docker compose -f docker-compose.ghcr.yml up -d` for the prebuilt image or `docker compose up -d --build` to build locally. Neither requires an `.env` file. Open the panel, choose an administrator username and confirm your password. The panel signs you in automatically.

For unattended setup, provide `PANEL_ADMIN_PASSWORD` or YAML `admin.password` before first start. This skips the setup form and never changes an existing account. If you reuse an old `.env` with a fresh database and want web setup, remove only the `PANEL_ADMIN_PASSWORD` entry, including any old placeholder password.

**Upgrades:** Back up the database and keep the same Compose project name, `panel-data` volume, reverse proxy settings and any explicitly supplied `PANEL_APP_KEY` or YAML `app_key`. External keys are not automatically saved to the database. Dropping or changing one can make existing secrets unreadable. The minimal [quick start](../README.md#quick-start) does not forward overrides and is for new installations only.

This release initializes blank databases and opens complete **0033** databases only. Before changing versions, take a consistent SQLite backup (or stop the panel and copy the entire data volume), and save any external key separately. A nonempty database with an older, newer or incomplete schema is rejected, not upgraded or reset. If refused, go back to the matching panel version and original data. Do not edit `schema_migrations` or delete the volume to bypass the check.

## Full backup and restore

Use **Settings → Data backup** over HTTPS. Run a single panel process against the database. A `.vnbak` is an encrypted business snapshot, **not** a copy of the host, deployment configuration, administrator accounts or login sessions. Keep separate disaster-recovery copies of the database and any external storage key.

1. Export with your current administrator password and a separate, nonblank backup passphrase. Choose a long, random passphrase to protect the file against offline guessing. The file includes recoverable credentials and the business identity key, which can be the source `PANEL_APP_KEY` even if configured externally. Anyone with the file and passphrase can recover these secrets. Store them separately. There is no password recovery.
2. Initialize the destination administrator first. Upload only a trusted current-format file and enter its passphrase to preview. Check the source build, date and counts. Confirm within ten minutes using the destination administrator password. All destination business data and business settings are replaced. The destination administrator, local application key and deployment settings are retained. The imported identity is wrapped with the local key; keep that key across restarts. Do not run older binaries against a restored database.
3. Plan a maintenance window: other requests may receive `503` during replacement. Allow up to 1 GiB per encrypted file and 8 MiB per encoded row. Set reverse-proxy upload and timeout limits accordingly (the panel allows 15 minutes per operation). Reserve space for the upload, pre-restore copy, database and WAL. An oversized snapshot fails rather than dropping history.
4. The panel writes and verifies a private `before-restore-*.vnbak` next to the database under `backups/` (normally `/data/backups/` in Docker) **before** replacing rows. The passphrase is the same as for the file being restored. A failed copy stops the operation. To roll back a completed restore, copy this file out of the data volume and use the same preview and restore flow. Move copies to secure storage and remove unneeded ones manually.
5. Point the original subscription domain and Agent endpoint at the destination. Validate a subscription, Agent heartbeat and traffic totals before retiring the source. Online state, cached upstream content and pending probes are not transferred. Refresh external sources as needed. Subsequent writes on the original panel are not synchronized.

## Docker Agent self-update

**For operators**: deploy Panel and Agent images from the same trusted publisher. Check that the publisher enabled signing. Old Agents still serve traffic but cannot receive this command. Recreate each once with the new image, retaining the existing `AGENT_PANEL_URL`, `AGENT_SERVER_ID`, `AGENT_KEY`, networking and capabilities. Use the new Docker command on the Agent tab, or add `init: true`, `restart: unless-stopped` and an exclusive named volume at `/data` to your own Compose file before recreating it. Use one volume per Agent, writable and executable, never shared with Panel or other containers. Allow room for the active, rollback and temporary programs (about 150 MiB for current builds). No Docker socket, SSH credentials or extra listener is needed.

After the first heartbeat, select an eligible server on **Servers** and confirm the exact target. It is the running panel's build, **not necessarily newer**: main builds display a commit hash, release builds a tag. Try one server first. Only explicitly queued tasks run. The panel distributes its own signed gzip bundles over the existing authenticated API; use HTTPS in production and allow streamed downloads (roughly 16 MiB per server, with a three-minute client deadline). Each wave has up to five servers. On failure, other already-dispatched upgrades continue, unsent tasks in that batch are cancelled. Retry manually after checking connectivity, disk space and signing keys. Restarting Panel drops its queue and display history; already staged Agents recover independently. Wait for a new heartbeat and check actual versions before resubmitting.

Switching restarts the container and interrupts active connections. A failed download leaves the active process running. A crash or unconfirmed startup restores the last working binary on the next boot; a temporary watchdog terminates a hung trial after 120 seconds. The volume stores only signed executables and update bookkeeping. A confirmed volume version takes precedence even after replacing the Docker image. For emergency recovery or to change the signing key, recreate the Agent using a known-good image and a **fresh** update volume, keeping the original settings and old volume for recovery. Base dependencies, the image launcher and systemd installations still require a normal upgrade.

**For publishers**: generate a random 32-byte Ed25519 seed **once** (`openssl rand -base64 32`) in a secure session. Save it privately as the GitHub Actions repository secret `AGENT_UPDATE_SEED`; protect your release tags, default branch and workflow edits. Do not put it in source control, image build args, logs or runtime environment. Both matrix jobs derive the same public verification key. The panel build runs `make agent-updates` and includes signed Linux amd64/arm64 programs. Unsigned builds still run but disable self-update. Changing the secret breaks trust with installed Agents. A signing-key compromise requires new trusted images and fresh volumes, not an in-band update.

For a trusted local build, supply the seed via the environment for the signing step only. Use a short commit SHA or `vX.Y.Z` as `VERSION`:

```sh
VERSION=$(git rev-parse --short HEAD)
PUBLIC_KEY=$(go run ./cmd/sign-agent-update public)
make agent-updates VERSION="$VERSION" AGENT_UPDATE_PUBLIC_KEY="$PUBLIC_KEY"
unset AGENT_UPDATE_SEED
for name in panel agent; do
  docker build -f "deploy/Dockerfile.$name" --build-arg APP_VERSION="$VERSION" \
    --build-arg AGENT_UPDATE_PUBLIC_KEY="$PUBLIC_KEY" -t "vps-node-$name:latest" .
done
```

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

For optional overrides, set the variables in your shell or in `deploy/.env` before running Compose from this directory. Never commit `.env`.

Panel (`docker-compose.yml` / `docker-compose.ghcr.yml`):

| Variable | Default | Purpose |
| --- | --- | --- |
| `PANEL_ADMIN_PASSWORD` | unset | Set a strong password to create the administrator automatically on first start. |
| `PANEL_ADMIN_USER` | `admin` | Username for automated setup only. |
| `PANEL_APP_KEY` | auto-generated | 32-byte hex key encrypting protocol secrets at rest; leave empty to auto-generate on first boot and persist in the database volume. |
| `PANEL_PORT` | `8080` | Host port for the admin UI (the container always listens on 8080). |
| `PANEL_SECURE_COOKIES` | `false` | Set to `true` when serving the panel over HTTPS through a reverse proxy. |
| `PANEL_LOG_LEVEL` | `info` | Panel log level. |
| `APP_VERSION` | `dev` | Build revision for local builds. |
| `PANEL_IMAGE` | varies by file | Override the image pulled from GHCR or the tag for a local build. |

`PANEL_DB_PATH` and `PANEL_LISTEN` are fixed inside the container (`/data/panel.db` on the `/data` named volume, listening on `:8080`).

For binary deployments, `panel.example.yaml` → `panel.yaml` mirrors the `PANEL_*` settings. Environment variables take precedence. To trust specific reverse proxies for rate limiting, use YAML `trusted_proxies` or pass `PANEL_TRUSTED_PROXIES` (comma-separated proxy IPs or CIDRs) explicitly. The supplied Compose files do not forward this variable.

Agent (`agent.docker-compose.yml`; for the binary installer, see [install-agent.sh](#install-agentsh)):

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
