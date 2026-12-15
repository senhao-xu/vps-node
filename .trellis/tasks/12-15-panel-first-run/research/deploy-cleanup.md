# Research: Panel deployment cleanup

- Query: Which setup files/variables can be removed without breaking existing Docker, YAML or Agent installations?
- Scope: internal, repository evidence only; no runtime credentials or volumes inspected.
- Date: 2026-12-15

## Findings

| Files and evidence | Recommendation |
| --- | --- |
| `deploy/.env.example:4-37` mixes a known bootstrap password with Agent examples. Its copy instructions are at `README.md:29`, `README.zh-CN.md:29` and `deploy/README.md:35`. | Delete **only the tracked template**. Remove mandatory-copy instructions, update both embedded Compose examples and first-login steps. Keep advanced options and the three Agent Compose inputs in `deploy/README.md:53-66`; do not replace the template with another required file. |
| `deploy/docker-compose.ghcr.yml:3-20` pulls a prebuilt image and mandates a password. `deploy/docker-compose.yml:3-25` builds locally and defaults the password to `admin`. `deploy/Dockerfile.panel:41-45` already sets listen address, DB path, volume and healthcheck. | Keep both paths; drop duplicate `PANEL_LISTEN` and `PANEL_DB_PATH` entries and both password defaults/guards. Preserve `panel-data:/data`, project/service identity, port and image overrides, and local `APP_VERSION`. A minimal new-install README example need not contain `environment`. |
| `internal/config/config.go:172-224,258-287` reads defaults, YAML and nonempty env overrides. `internal/web/web.go:310-336` skips existing admins, bootstraps when a password is supplied, and currently suggests env setup otherwise. | In shipped templates explicitly forward only supported optional variables (`PANEL_ADMIN_USER`, `PANEL_ADMIN_PASSWORD`, `PANEL_APP_KEY`, `PANEL_SECURE_COOKIES`, `PANEL_LOG_LEVEL`), e.g. `PANEL_ADMIN_PASSWORD: "${PANEL_ADMIN_PASSWORD:-}"`. Empty values defer to Go/YAML. Replace the stale warning with setup guidance. Preserve TLS/Caddy documentation (`deploy/docker-compose.yml:53-54`). |
| `deploy/rebuild-dev.sh:31-48,61-71` uses optional `.env`, defaults the port and invokes the local Compose file. `Makefile:50,58-64` and `.github/workflows/docker.yml:20-22` use installer/service and Dockerfiles, not the template. | Keep dev tooling, Dockerfiles and installer. Keep `.gitignore:13-17` and `.dockerignore:17-20` exclusions. Do not touch real user files. |
| `deploy/agent.docker-compose.yml:12-19` requires `AGENT_PANEL_URL`, `AGENT_SERVER_ID`, `AGENT_KEY`. `deploy/panel.service:10`, `deploy/panel-agent.service:10` use YAML, documented with both examples at `deploy/README.md:74-79`. | Keep Agent, both services and both YAML examples. Distinguish installer variables `PANEL_URL`/`SERVER_ID` from Compose inputs (`deploy/README.md:13-19`). |

## Caveats / Not Found

- `internal/config/config.go:87-113,275-287`: explicitly supplied keys bypass database persistence. Never drop or change a previous `PANEL_APP_KEY`/YAML key; preserve the same Compose project and volume. Missing overrides can leave old data unreadable. `.env` interpolation alone does not forward variables when `environment` is removed. Avoid a blanket `env_file` that would expose unrelated Agent keys to Panel. An old `.env` with the template's placeholder password must be cleared of that entry for fresh web setup; do not erase other overrides.
- No verification code means the first successful submitter owns the panel. Warn **before** startup commands to restrict port access until setup completes, and use TLS or a trusted local connection. No automation dependency on `.env.example` found in repository build or release files; third-party scripts are unknown.
- Proposed verification (not run): render each Panel file with Docker Compose v2 and isolated empty then synthetic legacy env inputs, verify override forwarding and volume identity, confirm both new-install and preseeded first boot plus upgrade with encrypted fixtures, and confirm Agent still requires all three inputs. Do not render real secrets into output.
- Related specs: `.trellis/spec/backend/deploy-guidelines.md` (Docker, systemd, secrets, volumes), `.trellis/spec/backend/error-handling.md` (auth, secret handling). External references: none; Compose v2 baseline per `README.zh-CN.md:25`.

## Isolated Compose experiment

The main session tested a temporary single-service file with the five names above as the `environment` list, using `docker compose config` v5.8.0. With `--env-file /dev/null` all five were unset. With a synthetic project `.env` all five were resolved, `AGENT_KEY` was absent from the service, and an explicit shell log level overrode the file. This tests the shorthand only, not the future shipped files, Docker runtime or Compose v2. No existing `.env` or containers were used.
