#!/bin/sh
# vps-node panel-agent installer.
#
# One-line install or upgrade on the node server (root, Linux with systemd);
# the panel serves this script itself and the Server detail page shows the
# ready-to-run command:
#   curl -fsSL https://panel.example.com/install-agent.sh | \
#     PANEL_URL=https://panel.example.com SERVER_ID=1 AGENT_KEY=... sh
# Download first to review it, then run the same way:
#   curl -fsSL https://panel.example.com/install-agent.sh -o install-agent.sh
#   PANEL_URL=https://panel.example.com SERVER_ID=1 AGENT_KEY=... sh install-agent.sh
#
# PANEL_DOWNLOAD_BASE and PANEL_VERSION select the release tarball:
#   $PANEL_DOWNLOAD_BASE/panel-agent-$PANEL_VERSION-linux-$ARCH.tar.gz
# The tarball must contain: panel-agent, panel-agent.service, install-agent.sh
set -eu

main() {
    PANEL_VERSION="${PANEL_VERSION:-latest}"
    if [ "$PANEL_VERSION" = latest ]; then
        DEFAULT_DOWNLOAD_BASE=https://github.com/senhao-xu/vps-node/releases/latest/download
    else
        DEFAULT_DOWNLOAD_BASE="https://github.com/senhao-xu/vps-node/releases/download/v$PANEL_VERSION"
    fi
    PANEL_DOWNLOAD_BASE="${PANEL_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
    PANEL_SHA256="${PANEL_SHA256:-}"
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
    trap 'rm -rf "$TMP"' EXIT INT TERM

    download() {
        url="$1"
        out="$2"
        if command -v curl >/dev/null 2>&1; then
            case "$url" in
                https://*) curl -fsSL --proto '=https' --tlsv1.2 "$url" -o "$out" ;;
                *) curl -fsSL "$url" -o "$out" ;;
            esac
        else
            wget -qO "$out" "$url"
        fi
    }

    sha256_file() {
        if command -v sha256sum >/dev/null 2>&1; then
            sha256sum "$1" | awk '{print $1}'
        elif command -v shasum >/dev/null 2>&1; then
            shasum -a 256 "$1" | awk '{print $1}'
        else
            echo "neither sha256sum nor shasum found to verify checksum" >&2
            return 1
        fi
    }

    echo "downloading $URL"
    download "$URL" "$TMP/$TARBALL"

    EXPECTED_SHA256=""
    if [ -n "$PANEL_SHA256" ]; then
        EXPECTED_SHA256=$(printf '%s' "$PANEL_SHA256" | tr 'A-F' 'a-f')
    elif download "$PANEL_DOWNLOAD_BASE/SHA256SUMS" "$TMP/SHA256SUMS" 2>/dev/null && [ -s "$TMP/SHA256SUMS" ]; then
        EXPECTED_SHA256=$(awk -v f="$TARBALL" '$2 == f || $2 == ("*" f) { print $1; exit }' "$TMP/SHA256SUMS" | tr 'A-F' 'a-f')
        if [ -z "$EXPECTED_SHA256" ]; then
            echo "checksum for $TARBALL not found in SHA256SUMS" >&2
            exit 1
        fi
    fi

    if [ -n "$EXPECTED_SHA256" ]; then
        ACTUAL_SHA256=$(sha256_file "$TMP/$TARBALL" | tr 'A-F' 'a-f')
        if [ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]; then
            echo "SHA-256 checksum mismatch for $TARBALL (expected $EXPECTED_SHA256, got $ACTUAL_SHA256)" >&2
            exit 1
        fi
        echo "verified SHA-256 for $TARBALL"
    fi

    tar -xzf "$TMP/$TARBALL" -C "$TMP"

    install -m 0755 "$TMP/panel-agent" "$BIN_DIR/panel-agent"

    if [ -f "$TMP/$SERVICE" ]; then
        install -m 0644 "$TMP/$SERVICE" "/etc/systemd/system/$SERVICE"
    fi

    id panel-agent >/dev/null 2>&1 || useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin panel-agent </dev/null
    mkdir -p "$ETC_DIR"

    if [ ! -f "$ETC_DIR/agent.yaml" ]; then
        nl=$(printf '\nx')
        nl=${nl%x}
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
        # stdin stays closed: the installer is usually piped into sh, so no
        # systemctl prompt may consume the rest of the script.
        systemctl daemon-reload </dev/null
        systemctl enable "$SERVICE" </dev/null
        systemctl restart "$SERVICE" </dev/null
        systemctl --no-pager --lines=20 status "$SERVICE" </dev/null || true
    else
        echo "systemd not found; start manually: $BIN_DIR/panel-agent -config $ETC_DIR/agent.yaml"
    fi

    echo "panel-agent installed."
}

# The whole program lives in a function that is only called on the last
# line: when `curl ... | sh` is cut off early, nothing has run yet.
main "$@"
