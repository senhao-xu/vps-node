# vps-node

English | [简体中文](README.zh-CN.md)

A lightweight, self-hosted multi-node proxy management panel built with **Go**, **SQLite**, **Vue 3**, and an in-process embedded **sing-box** agent.

```text
Browser ──▶ Panel (Web UI + REST API + SQLite)
                  ▲
                  │ REST polling + Agent Bearer Token
                  ▼
            Agent (1 per VPS) ──▶ Embedded sing-box (multi-protocol inbounds)
```

## Features

- **Panel + Stateless Agent** — Single-binary Panel as the single source of truth; each VPS runs one lightweight Agent with embedded `sing-box` (no external sing-box installation or manual config files).
- **Multi-Protocol Nodes** — Shadowsocks 2022, VLESS (TCP, WebSocket, gRPC, HTTPUpgrade), Trojan, VMess, NaiveProxy, Hysteria2, AnyTLS, Snell v6 (multi-user), SOCKS5, and HTTP(S), plus custom upstream nodes/subscriptions and chain-exit forwarding. NaiveProxy uses share links and general subscriptions. Clash Meta exports omit NaiveProxy.
- **Users & Subscriptions** — Traffic quotas, expiry schedules, speed/device limits, per-node authorization, and one-click subscription export (Clash Meta YAML or generic Base64 share links; Sing-box, Shadowrocket, and v2rayN import the same URL — custom-source entries are re-encoded per format, except upstream proxies of types the panel does not understand, which stay Clash-only).
- **Telemetry & Billing** — Real-time CPU/memory/disk heartbeats, global/server/user traffic trend charts, online device tracking, per-connection visit logs with per-site traffic stats (top hosts by count or bytes), and server billing with monthly bandwidth accounting.
- **Line Detections** — On-demand Agent probes for IP quality (4 geo/ASN sources), streaming & AI unlock (Netflix, Disney+, YouTube Premium, ChatGPT, Claude, Gemini), and carrier back-route analysis (mtr TCP probes + Team Cymru/DoH batch ASN resolution: CN2 GIA / CTGGIA / 163, 9929 / 4837 / 10099, CMIN2 / CMI Basic / CMI; invisible paths are marked as such).

## Operations and monitoring

- Upgrade the Agent to enable live connection management, link rates, speed tests and confirmed shutdown. Disabling a server stops its proxy while the Agent keeps sending heartbeats. Re-enabling it requests a full configuration.
- Open `/connections` or a server, node or user detail page to inspect and disconnect sessions. Details cover the newest 1,000 connections per server. Totals include all tracked connections.
- Server monitoring shows one hour, one day or seven days of history with heartbeat availability and outages. Node details support authorization, traffic history and manual or scheduled 4 MiB Cloudflare downloads through the node's routing policy. ICMP loss measures the server's direct path.
- The public `/status` page defaults to off. Review server names and visibility before enabling it in Settings.

## Quick Start

For a **new installation**, save the following as `compose.yaml`. You only need Docker and Docker Compose v2, not a repository checkout or an `.env` file.

> **Before starting**, restrict access to your IP until setup is complete. The first person to submit the form becomes the administrator without a verification code. Use HTTPS or a trusted local connection.
>
> **Upgrading?** This release requires schema 0035 for existing databases and backups. Update the Agent on each entry server before using a NaiveProxy exit. Keep your existing Compose project, data volume and any custom `PANEL_APP_KEY` instead of switching to this example. See the [deployment guide](deploy/README.md#panel-setup-and-upgrades).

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

Run this in the same directory:

```sh
docker compose up -d
```

Without Docker, install the panel binary as a systemd service with one command on any Linux host with systemd (amd64/arm64, run as root):

```sh
curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh
```

It downloads the latest release, verifies its checksum, installs the service under `/var/lib/panel` and waits until the panel answers its health check. Options such as a different port or an unattended administrator go in front of `sh` (for example `... | PANEL_PORT=8443 PANEL_ADMIN_PASSWORD='...' sh`); the same command upgrades, and `... | sh -s -- uninstall` removes it. See [install-panel.sh](deploy/README.md#install-panelsh).

1. Open `http://localhost:8080` locally or your panel's HTTPS URL. Choose an administrator username and confirm your password. The panel signs you in automatically.
2. Click **Add Server** — the panel generates an **Agent Key** and takes you to the **Agent** tab.
3. Copy the ready-to-run `docker run` or binary install command and execute it on your VPS. The binary install command is a single line: `curl -fsSL https://<panel>/install-agent.sh | PANEL_URL=https://<panel> SERVER_ID=1 AGENT_KEY=<key> sh`.
4. Add protocol nodes to the server and authorize users.

For [signed Docker Agent updates](deploy/README.md#docker-agent-self-update), select servers and confirm **Update Agent** on the Servers page. Existing containers need a one-time rebuild with a signing-enabled image, `--init --restart unless-stopped` and a private `panel-agent-data:/data` volume. Updates change the Agent program, not the base image, and interrupt existing connections during restart. An Agent only counts as outdated when its code differs from the panel's (compared by Agent code digest), so a panel release without Agent changes neither flags nor updates running Agents, and the agent image is published only when the Agent code changes.

## Full backup and restore

Use **Settings → Data backup** to export an encrypted `.vnbak` with a separate passphrase. The file contains credentials and a business identity key that can equal the original `PANEL_APP_KEY`. Store the file and passphrase separately. After initializing the destination administrator, preview and confirm the restore. Business data is replaced, while the destination administrator and deployment configuration stay local. See [migration and rollback](deploy/README.md#full-backup-and-restore).

## Development

Agent builds and integration tests use Zig 0.14.1 to statically link Cronet for NaiveProxy. Put `zig` on `PATH` or set `ZIG` to its executable path.

```sh
make build              # vet + test + build panel & panel-agent
make ui                 # build Vue frontend (web/dist)
make build-embed        # build panel binary with embedded UI
make release             # Linux release archives for panel & panel-agent (dist/)
make test               # run Go unit tests
# Pushes to main are released automatically: feat/fix commits create the next
# vX.Y.Z tag (deploy/README.md#releases-and-version-tags)
```

## Documentation

- Deployment, systemd units, configuration & environment variables: [`deploy/README.md`](deploy/README.md)
- HTTP & Agent API contract: [`docs/api-contract.md`](docs/api-contract.md)
