#!/bin/sh
# vps-node panel installer: release binary + systemd service.
#
# One-line install or upgrade (run as root on Linux with systemd):
#   curl -fsSL https://github.com/senhao-xu/vps-node/releases/latest/download/install-panel.sh | sh
# Options are environment variables placed in front of `sh`:
#   curl -fsSL <script url> | PANEL_PORT=8080 sh
#   PANEL_PORT=8080            listen port of a fresh installation (an existing config is kept)
#   PANEL_ADMIN_PASSWORD=...   create the first administrator at first start instead of the web form
#   PANEL_ADMIN_USER=admin     username for that unattended setup
#   PANEL_SECURE_COOKIES=true  behind an HTTPS reverse proxy
#   PANEL_VERSION=latest       release tag: latest, or 1.2.3 for tag v1.2.3
#   PANEL_DOWNLOAD_BASE=...    mirror of the release assets
#   PANEL_SHA256=...           expected SHA-256 of the release tarball
# Uninstall uses the same command with arguments:
#   curl -fsSL <script url> | sh -s -- uninstall             remove the service and binary, keep config and data
#   curl -fsSL <script url> | sh -s -- uninstall --purge    also remove config, data and the panel user
#
# PANEL_DOWNLOAD_BASE and PANEL_VERSION select the release tarball:
#   $PANEL_DOWNLOAD_BASE/panel-$PANEL_VERSION-linux-$ARCH.tar.gz
# The tarball must contain: panel, panel.service, install-panel.sh
set -eu

BIN_DIR=/usr/local/bin
ETC_DIR=/etc/panel
STATE_DIR=/var/lib/panel
BACKUP_DIR=/var/backups/panel
UNIT_DIR=/etc/systemd/system
SYSTEMD_DIR=/run/systemd/system
UNIT=panel.service
RUN_USER=panel
HEALTH_TIMEOUT=30

PANEL_VERSION="${PANEL_VERSION:-latest}"
if [ "$PANEL_VERSION" = latest ]; then
    DEFAULT_DOWNLOAD_BASE=https://github.com/senhao-xu/vps-node/releases/latest/download
else
    DEFAULT_DOWNLOAD_BASE="https://github.com/senhao-xu/vps-node/releases/download/v$PANEL_VERSION"
fi
PANEL_DOWNLOAD_BASE="${PANEL_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
PANEL_SHA256="${PANEL_SHA256:-}"
PANEL_PORT="${PANEL_PORT:-8080}"
PANEL_ADMIN_USER="${PANEL_ADMIN_USER:-admin}"
PANEL_ADMIN_PASSWORD="${PANEL_ADMIN_PASSWORD:-}"
PANEL_SECURE_COOKIES="${PANEL_SECURE_COOKIES:-false}"

usage() {
    cat <<EOF
usage: curl -fsSL <script url> | sh                       install or upgrade
       curl -fsSL <script url> | sh -s -- uninstall [--purge]
       curl -fsSL <script url> | sh -s -- --help

environment variables (in front of sh):
  PANEL_PORT=8080             listen port written to a fresh $ETC_DIR/panel.yaml
  PANEL_ADMIN_PASSWORD=...    unattended first-run setup, fresh installations only
  PANEL_ADMIN_USER=admin      username of that unattended setup
  PANEL_SECURE_COOKIES=false  set true behind an HTTPS reverse proxy
  PANEL_VERSION=latest        release tag: latest, or 1.2.3 for tag v1.2.3
  PANEL_DOWNLOAD_BASE=...     mirror of the release assets
  PANEL_SHA256=...            expected SHA-256 of the release tarball

installs the binary in $BIN_DIR, the config in $ETC_DIR, data in $STATE_DIR
and the systemd unit $UNIT
EOF
}

fail() {
    echo "install-panel: $*" >&2
    exit 1
}

download() {
    url="$1"
    out="$2"
    if command -v curl >/dev/null 2>&1; then
        case "$url" in
            https://*) curl -fsSL --proto '=https' --tlsv1.2 "$url" -o "$out" </dev/null ;;
            *) curl -fsSL "$url" -o "$out" </dev/null ;;
        esac
    else
        case "$url" in
            https://*) wget -qO "$out" --https-only --secure-protocol=TLSv1_2 "$url" </dev/null ;;
            *) wget -qO "$out" "$url" </dev/null ;;
        esac
    fi
}

# http_ok succeeds when a GET of $1 returns a 2xx/3xx status.
http_ok() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsS -o /dev/null --max-time 2 "$1" </dev/null 2>/dev/null
    else
        wget -q -O /dev/null -T 2 "$1" </dev/null 2>/dev/null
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

