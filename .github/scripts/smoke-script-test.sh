#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Checks scripts/smoke.sh against a local stub that serves a canned
# /search answer. No live engine is asked.
set -eu
cd "$(dirname "$0")/../.."

dir=$(mktemp -d)
pid=
# shellcheck disable=SC2329 # run by the trap below
cleanup() {
	[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	rm -rf "$dir"
}
trap cleanup EXIT

port=${SMOKE_STUB_PORT:-18087}
mkdir -p "$dir/full" "$dir/empty"
# python3 -m http.server ignores the query string, so /search is this file.
cat >"$dir/full/search" <<'JSON'
{"query":"rust programming","number_of_results":2,"results":[{"url":"https://rust-lang.org/","title":"Rust","content":"x","engine":"bing","engines":["bing"],"positions":[1],"score":1,"category":"general"},{"url":"https://doc.rust-lang.org/book/","title":"Book","content":"y","engine":"bing","engines":["bing"],"positions":[2],"score":0.5,"category":"general"}],"infoboxes":[],"suggestions":[],"unresponsive_engines":[["brave","timeout"],["mojeek","captcha"]]}
JSON
cat >"$dir/empty/search" <<'JSON'
{"query":"zqxj","number_of_results":0,"results":[],"infoboxes":[],"suggestions":[],"unresponsive_engines":[]}
JSON

serve() {
	[ -n "$pid" ] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null || true
	python3 -m http.server --bind 127.0.0.1 --directory "$1" "$port" >/dev/null 2>&1 &
	pid=$!
	i=0
	until curl -fs -o /dev/null "http://127.0.0.1:$port/search"; do
		i=$((i + 1))
		[ "$i" -lt 50 ] || { echo "stub did not start" >&2; exit 1; }
		sleep 0.1
	done
}

fail=0
expect() { # name, wanted exit code, wanted output (grep -F), command...
	name=$1 want=$2 text=$3
	shift 3
	set +e
	out=$("$@" 2>&1)
	got=$?
	set -e
	if [ "$got" -ne "$want" ] || ! printf '%s\n' "$out" | grep -qF -- "$text"; then
		echo "FAIL $name: exit $got (want $want), output:" >&2
		printf '%s\n' "$out" >&2
		fail=1
	else
		echo "ok   $name"
	fi
}

serve "$dir/full"
for p in jq python3; do
	expect "results with $p" 0 "results: 2" env SEEKGO_SMOKE_PARSER=$p sh scripts/smoke.sh "http://127.0.0.1:$port/" "rust programming"
	expect "unresponsive with $p" 0 "unresponsive: brave (timeout), mojeek (captcha)" env SEEKGO_SMOKE_PARSER=$p sh scripts/smoke.sh "http://127.0.0.1:$port"
done
serve "$dir/empty"
for p in jq python3; do
	expect "no results with $p" 1 "unresponsive: none" env SEEKGO_SMOKE_PARSER=$p sh scripts/smoke.sh "http://127.0.0.1:$port" zqxj
done
printf 'not json' >"$dir/empty/search"
expect "not JSON" 2 "not Seekgo's JSON" sh scripts/smoke.sh "http://127.0.0.1:$port"
rm "$dir/empty/search"
expect "HTTP 404" 2 "HTTP 404" sh scripts/smoke.sh "http://127.0.0.1:$port"
kill "$pid" && wait "$pid" 2>/dev/null || true
pid=
expect "no server" 2 "no answer from" sh scripts/smoke.sh "http://127.0.0.1:$port"
expect "usage" 2 "usage:" sh scripts/smoke.sh

exit "$fail"
