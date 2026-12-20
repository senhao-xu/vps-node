#!/bin/sh
# Link the architecture-specific Cronet archive into the single-file Agent.
set -eu
export GOOS=linux CGO_ENABLED=1
export GOARCH="${GOARCH:-$(go env GOARCH)}"
case "$GOARCH" in
    amd64) target=x86_64 ;;
    arm64) target=aarch64 ;;
    386)   target=x86 ;;
    *) echo "Unsupported Agent architecture: $GOARCH" >&2; exit 1 ;;
esac
export CC="${ZIG:-zig} cc -target $target-linux-musl"
exec "$@"
