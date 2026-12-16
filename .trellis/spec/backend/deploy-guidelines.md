# Deployment Guidelines

> Docker + systemd deployment conventions and container gotchas.

---

## Docker (deploy/)

- Panel image: multi-stage (`FROM --platform=$BUILDPLATFORM` for `node:22-alpine` UI build and `golang` `CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH` build → `scratch`); SQLite lives on the `/data` named volume; HEALTHCHECK uses the `cmd/panel-healthcheck` helper (scratch has no curl/wget).
- Agent image: `cmd/agent` built with `-tags with_quic,with_utls` (embedded sing-box as a Go library, pinned in `go.mod`), CGO off (`FROM --platform=$BUILDPLATFORM golang` with `GOOS=$TARGETOS GOARCH=$TARGETARCH`), plus a target-platform `debian:bookworm-slim AS mtr` stage that bundles `mtr`/`mtr-packet` and shared libs into `scratch` alongside CA certs. No external sing-box binary, config file, reload helper, or `SINGBOX_*` build args. Bump the embedded version with `go get github.com/sagernet/sing-box@<version> && go mod tidy`.
- Multi-arch builds (`linux/amd64,linux/arm64`): `.github/workflows/docker.yml` sets up `docker/setup-qemu-action@v3` (`platforms: arm64`, only needed by the agent's target-platform `mtr` stage — the panel builds are fully cross-compiled on `$BUILDPLATFORM`) and builds both platforms in a single `docker/build-push-action@v6` step. **Do not** add `--platform=$BUILDPLATFORM` to `Dockerfile.agent`'s `mtr` stage — `mtr`, `mtr-packet`, and their `ldd`-collected shared libraries must match `$TARGETPLATFORM` or `arm64` containers will fail to exec `mtr` (exec format error). Local cross-arch builds accept `make docker-panel DOCKER_PLATFORM=linux/arm64` / `make docker-agent DOCKER_PLATFORM=linux/arm64`.
- Declare `ARG TARGETOS` / `ARG TARGETARCH` **after** the `go mod download` layer in both Dockerfiles: keeping those layers architecture-independent lets one `go mod download` cache layer serve all target platforms. `ARG APP_VERSION` may stay at the top of the panel `ui` stage; CI passes it as `APP_VERSION` (tag name on `v*` pushes, short SHA on branch pushes).
- `deploy/rebuild-dev.sh` (dev helper) must build both images **before** `docker rm -f`, and start the agent only after the panel passes its healthcheck and an HTTP probe — otherwise a failed build kills a running stack, or the agent's first config fetch hits a not-yet-listening panel and enters the retry loop. Run the agent container with `--init` (same as `agent.docker-compose.yml`) so `mtr-packet` cannot linger as a zombie.
- Secrets never baked into images: config/tokens via env (`.env` file, gitignored + dockerignored) or mounted yaml. `.dockerignore` must cover `*.yaml` with tokens, `.env.*`, `*.db*`, `.git`, `.trellis`.
- Panel Compose has no required variables. Only the separate Agent Compose requires `AGENT_PANEL_URL`, `AGENT_SERVER_ID` and `AGENT_KEY`; generate the key on the Server detail page first.
- Agent business state remains stateless: no `AGENT_STATE_PATH`, no writable state dir in the systemd unit. The Docker-only `/data` update volume contains no identity, credentials, configuration, applied revision or sequence numbers. Resume points and identity are panel-owned.

## Container Process Model

- The agent embeds sing-box in-process. Use Docker `--init` or Compose `init: true` for child reaping and trial watchdog support. There is no resident supervisor.
- Applying a new revision stops the previous `box.Box` and starts a fresh one under a mutex; a failed start keeps the last applied revision and retries on the next sync (reported via heartbeat `last_apply_error`).
- The embedded instance binds node listen ports directly, so the systemd unit needs `CAP_NET_BIND_SERVICE` for ports ≤1024.

## Scenario: Signed Docker Agent upgrades

1. **Scope:** Linux amd64/arm64, Docker image launcher plus a private executable mount at `/data`. Keep `--init --restart unless-stopped`. Never give the Agent Docker socket access.
2. **Signatures:** `make agent-updates VERSION=... AGENT_UPDATE_PUBLIC_KEY=...` uses `AGENT_UPDATE_SEED` only at build time. `POST /api/servers/agent-updates` takes `{ids,target_version}`. The heartbeat carries optional `update_arch`, `update_status` and `update`; the Agent fetches `GET /api/agent/update/{taskID}` with its own credentials.
3. **Contracts:** Only the signed running Panel build is offered. Sign `Manifest.Message()` (including protocol, OS, exact version, architecture, expanded size and SHA-256) with Ed25519. Stream one bounded gzip member. Check the signature and executable hash again before exec. The active volume version overrides the image until a clean volume is used. Preserve graceful shutdown accounting.
4. **Validation/errors:** No trusted key or no mount → no capability. Missing bundle → not eligible. Admin submission `422` invalid IDs, `409` changed target/no eligible servers. Foreign downloads `404`. Up to five per wave, ten minutes; failure cancels undispatched tasks for that submission. Pending tasks are never backed up.
5. **Good/base/bad:** Confirm after authenticated heartbeat plus initial kernel apply (revision zero may be empty). Unchanged version does nothing. Unsupported or corrupt packages must never replace the current program. Mark a trial before exec; restart an unconfirmed trial into the fallback, including after 120s watchdog timeout.
6. **Tests:** Run `go test -race ./internal/agentupdate ./internal/agentclient ./internal/agentruntime ./internal/web`, UI tests, signed Docker switch/restart and timeout rollback. Check that no watchdog survives confirmation.
7. **Wrong vs correct:** Never run a server-provided command or fetch an arbitrary URL. Bind the task to an authenticated server, use the fixed panel route and require a locally trusted signature.

## Operations

- Upgrade = rebuild/pull image + recreate container; data survives via named volumes (SQLite verified across recreate).
- Panel TLS terminates at a reverse proxy (Caddy example in `deploy/docker-compose.yml` comments); panel itself serves plain HTTP on 8080.
- The embedded sing-box version is pinned in `go.mod`; README figures (binary size ~38 MB, tags) must match the build.
- systemd remains a parallel first-class path (`deploy/*.service` + `install-agent.sh`); selection guidance in README.

## Scenario: First-run administrator setup

### 1. Scope / Trigger

Changes to Panel startup, Compose, login, or initial admin creation. The first successful caller owns an unconfigured panel. Both quick starts must explain **before startup** how to restrict access until setup completes. Same-origin checks and throttling do not establish ownership.

### 2. Signatures

- Anonymous `GET /api/setup/status` → `200 {"required":boolean}`, `Cache-Control: no-store`.
- Anonymous `POST /api/setup/initialize` with JSON `username` and `password` → `201` with the login `admin` envelope and `panel_session` cookie. Confirmation is client-side only.

### 3. Contracts

- The image supplies `PANEL_LISTEN` and `PANEL_DB_PATH`. New-install README snippets omit `environment`. Both repository templates pass through only optional `PANEL_ADMIN_USER`, `PANEL_ADMIN_PASSWORD`, `PANEL_APP_KEY`, `PANEL_SECURE_COOKIES` and `PANEL_LOG_LEVEL`, not an entire `.env` containing Agent secrets.
- An explicit nonblank bootstrap password (env or YAML) bypasses the form on a fresh DB, without creating a session. Upgrades keep the original Compose project, volume and external key. An externally supplied key is not automatically persisted in `settings`.
- `Repo.CreateInitialAdmin` rechecks `admins` and the internal `settings.setup_completed` key inside the SQLite write transaction. Commit the admin, marker and, for web setup, the session together. Send the cookie only after commit. Either an existing admin or marker closes setup; do not backfill on startup. A marker without an admin means restore from a database snapshot, not public registration.

### 4. Validation & Error Matrix

`400` invalid JSON/content type; `413` over 1 MiB; `422` trimmed username outside 1–128 bytes, weak or blank password, fewer than 8 characters or more than 72 bytes; `403` cross-site; `429` independent per-IP setup limiter; `409` already initialized; `500` internal failure. Never infer setup permission from a failed query or missing session.

### 5. Good / Base / Bad

- Good: empty DB → `/setup` → dashboard. Base: existing admin → normal login and original deep link. Bad: stale form → conflict, check status again without replaying credentials.

### 6. Tests Required

Run `TestSetup*` in `internal/web` (including `-race`) for one concurrent winner, rollback, closure, cookies and old DBs. Run `npm test` in `web` for recovery and routing. Check both Compose files with isolated empty and synthetic legacy environments; confirm the Agent key is not forwarded.

### 7. Wrong vs Correct

Wrong: `CountAdmins` followed by an unconditional insert; username uniqueness permits two different first admins. Correct: use the same transactional guard for both bootstrap paths, including session insertion on the transaction connection.
