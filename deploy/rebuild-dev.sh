#!/bin/sh
# Local dev helper: rebuild both images and restart the panel + agent.
#
# Usage:
#   sh rebuild-dev.sh
#
# What it does:
#   1. captures the running agent's AGENT_PANEL_URL / AGENT_SERVER_ID /
#      AGENT_KEY (each overridable via the environment),
#   2. rebuilds vps-node-panel:latest via docker compose (reads deploy/.env)
#      and vps-node-agent:latest via Dockerfile.agent — before touching any
#      container, so a failed build never removes a running stack or loses
#      the captured agent identity,
#   3. removes both containers (the panel DB volume deploy_panel-data is
#      untouched, so data survives) and starts the panel,
#   4. waits for the panel healthcheck plus an HTTP probe, and only then
#      starts the agent (--network host --cap-add NET_RAW --cap-add NET_ADMIN
#      --init), so the agent's first config fetch cannot hit a not-yet-listening
#      panel,
#   5. waits for the agent's first config apply.
#
# Override the captured agent identity with AGENT_PANEL_URL / AGENT_SERVER_ID /
# AGENT_KEY environment variables when pairing a fresh agent.
set -eu

cd "$(dirname "$0")"

PANEL_NAME=vps-node-panel
AGENT_NAME=panel-agent
AGENT_IMAGE=vps-node-agent:latest

# Read PANEL_PORT from .env tolerating CRLF, inline comments, surrounding
# whitespace and quoting. The caller's environment always wins.
panel_port() {
    sed -n 's/^[[:space:]]*PANEL_PORT[[:space:]]*=[[:space:]]*//p' .env 2>/dev/null |
        tail -1 |
        sed -e 's/\r$//' \
            -e 's/[[:space:]]*#.*//' \
            -e 's/^[[:space:]]*//' \
            -e 's/[[:space:]]*$//' \
            -e 's/^"\(.*\)"$/\1/' \
            -e "s/^'\(.*\)'$/\1/"
}

PANEL_PORT="${PANEL_PORT:-$(panel_port)}"
# Anything non-numeric (empty, garbage, a stray quote) falls back to the default.
case "$PANEL_PORT" in
    ''|*[!0-9]*) PANEL_PORT=8080 ;;
esac

env_of() {
    docker inspect "$1" --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null |
        grep "^$2=" | tail -1 | cut -d= -f2- || true
}

AGENT_PANEL_URL="${AGENT_PANEL_URL:-$(env_of "$AGENT_NAME" AGENT_PANEL_URL)}"
AGENT_SERVER_ID="${AGENT_SERVER_ID:-$(env_of "$AGENT_NAME" AGENT_SERVER_ID)}"
AGENT_KEY="${AGENT_KEY:-$(env_of "$AGENT_NAME" AGENT_KEY)}"
AGENT_PANEL_URL="${AGENT_PANEL_URL:-http://127.0.0.1:$PANEL_PORT}"
AGENT_SERVER_ID="${AGENT_SERVER_ID:-1}"

echo "==> building panel image (compose reads .env)"
docker compose build --quiet panel

echo "==> building agent image"
docker build -q -f Dockerfile.agent -t "$AGENT_IMAGE" ..

echo "==> removing containers (panel DB volume is preserved)"
docker rm -f "$PANEL_NAME" "$AGENT_NAME" 2>/dev/null || true

echo "==> starting panel"
docker compose up -d

echo "==> waiting for panel healthcheck"
i=0
while :; do
    state="$(docker inspect -f '{{.State.Status}}' "$PANEL_NAME" 2>/dev/null || true)"
    health="$(docker inspect -f '{{.State.Health.Status}}' "$PANEL_NAME" 2>/dev/null || true)"
    case "$state" in
        exited|dead)
            echo "!! panel container is $state; recent logs:" >&2
            docker logs --tail 20 "$PANEL_NAME" >&2 || true
            exit 1
            ;;
    esac
    if [ "$health" = unhealthy ]; then
        echo "!! panel healthcheck reports unhealthy; recent logs:" >&2
        docker logs --tail 20 "$PANEL_NAME" >&2 || true
        exit 1
    fi
    if [ "$health" = healthy ]; then
        break
    fi
    i=$((i + 1))
    if [ "$i" -ge 45 ]; then
        echo "!! panel did not become healthy within 45s; recent logs:" >&2
        docker logs --tail 20 "$PANEL_NAME" >&2 || true
        exit 1
    fi
    sleep 1
done

if ! curl -sf -o /dev/null "http://127.0.0.1:$PANEL_PORT/"; then
    echo "!! panel is healthy but http://127.0.0.1:$PANEL_PORT/ is not responding" >&2
    exit 1
fi

if [ -z "$AGENT_KEY" ]; then
    echo "!! no AGENT_KEY: start the panel, create a Server and generate an" >&2
    echo "!! Agent Key, then re-run with AGENT_KEY=... to start the agent." >&2
    echo "==> done: panel http://127.0.0.1:$PANEL_PORT (healthy), agent skipped (no AGENT_KEY)"
    exit 0
fi

echo "==> starting agent (server_id=$AGENT_SERVER_ID)"
docker run -d --name "$AGENT_NAME" --init --restart unless-stopped \
    --network host --cap-add NET_RAW --cap-add NET_ADMIN \
    -e AGENT_PANEL_URL="$AGENT_PANEL_URL" \
    -e AGENT_SERVER_ID="$AGENT_SERVER_ID" \
    -e AGENT_KEY="$AGENT_KEY" \
    "$AGENT_IMAGE"

echo "==> waiting for the agent's first config apply"
i=0
until docker logs "$AGENT_NAME" 2>&1 | grep -q 'sing-box config applied'; do
    i=$((i + 1))
    if [ "$i" -ge 15 ]; then
        echo "!! agent has not applied a config; recent logs:" >&2
        docker logs --tail 20 "$AGENT_NAME" >&2 || true
        exit 1
    fi
    sleep 2
done

echo "==> done: panel http://127.0.0.1:$PANEL_PORT (healthy), agent connected"
