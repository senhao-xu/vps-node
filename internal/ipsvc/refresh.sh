#!/usr/bin/env bash
# Regenerates the service range files in internal/ipsvc/data/.
#
# Usage:
#   bash internal/ipsvc/refresh.sh
#
# Telegram comes from the official cidr.txt; every other service comes from a
# MetaCubeX meta-rules-dat clash-text geoip list. Each file is rewritten in
# full, in upstream order, with its source URL and fetch date on the first
# line. private.txt is hand-written and is never touched. Nothing is written
# unless every download succeeded and matched the expected format.
set -euo pipefail

cd "$(dirname "$0")"

TELEGRAM_URL='https://core.telegram.org/resources/cidr.txt'
METACUBEX_BASE='https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/geoip'
FETCHED=$(date -u +%Y-%m-%d)

fetch() {
	curl -fsSL --retry 3 --max-time 60 "$1" | tr -d '\r'
}

count_lines() {
	printf '%s\n' "$1" | grep -c . || true
}

telegram_body() {
	local body cidrs
	body=$(fetch "$TELEGRAM_URL" | sed -e 's/[[:space:]]*$//' -e '/^$/d')
	cidrs=$(printf '%s\n' "$body" | grep -E '^[0-9a-fA-F:.]+/[0-9]+$' || true)
	if [ -z "$cidrs" ] || [ "$body" != "$cidrs" ]; then
		echo "telegram: unexpected response from $TELEGRAM_URL" >&2
		return 1
	fi
	printf '%s\n' "$cidrs"
}

metacubex_body() {
	local key=$1 url="$METACUBEX_BASE/$1.yaml" body entries cidrs
	body=$(fetch "$url")
	entries=$(printf '%s\n' "$body" | grep -E '^[[:space:]]+-[[:space:]]' || true)
	cidrs=$(printf '%s\n' "$entries" | sed -nE 's/^[[:space:]]+-[[:space:]]*['"'"'"]?([0-9a-fA-F:.]+\/[0-9]+)['"'"'"]?[[:space:]]*$/\1/p')
	if [ -z "$cidrs" ] || [ "$(count_lines "$entries")" -ne "$(count_lines "$cidrs")" ]; then
		echo "$key: unexpected response from $url" >&2
		return 1
	fi
	printf '%s\n' "$cidrs"
}

write_data() {
	local key=$1 url=$2 body=$3
	{
		echo "# Source: $url (fetched $FETCHED)"
		printf '%s\n' "$body"
	} >"data/$key.txt"
	echo "data/$key.txt: $(count_lines "$body") ranges"
}

telegram=$(telegram_body)
google=$(metacubex_body google)
netflix=$(metacubex_body netflix)
facebook=$(metacubex_body facebook)
twitter=$(metacubex_body twitter)
cloudflare=$(metacubex_body cloudflare)

write_data telegram "$TELEGRAM_URL" "$telegram"
write_data google "$METACUBEX_BASE/google.yaml" "$google"
write_data netflix "$METACUBEX_BASE/netflix.yaml" "$netflix"
write_data facebook "$METACUBEX_BASE/facebook.yaml" "$facebook"
write_data twitter "$METACUBEX_BASE/twitter.yaml" "$twitter"
write_data cloudflare "$METACUBEX_BASE/cloudflare.yaml" "$cloudflare"

echo "Verify with: go test ./internal/ipsvc/"
