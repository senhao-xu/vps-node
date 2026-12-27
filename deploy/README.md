# Deploy

- `panel.service` / `panel-agent.service` — hardened systemd units (non-root users, `ProtectSystem=strict`). The agent unit grants `CAP_NET_BIND_SERVICE` so embedded sing-box can listen on ports ≤1024, `CAP_NET_RAW` so the bundled `mtr` back-route probe can open raw sockets, and `CAP_NET_ADMIN` so the agent can manage its own nftables table / iptables chain for HY2 port hopping.
- `install-panel.sh` — one-line panel installer for binary deployments (release download with checksum verification, systemd service, config bootstrap, health check with automatic rollback, `uninstall`). Usage below.
- `install-agent.sh` — idempotent agent installer (arch detection, release tarball download, config bootstrap, systemd enable). Usage below.
- `release` Makefile target builds the Linux release archives for both binaries, copies both installers next to them and writes one `SHA256SUMS`: `panel-<version>-linux-{amd64,arm64}.tar.gz` (with the web UI embedded) and `panel-agent-<version>-linux-{amd64,arm64,386}.tar.gz`. `release-panel` and `release-agent` build only their own.
- `agent-digest.sh` — prints the digest of everything compiled into panel-agent (its import graph plus `go.mod`/`go.sum`). Both binaries embed it: the panel reports an Agent as outdated — and only offers it a signed update — when its digest differs from the panel's, never merely because the version strings differ.
- `next-version.sh` — prints the next `X.Y.Z` for the commit at HEAD from the conventional commits since the latest tag; the **release tag** workflow uses it to tag releases automatically.
- `rebuild-dev.sh` — local dev helper (not a compose file) that rebuilds both panel and agent images and restarts both containers while preserving the `panel-data` volume.

## Releases and version tags

Nobody tags by hand: `.github/workflows/release-tag.yml` (release tag) does it after every push to `main`. It waits for the CI of that commit, then asks `deploy/next-version.sh` what the conventional commits since the latest `vX.Y.Z` tag call for:

| Commits since the last tag | Next version |
| --- | --- |
| a `BREAKING CHANGE:` footer or `type!:` | major (`2.0.0`); minor while the major is 0 |
| any `feat` | minor (`0.3.0`) |
| any `fix` or `perf` | patch (`0.3.1`) |
| only `docs`, `refactor`, `test`, `chore`, `ci`, `style`, `build`, ... | no tag |

The highest bump wins. A new tag starts the binary release and both Docker image builds for that tag, so the images also get their `X.Y.Z` tag (`latest` keeps following `main`). A failed CI run is retried once to absorb a flaky test; commits whose CI still fails are not tagged and are released together with the next green push. A CI run cancelled by a newer push is not a failure, the newer push releases both. A push that must not release uses a non-release commit type, and several release-worthy commits pushed together become one tag.

To override the automation, push a `v*` tag yourself: it triggers the same release and image workflows, and the next automatic tag continues from it.

## Docker images

Two workflows publish to GHCR and can be run by hand with **Run workflow**:

| Workflow | Image | Rebuilt when |
| --- | --- | --- |
| `docker.yml` (docker panel) | `vps-node-panel` | Every push to `main`, every `v*` tag. |
| `docker-agent.yml` (docker agent) | `vps-node-agent` | Only when the Agent code changes: `cmd/agent`, the packages compiled into it (`internal/agentclient`, `agentruntime`, `agentstate`, `agentupdate`, `config`, `kernel`, `logx`), `go.mod`/`go.sum`, `Dockerfile.agent`, `agent-go.sh` or the digest script. Test files do not count. Every `v*` tag still builds, so both images of a release carry the release version. |

So a panel-only release publishes no new agent image and never asks running Agents to update. The agent workflow's path list is exactly the input set of `deploy/agent-digest.sh`; `go test ./deploy` fails when the two drift apart. The agent image also bundles `mtr`, `iptables` (nft and legacy backends) and runtime libraries from its base images, which change without a source change: run **docker agent** manually after such an update (or bump `GO_VERSION` in `Dockerfile.agent`) to pick them up.

## install-panel.sh

