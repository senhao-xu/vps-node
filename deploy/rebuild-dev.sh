#!/bin/sh
# Local dev helper: rebuild both images and restart the panel + agent.
#
# Usage:
#   sh rebuild-dev.sh
#
# What it does:
#   1. captures the running agent's AGENT_PANEL_URL / AGENT_SERVER_ID /
#      AGENT_KEY, then removes both containers (the panel DB volume
#      deploy_panel-data is untouched, so data survives),
#   2. rebuilds vps-node-panel:latest via docker compose (reads deploy/.env)
#      and vps-node-agent:latest via Dockerfile.agent,
#   3. starts the panel and the agent (--network host --cap-add NET_RAW),
#   4. waits for the panel healthcheck and the agent's first config apply.
#
# Override the captured agent identity with AGENT_PANEL_URL / AGENT_SERVER_ID /
# AGENT_KEY environment variables when pairing a fresh agent.
set -eu

cd "$(dirname "$0")"

PANEL_NAME=vps-node-panel
AGENT_NAME=panel-agent
AGENT_IMAGE=vps-node-agent:latest

panel_port() {
    grep '^PANEL_PORT=' .env 2>/dev/null | tail -1 | cut -d= -f2 || true
}
PANEL_PORT=$(panel_port)
PANEL_PORT="${PANEL_PORT:-8080}"

env_of() {
    docker inspect "$1" --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null |
        grep "^$2=" | tail -1 | cut -d= -f2- || true
}

AGENT_PANEL_URL="${AGENT_PANEL_URL:-$(env_of "$AGENT_NAME" AGENT_PANEL_URL)}"
AGENT_SERVER_ID="${AGENT_SERVER_ID:-$(env_of "$AGENT_NAME" AGENT_SERVER_ID)}"
AGENT_KEY="${AGENT_KEY:-$(env_of "$AGENT_NAME" AGENT_KEY)}"
AGENT_PANEL_URL="${AGENT_PANEL_URL:-http://127.0.0.1:$PANEL_PORT}"
AGENT_SERVER_ID="${AGENT_SERVER_ID:-1}"

echo "==> removing containers (panel DB volume is preserved)"
docker rm -f "$PANEL_NAME" "$AGENT_NAME" 2>/dev/null || true

echo "==> building panel image (compose reads .env)"
docker compose build --quiet panel

echo "==> building agent image"
docker build -q -f Dockerfile.agent -t "$AGENT_IMAGE" ..

echo "==> starting panel"
docker compose up -d

if [ -z "$AGENT_KEY" ]; then
    echo "!! no AGENT_KEY: start the panel, create a Server and generate an" >&2
    echo "!! Agent Key, then re-run with AGENT_KEY=... to start the agent." >&2
else
    echo "==> starting agent (server_id=$AGENT_SERVER_ID)"
    docker run -d --name "$AGENT_NAME" --restart unless-stopped \
        --network host --cap-add NET_RAW \
        -e AGENT_PANEL_URL="$AGENT_PANEL_URL" \
        -e AGENT_SERVER_ID="$AGENT_SERVER_ID" \
        -e AGENT_KEY="$AGENT_KEY" \
        "$AGENT_IMAGE"
fi

echo "==> waiting for panel healthcheck"
i=0
while [ "$(docker inspect -f '{{.State.Health.Status}}' "$PANEL_NAME" 2>/dev/null)" != healthy ]; do
    i=$((i + 1))
    if [ "$i" -ge 30 ]; then
        echo "!! panel did not become healthy; recent logs:" >&2
        docker logs --tail 20 "$PANEL_NAME" >&2 || true
        exit 1
    fi
    sleep 1
done

if ! curl -sf -o /dev/null "http://127.0.0.1:$PANEL_PORT/"; then
    echo "!! panel is healthy but http://127.0.0.1:$PANEL_PORT/ is not responding" >&2
    exit 1
fi

if docker inspect "$AGENT_NAME" >/dev/null 2>&1; then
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
fi

echo "==> done: panel http://127.0.0.1:$PANEL_PORT (healthy), agent connected"
