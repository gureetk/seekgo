#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Smoke test of a running Seekgo: ask for one search as JSON and print the
# number of results and any unresponsive engines.
#
#   scripts/smoke.sh <base URL> [query]
#   scripts/smoke.sh http://127.0.0.1:8087 "rust programming"
#
# The server needs [api] enabled = true. Needs curl, and jq or python3.
# Exits 0 when there is at least one result, 1 when there are none, and 2
# when the request or the answer is wrong.
set -eu

if [ $# -lt 1 ] || [ $# -gt 2 ]; then
	echo "usage: $0 <base URL> [query]" >&2
	exit 2
fi
base=${1%/}
query=${2:-rust programming}

if ! command -v curl >/dev/null 2>&1; then
	echo "smoke: needs curl" >&2
	exit 2
fi
# SEEKGO_SMOKE_PARSER=jq or python3 picks one; CI tests both.
parser=${SEEKGO_SMOKE_PARSER:-}
if [ -z "$parser" ]; then
	if command -v jq >/dev/null 2>&1; then
		parser=jq
	elif command -v python3 >/dev/null 2>&1; then
		parser=python3
	else
		echo "smoke: needs jq or python3 to read the JSON" >&2
		exit 2
	fi
fi

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

status=$(curl -sS -G -o "$tmp" -w '%{http_code}' \
	--data-urlencode "q=$query" --data-urlencode "format=json" \
	"$base/search") || {
	echo "smoke: no answer from $base" >&2
	exit 2
}
case $status in
200) ;;
403)
	echo "smoke: HTTP 403: is [api] enabled = true set?" >&2
	exit 2
	;;
*)
	echo "smoke: HTTP $status from $base/search" >&2
	head -c 300 "$tmp" >&2
	echo >&2
	exit 2
	;;
esac

# Two lines: the count, then the unresponsive engines as "id (reason)".
if [ "$parser" = jq ]; then
	out=$(jq -r '(.results | length),
		([.unresponsive_engines[] | "\(.[0]) (\(.[1]))"] | join(", "))' "$tmp") || {
		echo "smoke: the answer is not Seekgo's JSON" >&2
		exit 2
	}
else
	out=$(python3 -I -c '
import json, sys
d = json.load(open(sys.argv[1]))
print(len(d["results"]))
print(", ".join("%s (%s)" % (e[0], e[1]) for e in d["unresponsive_engines"]))
' "$tmp" 2>/dev/null) || {
		echo "smoke: the answer is not Seekgo's JSON" >&2
		exit 2
	}
fi
count=$(printf '%s\n' "$out" | sed -n 1p)
unresponsive=$(printf '%s\n' "$out" | sed -n 2p)

echo "query: $query"
echo "results: $count"
echo "unresponsive: ${unresponsive:-none}"
[ "$count" -gt 0 ]
