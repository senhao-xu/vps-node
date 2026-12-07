#!/bin/sh
# vps-node panel-agent installer.
#
# Usage:
#   PANEL_URL=https://panel.example.com \
#   SERVER_ID=1 \
#   AGENT_KEY=... \
#   sh install-agent.sh
#
# PANEL_DOWNLOAD_BASE and PANEL_VERSION select the release tarball:
#   $PANEL_DOWNLOAD_BASE/panel-agent-$PANEL_VERSION-linux-$ARCH.tar.gz
# The tarball must contain: panel-agent, panel-agent.service, install-agent.sh
set -eu

PANEL_VERSION="${PANEL_VERSION:-latest}"
if [ "$PANEL_VERSION" = latest ]; then
    DEFAULT_DOWNLOAD_BASE=https://github.com/senhao-xu/vps-node/releases/latest/download
else
    DEFAULT_DOWNLOAD_BASE="https://github.com/senhao-xu/vps-node/releases/download/v$PANEL_VERSION"
fi
PANEL_DOWNLOAD_BASE="${PANEL_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
PANEL_URL="${PANEL_URL:-}"
SERVER_ID="${SERVER_ID:-}"
AGENT_KEY="${AGENT_KEY:-}"

BIN_DIR=/usr/local/bin
ETC_DIR=/etc/panel-agent
SERVICE=panel-agent.service

case "$(uname -m)" in
    x86_64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    i386|i686) ARCH=386 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ "$(id -u)" -ne 0 ]; then
    echo "must run as root" >&2
    exit 1
fi

if [ ! -f "$ETC_DIR/agent.yaml" ]; then
    if [ -z "$PANEL_URL" ] || [ -z "$AGENT_KEY" ] || [ -z "$SERVER_ID" ]; then
        echo "PANEL_URL, SERVER_ID and AGENT_KEY are required for a fresh installation" >&2
        exit 1
    fi
    case "$SERVER_ID" in
        *[!0-9]*|0) echo "SERVER_ID must be a positive integer" >&2; exit 1 ;;
    esac
fi

TARBALL="panel-agent-$PANEL_VERSION-linux-$ARCH.tar.gz"
URL="$PANEL_DOWNLOAD_BASE/$TARBALL"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "downloading $URL"
if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$URL" -o "$TMP/$TARBALL"
else
    wget -qO "$TMP/$TARBALL" "$URL"
fi
tar -xzf "$TMP/$TARBALL" -C "$TMP"

install -m 0755 "$TMP/panel-agent" "$BIN_DIR/panel-agent"

if [ -f "$TMP/$SERVICE" ]; then
    install -m 0644 "$TMP/$SERVICE" "/etc/systemd/system/$SERVICE"
fi

id panel-agent >/dev/null 2>&1 || useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin panel-agent
mkdir -p "$ETC_DIR"

if [ ! -f "$ETC_DIR/agent.yaml" ]; then
    nl='
'
    cr=$(printf '\r')
    case "$PANEL_URL$AGENT_KEY" in
        *"$nl"*|*"$cr"*)
            echo "PANEL_URL and AGENT_KEY must not contain newline characters" >&2
            exit 1
            ;;
    esac
    echo "writing $ETC_DIR/agent.yaml"
    YAML_PANEL_URL=$(printf '%s' "$PANEL_URL" | sed "s/'/''/g")
    YAML_AGENT_KEY=$(printf '%s' "$AGENT_KEY" | sed "s/'/''/g")
    (
        umask 077
        cat > "$ETC_DIR/agent.yaml" <<EOF
panel_url: '$YAML_PANEL_URL'
agent_key: '$YAML_AGENT_KEY'
server_id: $SERVER_ID
log_level: info
heartbeat_interval: 30
sync_interval: 30
traffic_interval: 60
collection:
  traffic: true
EOF
    )
else
    echo "$ETC_DIR/agent.yaml already exists; keeping it"
fi
chmod 0600 "$ETC_DIR/agent.yaml"
chown panel-agent:panel-agent "$ETC_DIR/agent.yaml"

if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload
    systemctl enable "$SERVICE"
    systemctl restart "$SERVICE"
    systemctl --no-pager --lines=20 status "$SERVICE" || true
else
    echo "systemd not found; start manually: $BIN_DIR/panel-agent -config $ETC_DIR/agent.yaml"
fi

echo "panel-agent installed."
