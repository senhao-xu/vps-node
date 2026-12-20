#!/bin/sh
# Link the architecture-specific Cronet archive into the single-file Agent.
# The Makefile passes the toolchain as the first argument (`sh
# deploy/agent-go.sh $(GO) build ...`); GO selects it too. GOOS defaults to
# linux, where the build is linked statically with zig (musl). Any other
# GOOS uses the host's default C toolchain, so a non-linux host can build
# and run the Agent locally.
set -eu

if [ "$#" -gt 0 ]; then
    case "$1" in
        go|*/go|"${GO:-}")
            positional_go="$1"
            shift
            ;;
    esac
fi
GO_BIN="${GO:-${positional_go:-go}}"

export GOOS="${GOOS:-linux}" CGO_ENABLED=1
if [ -z "${GOARCH:-}" ]; then
    GOARCH="$("$GO_BIN" env GOARCH)" || exit 1
    export GOARCH
fi

if [ "$GOOS" = linux ]; then
    case "$GOARCH" in
        amd64) target=x86_64 ;;
        arm64) target=aarch64 ;;
        386)   target=x86 ;;
        *) echo "Unsupported Agent architecture: $GOARCH" >&2; exit 1 ;;
    esac
    export CC="${ZIG:-zig} cc -target $target-linux-musl"
fi

exec "$GO_BIN" "$@"
