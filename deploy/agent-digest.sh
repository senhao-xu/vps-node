#!/bin/sh
# Prints the Agent code digest: a SHA-256 over every file that is compiled
# into panel-agent plus go.mod, go.sum and the Agent build scripts. Build version strings are not part
# of it, so every build of the same Agent code shares one digest.
#
# Both binaries embed it (main.agentDigest and main.panelAgentDigest). The
# panel reports an Agent as outdated, and only offers it a self-update, when
# the two differ. A panel release whose Agent code did not change therefore
# leaves every Agent alone, whatever the version strings say.
#
# The file list comes from `go list`, i.e. from the real import graph and
# build tags. .github/workflows/docker-agent.yml repeats these inputs as the
# path filter that rebuilds the agent image; deploy/agent_digest_test.go
# checks that the two stay in sync. GO selects the toolchain (default: go).
# AGENT_TAGS selects the build tags; the normalized list is part of the
# hashed input, so the same sources built with different tags (e.g. without
# NaiveProxy support) get a different digest and the panel still offers the
# update.
set -eu

cd "$(dirname "$0")/.."
root=$(pwd)
module=$(sed -n 's/^module[[:space:]]*//p' go.mod)
GO_BIN="${GO:-go}"
AGENT_TAGS=${AGENT_TAGS:-with_quic,with_utls,with_wireguard,with_gvisor,with_naive_outbound,with_musl,netgo,osusergo}
normalized_tags=$(printf '%s' "$AGENT_TAGS" | tr ', ' '\n\n' | sed '/^$/d' | LC_ALL=C sort -u | paste -sd, -)

# Files are listed for linux/amd64: the agent has no architecture-specific
# source files, so all release architectures share the digest.
files=$(CGO_ENABLED=1 GOOS=linux GOARCH=amd64 "$GO_BIN" list -deps -tags "$normalized_tags" -f \
    '{{if and (not .Standard) .Module (eq .Module.Path "'"$module"'")}}{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}{{range .EmbedFiles}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}{{end}}' \
    ./cmd/agent)
case "$files" in
    *cmd/agent/main.go*) ;;
    *) echo "agent-digest: go list did not report the agent sources" >&2; exit 1 ;;
esac

{
    printf '%s\n' "$files" | while IFS= read -r file; do
        printf '%s\n' "${file#"$root"/}"
    done
    printf '%s\n' go.mod go.sum deploy/agent-digest.sh deploy/agent-go.sh
} | LC_ALL=C sort | xargs sha256sum | {
    # The normalized build tags are hashed alongside the file digests, so the
    # same sources built with different tags never share a digest.
    printf 'tags=%s\n' "$normalized_tags"
    cat
} | sha256sum | cut -d' ' -f1