Installs the panel binary as a systemd service on a Linux host with systemd (Debian, Ubuntu, RHEL-family, ...; amd64 or arm64). Run as root; the only requirements are `curl` or `wget` plus the base system tools:

```sh
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh
```

Options are environment variables placed in front of `sh`:

```sh
# custom port, administrator created at first start (no web setup form)
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | \
  PANEL_PORT=8443 PANEL_ADMIN_PASSWORD='<strong password>' sh
```

| Variable | Default | Purpose |
| --- | --- | --- |
| `PANEL_PORT` | `8080` | Listen port written to a fresh `/etc/panel/panel.yaml`. An existing config is never rewritten. |
| `PANEL_ADMIN_PASSWORD` | unset | Unattended first-run setup: the administrator is created at first start and the web form is skipped. Same rules as the form (8–72 bytes, nonblank). Fresh installs only. |
| `PANEL_ADMIN_USER` | `admin` | Username for the unattended setup. |
| `PANEL_SECURE_COOKIES` | `false` | Set `true` when a reverse proxy terminates HTTPS in front of the panel. |
| `PANEL_VERSION` | `latest` | Release tag to download: `latest` fetches `panel-latest-linux-<arch>.tar.gz` from the latest GitHub Release; `1.2.3` uses tag `v1.2.3`. |
| `PANEL_DOWNLOAD_BASE` | GitHub | Override the asset directory (e.g. a mirror). The script URL in the one-liner can be swapped the same way. |
| `PANEL_SHA256` | `SHA256SUMS` | Expected SHA-256 of the tarball; otherwise the installer verifies against `SHA256SUMS` from the same release. |

What one run does:

1. Downloads `panel-<version>-linux-<arch>.tar.gz` and verifies its SHA-256 against `SHA256SUMS` (or `PANEL_SHA256`). Nothing is changed before this succeeds.
2. Creates the system user `panel`, `/etc/panel` and `/var/lib/panel` (both `0700`, owned by `panel`), installs `/usr/local/bin/panel` and `/etc/systemd/system/panel.service`, writes `/etc/panel/panel.yaml` if absent, then enables and starts the service.
3. Waits up to 30 seconds for `GET http://127.0.0.1:<port>/healthz`. If the new release does not become healthy, the previous binary, unit and database are restored and the service is started again, and the installer only exits after the restored release answers the same health check. A failed first installation on a clean machine removes what it created, so a failed run never leaves a half-installed service.

To review the script before running it, download it first — the result is the same:

```sh
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh -o install-panel.sh
less install-panel.sh
PANEL_PORT=8080 sh install-panel.sh
```

**Upgrades** are the same command. The service is stopped first, the previous binary, unit and SQLite database (plus `-wal`/`-shm`) are copied to `/var/backups/panel/`, then the new release is installed and started. Config (`/etc/panel/panel.yaml`) and data (`/var/lib/panel`) are kept. Check that your database uses schema 0035 before upgrading.

**Uninstall** keeps configuration and data so a reinstall cannot lose the `app_key` and the database:

```sh
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh -s -- uninstall
# also remove /etc/panel, /var/lib/panel, /var/backups/panel and the panel user:
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh -s -- uninstall --purge
```

Files: binary `/usr/local/bin/panel`, config `/etc/panel/panel.yaml`, data `/var/lib/panel` (database, backups written by **Settings → Data backup**), pre-upgrade copies `/var/backups/panel/`. Logs: `journalctl -u panel -f`. Put a reverse proxy with HTTPS in front for production use and set `PANEL_SECURE_COOKIES=true`.

Binary panel installations do not include the signed Agent update bundles of the Docker image (`/agent-updates`), so **Update Agent** on the Servers page has nothing to distribute; upgrade Agents by re-running their install command.

## Panel setup and upgrades

**Before starting a new panel**, restrict access to your IP until setup is complete. There is no verification code: whoever completes setup first becomes the administrator. Use HTTPS or a trusted local connection.

From `deploy/`, run `docker compose -f docker-compose.ghcr.yml up -d` for the prebuilt image or `docker compose up -d --build` to build locally. Neither requires an `.env` file. Open the panel, choose an administrator username and confirm your password. The panel signs you in automatically.

