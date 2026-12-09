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
- Compose examples use required-var guards (`${VAR:?err}`) and soft defaults (`${VAR:-default}`) deliberately: the panel can start before an agent key exists. The agent needs only `AGENT_PANEL_URL`, `AGENT_SERVER_ID` and `AGENT_KEY`; generate the key on the Server detail page first.
- The agent is stateless: no `VOLUME`, no `AGENT_STATE_PATH`, no `agent-state` volume, no writable state dir in the systemd unit. Identity, batch-sequence resume points and applied revision all live on the panel; recreating the container/process with the same env reconnects and resumes. Do not reintroduce a state file/volume.

## Container Process Model

- The agent embeds sing-box in-process and forks no children, so the old zombie/reload-helper gotcha no longer exists. `init: true` in compose and `--init` in `rebuild-dev.sh` are harmless and remain recommended for general process hygiene.
- Applying a new revision stops the previous `box.Box` and starts a fresh one under a mutex; a failed start keeps the last applied revision and retries on the next sync (reported via heartbeat `last_apply_error`).
- The embedded instance binds node listen ports directly, so the systemd unit needs `CAP_NET_BIND_SERVICE` for ports ≤1024.

## Operations

- Upgrade = rebuild/pull image + recreate container; data survives via named volumes (SQLite verified across recreate).
- Panel TLS terminates at a reverse proxy (Caddy example in `deploy/docker-compose.yml` comments); panel itself serves plain HTTP on 8080.
- The embedded sing-box version is pinned in `go.mod`; README figures (binary size ~38 MB, tags) must match the build.
- systemd remains a parallel first-class path (`deploy/*.service` + `install-agent.sh`); selection guidance in README.
