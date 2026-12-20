#!/bin/sh
# Prints the next release version (X.Y.Z) for the commit at HEAD, or nothing
# when HEAD does not need a release. Run from the repository root.
#
# The conventional commits since the latest vX.Y.Z tag reachable from HEAD
# decide:
#   a BREAKING CHANGE footer or "type!:"  -> major (minor while the major is 0)
#   any feat                              -> minor
#   any fix, perf or build                -> patch
#   anything else (docs, refactor, test, chore, ci, ...) -> no release
# The highest bump of the range wins. .github/workflows/release-tag.yml runs
# this after the CI of a push to main and tags the commit with the result.
set -eu

last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)
range=HEAD
if [ -n "$last" ]; then
    range="$last..HEAD"
fi
subjects=$(git log "$range" --format=%s)
bodies=$(git log "$range" --format=%b)

breaking=0
feature=0
patch=0
if printf '%s\n' "$bodies" | grep -Eq '^BREAKING CHANGE[!: ]'; then
    breaking=1
fi
while IFS= read -r subject; do
    [ -n "$subject" ] || continue
    raw=${subject%%:*}
    [ "$raw" != "$subject" ] || continue
    case "$raw" in
        *!) breaking=1 ;;
    esac
    type=${raw%%(*}
    type=${type%!}
    type=$(printf '%s' "$type" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')
    case "$type" in
        feat|feature) feature=1 ;;
        fix|perf|build) patch=1 ;;
    esac
done <<EOF
$subjects
EOF

[ "$breaking$feature$patch" != 000 ] || exit 0

version=0.0.0
if [ -n "$last" ]; then
    version=${last#v}
    version=${version%%-*}
fi
unreadable() {
    echo "next-version: cannot read X.Y.Z from tag ${last:-<none>}" >&2
    exit 1
}
case "$version" in
    ''|*[!0-9.]*) unreadable ;;
esac
major=${version%%.*}
rest=${version#*.}
minor=${rest%%.*}
patch=${rest#*.}
case "$major$minor$patch" in
    ''|*[!0-9]*) unreadable ;;
esac
[ "$major.$minor.$patch" = "$version" ] || unreadable

if [ "$breaking" = 1 ]; then
    if [ "$major" -ge 1 ]; then
        major=$((major + 1))
        minor=0
    else
        minor=$((minor + 1))
    fi
    patch=0
elif [ "$feature" = 1 ]; then
    minor=$((minor + 1))
    patch=0
else
    patch=$((patch + 1))
fi
printf '%d.%d.%d\n' "$major" "$minor" "$patch"