For unattended setup, provide `PANEL_ADMIN_PASSWORD` or YAML `admin.password` before first start. This skips the setup form and never changes an existing account. If you reuse an old `.env` with a fresh database and want web setup, remove only the `PANEL_ADMIN_PASSWORD` entry, including any old placeholder password.

**Upgrades:** Back up the database and keep the same Compose project name, `panel-data` volume, reverse proxy settings and any explicitly supplied `PANEL_APP_KEY` or YAML `app_key`. External keys are not automatically saved to the database. Dropping or changing one can make existing secrets unreadable. The minimal [quick start](../README.md#quick-start) does not forward overrides and is for new installations only.

This build automatically adds local `server_samples` and `node_tests` tables to an intact 0035 database. Portable backups still use 0035. Restore clears monitoring history, test results and schedules and switches public status off. Older builds with strict schema checks reject the added tables. To roll back, use the pre-upgrade database with its matching binary. Upgrade the Agent on each server for confirmed proxy shutdown, live controls and speed tests.

This release initializes blank databases at **0035**. Existing databases and backup snapshots must use schema **0035**. Before changing versions, take a consistent SQLite backup (or stop the panel and copy the entire data volume), and save any external key separately. The panel rejects incomplete schemas and other versions. If refused, go back to the matching panel version and original data. Do not edit `schema_migrations` or delete the volume to bypass the check.

## Full backup and restore

Use **Settings → Data backup** over HTTPS. Run a single panel process against the database. A `.vnbak` is an encrypted business snapshot, **not** a copy of the host, deployment configuration, administrator accounts or login sessions. Keep separate disaster-recovery copies of the database and any external storage key.

1. Export with your current administrator password and a separate, nonblank backup passphrase. Choose a long, random passphrase to protect the file against offline guessing. The file includes recoverable credentials and the business identity key, which can be the source `PANEL_APP_KEY` even if configured externally. Anyone with the file and passphrase can recover these secrets. Store them separately. There is no password recovery.
2. Initialize the destination administrator first. Upload only a trusted current-format file and enter its passphrase to preview. Check the source build, date and counts. Confirm within ten minutes using the destination administrator password. All destination business data and business settings are replaced. The destination administrator, local application key and deployment settings are retained. The imported identity is wrapped with the local key; keep that key across restarts. Do not run older binaries against a restored database.
3. Plan a maintenance window: other requests may receive `503` during replacement. Allow up to 1 GiB per encrypted file and 8 MiB per encoded row. Set reverse-proxy upload and timeout limits accordingly (the panel allows 15 minutes per operation). For Nginx, set `client_max_body_size 1024m;`, `proxy_request_buffering off;`, `proxy_read_timeout 900s;`, and `proxy_send_timeout 900s;` (Nginx defaults to `1m`, which triggers HTTP `413` on backups over 1 MiB; Cloudflare Free/Pro also caps single uploads at 100 MiB). Reserve space for the upload, pre-restore copy, database and WAL. An oversized snapshot fails rather than dropping history.
4. The panel writes and verifies a private `before-restore-*.vnbak` next to the database under `backups/` (normally `/data/backups/` in Docker) **before** replacing rows. The passphrase is the same as for the file being restored. A failed copy stops the operation. To roll back a completed restore, download this file from **Settings → Data backup** (or copy it out of the data volume) and use the same preview and restore flow. Move copies to secure storage and remove unneeded ones from the panel or disk.
5. Point the original subscription domain and Agent endpoint at the destination. Validate a subscription, Agent heartbeat and traffic totals before retiring the source. Online state, cached upstream content and pending probes are not transferred. Refresh external sources as needed. Subsequent writes on the original panel are not synchronized.

## Docker Agent self-update

**For operators**: deploy Panel and Agent images from the same trusted publisher. Check that the publisher enabled signing. Old Agents still serve traffic but cannot receive this command. Recreate each once with the new image, retaining the existing `AGENT_PANEL_URL`, `AGENT_SERVER_ID`, `AGENT_KEY`, networking and capabilities. Use the new Docker command on the Agent tab, or add `init: true`, `restart: unless-stopped` and an exclusive named volume at `/data` to your own Compose file before recreating it. Use one volume per Agent, writable and executable, never shared with Panel or other containers. Allow room for the active, rollback and temporary programs (about 150 MiB for current builds). No Docker socket, SSH credentials or extra listener is needed.

Whether an Agent needs this is decided by Agent code, not by version strings: both binaries embed the digest printed by `deploy/agent-digest.sh`, the Agent reports it with every heartbeat, and only a difference makes the server show **版本不一致** and the Agent eligible for an update. After a panel release whose Agent code did not change, Agents keep their own (older) version string, show no warning and are left alone; the same digest keeps the agent image workflow from publishing a new image for such a release.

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

Binary install on a node server (root, Linux with systemd). In the panel, open the Server detail page, generate the Agent Key and copy the **Binary install** command. It is a single line that pipes the installer the panel itself serves into a root shell; the credentials travel as environment variables in front of `sh`, so they never show up in process arguments:

```sh
curl -fsSL https://panel.example.com/install-agent.sh | \
  PANEL_URL=https://panel.example.com SERVER_ID=1 AGENT_KEY=<agent key> sh
```

The panel serves the installer at `GET /install-agent.sh`, so the node only needs to reach the panel. To review the script first, download it and run it the same way (`curl -fsSL .../install-agent.sh -o install-agent.sh`, then the same variables in front of `sh install-agent.sh`). Fresh installs require `PANEL_URL`, `SERVER_ID` and `AGENT_KEY`; an existing `/etc/panel-agent/agent.yaml` is preserved, so the same command reinstalls, repairs or upgrades and re-runs are idempotent. The uninstall commands are listed below the install command in the panel.

Installer environment variables:

- `PANEL_URL` — panel base URL the agent dials; use `https://` in production (TLS terminates at your reverse proxy). Required for a fresh install.
- `SERVER_ID` — server id shown in the panel. Required for a fresh install.
- `AGENT_KEY` — long-lived agent key generated on the Server detail page. Required for a fresh install.
- `PANEL_VERSION` — release tag to download: `latest` (default) fetches `panel-agent-latest-linux-<arch>.tar.gz` from the project's latest GitHub Release; a pinned version such as `1.2.3` uses tag `v1.2.3`.
- `PANEL_DOWNLOAD_BASE` — override the asset directory (e.g. a mirror).

`.github/workflows/release.yml` publishes versioned archives and `latest` aliases for Linux amd64/arm64/386 Agents and amd64/arm64 Panels, both standalone installers and a `SHA256SUMS` whenever a `v*` tag is pushed. Binary installation requires these published assets; the scripts in a release always match the archives next to them. `make release VERSION=1.2.3` builds the same archives locally (`AGENT_RELEASE_ARCHES` / `PANEL_RELEASE_ARCHES` narrow the matrix); to install from such a directory instead of GitHub, point the one-line command at it and pin the version: `curl -fsSL <mirror>/install-panel.sh | PANEL_DOWNLOAD_BASE=<mirror> PANEL_VERSION=1.2.3 sh`.

`.github/workflows/docker.yml` (panel) and `.github/workflows/docker-agent.yml` (agent) publish multi-arch Docker images (`linux/amd64` and `linux/arm64`) to GHCR (see [Docker images](#docker-images) for when each one runs), so ARM64 hosts pull the default image tags automatically. For local cross-arch builds, pass `DOCKER_PLATFORM=linux/arm64` to `make docker-panel` or `make docker-agent` (cross-building the agent image requires QEMU `arm64` binfmt support for the target-platform `runtime` stage).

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

The Agent embeds sing-box and rebuilds its instance on startup and on each configuration revision. Update the entry server's Agent before selecting a managed or custom NaiveProxy exit. NaiveProxy uses a trusted TLS certificate and supports HTTPS over TCP or QUIC over UDP. The panel distributes it through share links and general subscriptions, and omits it from Clash Meta exports.

For local Linux Agent builds and `make test-integration`, install Zig 0.14.1 on `PATH` or set `ZIG` to its executable path. The Makefile and Agent Dockerfile use `deploy/agent-go.sh` to link Cronet statically with musl for a single-file Agent. The release build uses `with_quic,with_utls,with_wireguard,with_gvisor,with_naive_outbound,with_musl,netgo,osusergo`. The Docker build and release workflows install Zig automatically.

## HY2 port hopping

When a Hysteria 2 node has port hopping enabled, the Agent forwards the configured UDP range to the node's listen port through the host firewall, so clients can hop across the range while sing-box keeps listening on a single port. The Agent picks the backend itself: native nftables over Netlink when the kernel supports it, otherwise `iptables`/`ip6tables` (it prefers whichever of the nft or legacy flavour the host already uses and never runs `update-alternatives` or changes the system default). It only ever touches its own table/chain, reconciles it on every config revision and on start, and reports the result on the Server detail page.

Requirements, all satisfied by the shipped deployment files:

- **Capability**: `CAP_NET_ADMIN` (`--cap-add NET_ADMIN` for Docker, `AmbientCapabilities=` in the unit). Without it the Agent reports a permission error for port hopping and everything else keeps working.
- **Network**: `network_mode: host` for Docker. Port hopping forwards traffic that arrives on the host, so a bridge-network container cannot receive it.
- **Binaries**: the Docker image bundles `iptables`, `iptables-legacy`, `ip6tables`, `ip6tables-legacy` and every `*-restore` from the Debian `iptables` package, the xtables extensions needed to read existing NAT rules, and `/etc/protocols` for `iptables-restore`. On Debian Bookworm amd64 these tools and their additional libraries add about 2.7 MB to the `scratch` image (about 0.6 MB gzipped). The binary installer requires the distribution's default `iptables`, `ip6tables` and their restore helpers, and installs the package only when one is missing.
- **`/run/xtables.lock`** (systemd only): `iptables-legacy` takes an `flock` on this file before changing rules. The service runs as the unprivileged `panel-agent` user, so the installer creates the lock as `root:panel-agent 0660` and installs a `tmpfiles.d` entry that recreates it on every boot, because `/run` is a tmpfs. The nft backend does not use the lock.

**Upgrading existing deployments.** Older Agent images lack the iptables binaries and older units lack `CAP_NET_ADMIN`; both must be refreshed once, re-running the regular install command is enough:

- Docker: re-run the **Docker install** command from the Server detail page (it removes the old container and image first). If you keep your own Compose file, add `cap_add: [NET_ADMIN]` and `network_mode: host` and recreate the container; a container created from an old image keeps the old binaries until it is recreated. Agents updated through the in-panel **Update Agent** flow alone still need this one-time recreate, because that flow replaces the Agent program inside the volume and leaves the image's base binaries and container capabilities as they were.
- systemd: re-run the **Binary install** command. It installs the new unit (`CAP_NET_ADMIN`), installs `iptables` when missing and prepares the lock file. If you use a custom unit, add `CAP_NET_ADMIN` to `CapabilityBoundingSet`/`AmbientCapabilities` yourself and make sure `/run/xtables.lock` is writable by the service user.

The Agent skips a hopping range that overlaps a fixed UDP listener, including one inside
`ip_local_port_range`. On hosts where socket diagnostics are unavailable, the Agent uses
`/proc/net/udp` and `/proc/net/udp6` and treats every unconnected UDP socket as occupied.
On these hosts, choose a range outside the ephemeral port range to avoid temporary conflicts.

Cloud security groups still need the UDP range opened; the Agent only manages the host firewall.

Back-route detection probes carrier paths with the system `mtr` (`mtr --tcp --port 80 --report --report-cycles 5 --json <ip>`, raw sockets required). The agent Docker image bundles `mtr`/`mtr-packet` and `agent.docker-compose.yml` grants `cap_add: [NET_RAW, NET_ADMIN]`; the panel-emitted `docker run` command passes `--cap-add NET_RAW --cap-add NET_ADMIN` for the same reason. Binary/systemd installs must install `mtr-tiny` (Debian) or `mtr` (RHEL) themselves; `panel-agent.service` grants `CAP_NET_RAW` so `mtr-packet` can open raw sockets (add it to your own unit's `CapabilityBoundingSet`/`AmbientCapabilities` if you use a custom one). When `mtr` is missing or the capability is absent, only back-route runs fail with an explanatory error — IP/unlock detection and node serving are unaffected.