# yaml_scalar prints the value of the last top-level `$1:` key of the panel
# config. Only plain and single/double quoted scalars are handled, which is
# all the generated config uses.
yaml_scalar() {
    sed -n "s/^$1:[[:space:]]*//p" "$ETC_DIR/panel.yaml" | tail -1 |
        sed -e 's/[[:space:]]*#.*$//' -e 's/[[:space:]]*$//' -e "s/^'\(.*\)'$/\1/" -e 's/^"\(.*\)"$/\1/'
}

have_systemd() {
    command -v systemctl >/dev/null 2>&1 && [ -d "$SYSTEMD_DIR" ]
}

# backup_file copies $1 to $2 through a temporary name, so $2 only ever
# exists as a complete copy.
backup_file() {
    cp -p "$1" "$2.tmp" && mv -f "$2.tmp" "$2"
}

# wait_healthy polls the health endpoint for up to HEALTH_TIMEOUT seconds.
wait_healthy() {
    waited=0
    until http_ok "$HEALTH_URL"; do
        waited=$((waited + 1))
        [ "$waited" -lt "$HEALTH_TIMEOUT" ] || return 1
        sleep 1
    done
}

# rollback undoes a failed replacement: the previous binary, unit and database
# return, while files this run created from scratch are removed again. The
# previous files are copied before they are replaced, so a missing copy means
# the original was never touched and is simply left alone.
rollback() {
    echo "restoring the previous panel release" >&2
    if [ "$HAD_BINARY" = 1 ]; then
        [ ! -f "$BACKUP_DIR/panel.previous" ] || install -m 0755 "$BACKUP_DIR/panel.previous" "$BIN_DIR/panel"
    else
        rm -f "${BIN_DIR:?}/panel"
    fi
    if [ "$HAD_UNIT" = 1 ]; then
        [ ! -f "$BACKUP_DIR/$UNIT.previous" ] || install -m 0644 "$BACKUP_DIR/$UNIT.previous" "$UNIT_DIR/$UNIT"
    else
        rm -f "${UNIT_DIR:?}/$UNIT"
    fi
    if [ "$DB_BACKED_UP" = 1 ]; then
        rm -f "$DB_PATH" "$DB_PATH-wal" "$DB_PATH-shm"
        for name in db db-wal db-shm; do
            [ ! -f "$BACKUP_DIR/$name" ] || cp -p "$BACKUP_DIR/$name" "$DB_PATH${name#db}"
        done
    fi
    if [ "$CONFIG_WRITTEN" = 1 ]; then
        rm -f "$ETC_DIR/panel.yaml"
    fi
    if have_systemd; then
        systemctl daemon-reload </dev/null 2>/dev/null || true
        if [ -f "$BIN_DIR/panel" ] && [ -f "$ETC_DIR/panel.yaml" ]; then
            systemctl start "$UNIT" </dev/null 2>/dev/null || true
            if [ -n "$HEALTH_URL" ] && wait_healthy; then
                echo "the previous release is serving again" >&2
            else
                echo "could not confirm that the previous release is serving; see journalctl -u $UNIT" >&2
            fi
        else
            systemctl disable "$UNIT" </dev/null 2>/dev/null || true
        fi
    fi
}

# Any failure after the running service was stopped (including Ctrl-C) undoes
# the replacement before the script exits.
on_exit() {
    status=$?
    trap - EXIT
    if [ "$status" -ne 0 ] && [ "${REPLACING:-0}" = 1 ] && [ "${COMMITTED:-0}" = 0 ]; then
        rollback
        echo "the failed installation was rolled back (exit status $status); see journalctl -u $UNIT" >&2
    fi
    rm -rf "${TMP:?}"
    exit "$status"
}

do_uninstall() {
    if [ ! -f "$BIN_DIR/panel" ] && [ ! -f "$UNIT_DIR/$UNIT" ] && [ ! -d "$ETC_DIR" ] && [ ! -d "$STATE_DIR" ]; then
        echo "panel is not installed; nothing to do"
        return 0
    fi
    echo "removing the panel service and binary"
    if have_systemd; then
        systemctl stop "$UNIT" </dev/null 2>/dev/null || true
        systemctl disable "$UNIT" </dev/null 2>/dev/null || true
    fi
    rm -f "${UNIT_DIR:?}/$UNIT" "${BIN_DIR:?}/panel"
    if have_systemd; then
        systemctl daemon-reload </dev/null 2>/dev/null || true
        systemctl reset-failed "$UNIT" </dev/null 2>/dev/null || true
    fi
    rm -rf "${BACKUP_DIR:?}"
    if [ "$PURGE" = 1 ]; then
        rm -rf "${ETC_DIR:?}" "${STATE_DIR:?}"
        if id "$RUN_USER" >/dev/null 2>&1; then
            userdel "$RUN_USER" </dev/null 2>/dev/null || true
        fi
        echo "panel removed together with its configuration, data and the $RUN_USER user"
    else
        echo "panel removed; configuration ($ETC_DIR) and data ($STATE_DIR) were kept"
        echo "add --purge to remove them as well"
    fi
}

