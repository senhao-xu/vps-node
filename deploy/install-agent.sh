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
    XTABLES_LOCK=/run/xtables.lock
    XTABLES_LOCK_TMPFILES=/etc/tmpfiles.d/panel-agent.conf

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

    # Some root shells (e.g. Debian `su` without `-`) omit sbin directories
    # while still keeping /usr/bin on PATH; include them so iptables/useradd
    # lookups succeed without breaking isolated test PATHs.
    case ":$PATH:" in
        *:/usr/bin:*)
            case ":$PATH:" in *:/usr/sbin:*) ;; *) PATH="$PATH:/usr/sbin" ;; esac
            case ":$PATH:" in *:/sbin:*) ;; *) PATH="$PATH:/sbin" ;; esac
            export PATH
            ;;
    esac

    # The distribution's default iptables flavour and restore tools suffice.
    # The Agent can also use the legacy binaries when installed.
    install_firewall_tools() {
        need=""
        for tool in iptables iptables-restore ip6tables ip6tables-restore; do
            command -v "$tool" >/dev/null 2>&1 || need="$need $tool"
        done
        if [ -z "$need" ]; then
            echo "firewall tools present: iptables, ip6tables and restore helpers"
            return
        fi
        echo "installing firewall tools:$need"
        if command -v apt-get >/dev/null 2>&1; then
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -qq
            apt-get install -y -qq --no-install-recommends iptables
        elif command -v dnf >/dev/null 2>&1; then
            dnf install -y -q iptables
        elif command -v yum >/dev/null 2>&1; then
            yum install -y -q iptables
        elif command -v zypper >/dev/null 2>&1; then
            zypper --non-interactive install iptables
        elif command -v pacman >/dev/null 2>&1; then
            pacman -S --noconfirm --needed iptables
        elif command -v apk >/dev/null 2>&1; then
            apk add --no-cache iptables
        else
            echo "no supported package manager found for iptables" >&2
            return 1
        fi
        for tool in iptables iptables-restore ip6tables ip6tables-restore; do
            command -v "$tool" >/dev/null 2>&1 || { echo "$tool still missing after install" >&2; return 1; }
        done
    }

    # iptables-legacy serialises rule updates through an flock on
    # /run/xtables.lock. The service runs as the unprivileged panel-agent
    # user with CAP_NET_ADMIN, which grants the netlink calls but not write
    # access to a root-owned 0600 lock file. Create it group-writable and
    # recreate it at boot through tmpfiles.d, because /run is a tmpfs.
    setup_xtables_lock() {
        mkdir -p "$(dirname "$XTABLES_LOCK")"
        if [ ! -e "$XTABLES_LOCK" ]; then
            touch "$XTABLES_LOCK"
        fi
        chown root:panel-agent "$XTABLES_LOCK"
        chmod 0660 "$XTABLES_LOCK"
        mkdir -p "$(dirname "$XTABLES_LOCK_TMPFILES")"
        printf 'f %s 0660 root panel-agent -\n' "$XTABLES_LOCK" > "$XTABLES_LOCK_TMPFILES"
        chmod 0644 "$XTABLES_LOCK_TMPFILES"
        echo "xtables lock prepared for panel-agent: $XTABLES_LOCK"
    }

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
    trap 'exit 130' INT
    trap 'exit 143' TERM

    download() {
        url="$1"
        out="$2"
        if command -v curl >/dev/null 2>&1; then
            case "$url" in
                https://*) curl -fsSL --proto '=https' --tlsv1.2 "$url" -o "$out" ;;
                *) curl -fsSL "$url" -o "$out" ;;
            esac
        else
            case "$url" in
                https://*) wget -qO "$out" --https-only --secure-protocol=TLSv1_2 "$url" ;;
                *) wget -qO "$out" "$url" ;;
            esac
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
    elif [ "${PANEL_ALLOW_UNVERIFIED:-0}" = 1 ]; then
        echo "WARNING: skipping SHA-256 verification because PANEL_ALLOW_UNVERIFIED=1" >&2
    else
        echo "failed to download SHA256SUMS; set PANEL_SHA256 or PANEL_ALLOW_UNVERIFIED=1 to bypass verification" >&2
        exit 1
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

    if install_firewall_tools </dev/null; then
        setup_xtables_lock
    else
        echo "WARNING: iptables tools unavailable. HY2 automatic forwarding requires native nftables on this host." >&2
    fi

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