main() {
    ACTION=install
    PURGE=0
    for arg in "$@"; do
        case "$arg" in
            uninstall) ACTION=uninstall ;;
            --purge) PURGE=1 ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                echo "install-panel: unknown argument: $arg" >&2
                usage >&2
                exit 2
                ;;
        esac
    done
    if [ "$PURGE" = 1 ] && [ "$ACTION" != uninstall ]; then
        fail "--purge is only valid together with uninstall"
    fi

    [ "$(id -u)" -eq 0 ] || fail "must run as root"

    if [ "$ACTION" = uninstall ]; then
        do_uninstall
        exit 0
    fi

    case "$(uname -m)" in
        x86_64) ARCH=amd64 ;;
        aarch64|arm64) ARCH=arm64 ;;
        *) fail "unsupported architecture: $(uname -m) (supported: amd64, arm64)" ;;
    esac
    have_systemd || fail "systemd is required to run the panel as a service"
    command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1 || fail "curl or wget is required"

    PANEL_PORT=$(printf '%s' "$PANEL_PORT" | sed 's/^0*//')
    case "$PANEL_PORT" in
        *[!0-9]*) fail "PANEL_PORT must be a port number (1-65535)" ;;
    esac
    if [ "${#PANEL_PORT}" -eq 0 ] || [ "${#PANEL_PORT}" -gt 5 ] || [ "$PANEL_PORT" -gt 65535 ]; then
        fail "PANEL_PORT must be a port number (1-65535)"
    fi

    case "$PANEL_SECURE_COOKIES" in
        1|[tT]|[tT][rR][uU][eE]) SECURE_COOKIES=true ;;
        0|[fF]|[fF][aA][lL][sS][eE]|'') SECURE_COOKIES=false ;;
        *) fail "PANEL_SECURE_COOKIES must be true or false" ;;
    esac

    # The administrator options only apply to a fresh installation; an existing
    # config is never rewritten, so they are only validated when one will be used.
    CONFIG_WRITTEN=0
    DB_BACKED_UP=0
    HAD_BINARY=0
    HAD_UNIT=0
    REPLACING=0
    COMMITTED=0
    if [ ! -f "$ETC_DIR/panel.yaml" ]; then
        if [ -n "$PANEL_ADMIN_PASSWORD" ]; then
            nl=$(printf '\nx')
            nl=${nl%x}
            cr=$(printf '\r')
            case "$PANEL_ADMIN_USER$PANEL_ADMIN_PASSWORD" in
                *"$nl"*|*"$cr"*)
                    fail "PANEL_ADMIN_USER and PANEL_ADMIN_PASSWORD must not contain newline characters"
                    ;;
            esac
            if [ -z "$PANEL_ADMIN_USER" ] || [ "$PANEL_ADMIN_USER" != "$(printf '%s' "$PANEL_ADMIN_USER" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')" ] ||
                [ "$(printf '%s' "$PANEL_ADMIN_USER" | wc -c | tr -d ' ')" -gt 128 ]; then
                fail "PANEL_ADMIN_USER must be 1 to 128 bytes without surrounding whitespace"
            fi
            PASSWORD_BYTES=$(printf '%s' "$PANEL_ADMIN_PASSWORD" | wc -c | tr -d ' ')
            if [ "$PASSWORD_BYTES" -lt 8 ] || [ "$PASSWORD_BYTES" -gt 72 ] || [ -z "$(printf '%s' "$PANEL_ADMIN_PASSWORD" | tr -d '[:space:]')" ]; then
                fail "PANEL_ADMIN_PASSWORD must be nonblank, at least 8 characters and at most 72 bytes"
            fi
        elif [ -n "${PANEL_ADMIN_USER:-}" ] && [ "$PANEL_ADMIN_USER" != admin ]; then
            fail "PANEL_ADMIN_USER requires PANEL_ADMIN_PASSWORD"
        fi
    fi

    TARBALL="panel-$PANEL_VERSION-linux-$ARCH.tar.gz"
    URL="$PANEL_DOWNLOAD_BASE/$TARBALL"
    TMP=$(mktemp -d)
    trap on_exit EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM

    # Nothing below modifies the system until the release is downloaded and verified.
    echo "downloading $URL"
    download "$URL" "$TMP/$TARBALL"

    EXPECTED_SHA256=""
    if [ -n "$PANEL_SHA256" ]; then
        EXPECTED_SHA256=$(printf '%s' "$PANEL_SHA256" | tr 'A-F' 'a-f')
    elif download "$PANEL_DOWNLOAD_BASE/SHA256SUMS" "$TMP/SHA256SUMS" 2>/dev/null && [ -s "$TMP/SHA256SUMS" ]; then
        EXPECTED_SHA256=$(awk -v f="$TARBALL" '$2 == f || $2 == ("*" f) { print $1; exit }' "$TMP/SHA256SUMS" | tr 'A-F' 'a-f')
        if [ -z "$EXPECTED_SHA256" ]; then
            fail "checksum for $TARBALL not found in SHA256SUMS"
        fi
    elif [ "${PANEL_ALLOW_UNVERIFIED:-0}" = 1 ]; then
        echo "WARNING: skipping SHA-256 verification because PANEL_ALLOW_UNVERIFIED=1" >&2
    else
        fail "failed to download SHA256SUMS; set PANEL_SHA256 or PANEL_ALLOW_UNVERIFIED=1 to bypass verification"
    fi

    if [ -n "$EXPECTED_SHA256" ]; then
        ACTUAL_SHA256=$(sha256_file "$TMP/$TARBALL" | tr 'A-F' 'a-f')
        if [ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]; then
            fail "SHA-256 checksum mismatch for $TARBALL (expected $EXPECTED_SHA256, got $ACTUAL_SHA256)"
        fi
        echo "verified SHA-256 for $TARBALL"
    fi

    tar -xzf "$TMP/$TARBALL" -C "$TMP"
    [ -f "$TMP/panel" ] && [ -f "$TMP/panel.service" ] || fail "incomplete release archive: panel or panel.service missing"

    if [ -f "$BIN_DIR/panel" ]; then
        HAD_BINARY=1
    fi
    if [ -f "$UNIT_DIR/$UNIT" ]; then
        HAD_UNIT=1
    fi
    if [ "$HAD_BINARY$HAD_UNIT" != 00 ]; then
        UPGRADE=1
    else
        UPGRADE=0
    fi

    id "$RUN_USER" >/dev/null 2>&1 || useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin "$RUN_USER" </dev/null
    mkdir -p "$ETC_DIR" "$STATE_DIR" "$BIN_DIR" "$UNIT_DIR"
    chown "$RUN_USER:$RUN_USER" "$ETC_DIR" "$STATE_DIR"
    chmod 0700 "$ETC_DIR" "$STATE_DIR"

    if [ -f "$ETC_DIR/panel.yaml" ]; then
        echo "$ETC_DIR/panel.yaml already exists; keeping it"
        if [ -n "$PANEL_ADMIN_PASSWORD" ]; then
            echo "PANEL_ADMIN_PASSWORD is ignored: the panel never changes an existing administrator"
        fi
    else
        YAML_ADMIN_USER=$(printf '%s' "$PANEL_ADMIN_USER" | sed "s/'/''/g")
        YAML_ADMIN_PASSWORD=$(printf '%s' "$PANEL_ADMIN_PASSWORD" | sed "s/'/''/g")
        echo "writing $ETC_DIR/panel.yaml"
        (
            umask 077
            {
                printf '%s\n' "# vps-node panel configuration. PANEL_* environment variables override this file;"
                printf '%s\n' "# panel.example.yaml in the source repository lists every key."
                printf "listen: ':%s'\n" "$PANEL_PORT"
                printf "db_path: '%s/panel.db'\n" "$STATE_DIR"
                printf '%s\n' "log_level: info"
                if [ "$SECURE_COOKIES" = true ]; then
                    printf '%s\n' "secure_cookie: true"
                fi
                if [ -n "$PANEL_ADMIN_PASSWORD" ]; then
                    printf '%s\n' "admin:"
                    printf "  username: '%s'\n" "$YAML_ADMIN_USER"
                    printf "  password: '%s'\n" "$YAML_ADMIN_PASSWORD"
                fi
            } > "$ETC_DIR/panel.yaml"
        )
        CONFIG_WRITTEN=1
    fi
    chmod 0600 "$ETC_DIR/panel.yaml"
    chown "$RUN_USER:$RUN_USER" "$ETC_DIR/panel.yaml"

    # Where the service listens and keeps its database, read from the effective
    # config: both are only needed for the health check and the pre-upgrade backup.
    LISTEN=$(yaml_scalar listen)
    DB_PATH=$(yaml_scalar db_path)
    case "$DB_PATH" in
        '') DB_PATH="$STATE_DIR/panel.db" ;;
        /*) ;;
        *) DB_PATH="$STATE_DIR/$DB_PATH" ;;
    esac

    # Health check against the configured listen address. It is skipped when the
    # address is not host:port. Resolved before anything is replaced so that a
    # rollback can wait for the restored release as well.
    HEALTH_URL=""
    case "$LISTEN" in
        *:*)
            HEALTH_PORT=${LISTEN##*:}
            HEALTH_HOST=${LISTEN%:*}
            case "$HEALTH_PORT" in
                ''|*[!0-9]*) ;;
                *)
                    case "$HEALTH_HOST" in
                        ''|'*'|0.0.0.0|'[::]') HEALTH_HOST=127.0.0.1 ;;
                    esac
                    HEALTH_URL="http://$HEALTH_HOST:$HEALTH_PORT/healthz"
                    ;;
            esac
            ;;
    esac

    if [ "$UPGRADE" = 1 ] || [ -f "$DB_PATH" ]; then
        mkdir -p "$BACKUP_DIR"
        chmod 0700 "$BACKUP_DIR"
        rm -f "$BACKUP_DIR/panel.previous" "$BACKUP_DIR/$UNIT.previous" "$BACKUP_DIR/db" "$BACKUP_DIR/db-wal" "$BACKUP_DIR/db-shm"
    fi

    # From here on the running service is interrupted, and any failure (including
    # Ctrl-C) restores the previous state before the script exits.
    REPLACING=1
    systemctl stop "$UNIT" </dev/null 2>/dev/null || true
    # Copied only after the service stopped, so the database copy is never taken
    # while it is being written.
    [ "$HAD_BINARY" = 0 ] || backup_file "$BIN_DIR/panel" "$BACKUP_DIR/panel.previous"
    [ "$HAD_UNIT" = 0 ] || backup_file "$UNIT_DIR/$UNIT" "$BACKUP_DIR/$UNIT.previous"
    for suffix in "" -wal -shm; do
        [ ! -f "$DB_PATH$suffix" ] || backup_file "$DB_PATH$suffix" "$BACKUP_DIR/db$suffix"
    done
    [ ! -f "$BACKUP_DIR/db" ] || DB_BACKED_UP=1
    if [ "$UPGRADE" = 1 ]; then
        echo "previous release backed up to $BACKUP_DIR"
    fi

    install -m 0755 "$TMP/panel" "$BIN_DIR/panel"
    install -m 0644 "$TMP/panel.service" "$UNIT_DIR/$UNIT"

    systemctl daemon-reload </dev/null
    systemctl enable "$UNIT" </dev/null
    systemctl start "$UNIT" </dev/null

    # A failing check rolls the replacement back.
    if [ -n "$HEALTH_URL" ]; then
        echo "waiting for the panel at $HEALTH_URL"
        if ! wait_healthy; then
            echo "panel did not become healthy within $HEALTH_TIMEOUT seconds" >&2
            journalctl -u "$UNIT" -n 30 --no-pager >&2 2>/dev/null || true
            exit 1
        fi
        echo "panel is healthy"
    else
        echo "could not derive the listen address from the config; skipping the health check"
    fi
    COMMITTED=1

    echo
    echo "panel installed from $TARBALL"
    echo "  binary : $BIN_DIR/panel"
    echo "  config : $ETC_DIR/panel.yaml"
    echo "  data   : $STATE_DIR"
    echo "  service: systemctl status $UNIT"
    echo "  logs   : journalctl -u $UNIT -f"
    if [ "$UPGRADE" = 1 ]; then
        echo "  backup : $BACKUP_DIR (previous release and database)"
    fi
    if [ "$CONFIG_WRITTEN" = 1 ] && [ -z "$PANEL_ADMIN_PASSWORD" ]; then
        echo
        echo "Open http://<this host>:$PANEL_PORT in a browser to create the administrator."
        echo "Until that is done keep the port reachable only from your own IP: whoever"
        echo "submits the form first becomes the administrator."
    fi
}

# The whole program lives in a function that is only called on the last
# line: when `curl ... | sh` is cut off early, nothing has run yet.
main "$@"
