#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Checks scripts/measure.sh against a local stub that serves a canned
# /search page and a canned /img picture. The stub is also the process
# whose memory is read. No live engine is asked.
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

port=${MEASURE_STUB_PORT:-18088}
# python3 -m http.server ignores the query string, so /search, /img and
# /healthz are these files. The page is both kinds of results page at once.
cat >"$dir/search" <<'HTML'
<p class="notice" role="status">No answer from Brave. <a href="/engines">engine status</a></p>
<article class="result"><a href="https://a.example/">A</a></article>
<article class="result"><a href="https://b.example/">B</a></article>
<a class="tile" href="https://a.example/"><img class="thumb" src="/img?u=YQ&amp;s=c2ln" alt="" loading="lazy"></a>
<a class="tile" href="https://b.example/"><img class="thumb" src="/img?u=Yg&amp;s=c2ln" alt="" loading="lazy"></a>
<a class="tile" href="https://c.example/"><img class="thumb" src="/img?u=Yw&amp;s=c2ln" alt="" loading="lazy"></a>
HTML
printf 'ok\n' >"$dir/healthz"
head -c 2048 /dev/zero >"$dir/img"

python3 -m http.server --bind 127.0.0.1 --directory "$dir" "$port" >/dev/null 2>&1 &
pid=$!
i=0
until curl -fs -o /dev/null "http://127.0.0.1:$port/healthz"; do
	i=$((i + 1))
	[ "$i" -lt 50 ] || { echo "stub did not start" >&2; exit 1; }
	sleep 0.1
done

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

# shellcheck disable=SC2329 # run through expect
run() { env SEEKGO_PID="$pid" SEEKGO_MEASURE_PAUSE=0 SEEKGO_MEASURE_SEARCHES=4 "$@"; }
url=http://127.0.0.1:$port

env SEEKGO_PID="$pid" SEEKGO_MEASURE_PAUSE=0 SEEKGO_MEASURE_SEARCHES=4 sh scripts/measure.sh "$url/" "red panda" || true
expect "memory before" 0 "before the searches          VmRSS" run sh scripts/measure.sh "$url"
expect "memory after" 0 "after 4 searches" run sh scripts/measure.sh "$url"
expect "a web search" 0 ' 1 web    HTTP 200' run sh scripts/measure.sh "$url"
expect "its results and notice" 0 '   2 results   "red panda"  [No answer from Brave. ]' run sh scripts/measure.sh "$url"
expect "an image search" 0 '   3 pictures  "alpine linux"' run sh scripts/measure.sh "$url"
expect "own texts, going round" 0 ' 3 web    HTTP 200' run sh scripts/measure.sh "$url" "one text" "another"
expect "own texts" 0 '"another"' run sh scripts/measure.sh "$url" "one text" "another"
expect "pictures" 0 'pictures of "alpine linux": 3 on the page' run sh scripts/measure.sh "$url"
expect "pictures loaded" 0 "loaded 3, failed 0, 0.0 MB in " run sh scripts/measure.sh "$url"
expect "memory after the pictures" 0 "after the pictures" run sh scripts/measure.sh "$url"
expect "one at a time" 0 "loaded 3, failed 0" run env SEEKGO_MEASURE_PARALLEL=1 sh scripts/measure.sh "$url"
expect "the process by name" 2 "SEEKGO_PID must be a process number" env SEEKGO_PID=seekgo sh scripts/measure.sh "$url"
expect "too many searches" 2 "must be 1 to 30" env SEEKGO_PID="$pid" SEEKGO_MEASURE_SEARCHES=31 sh scripts/measure.sh "$url"
expect "not a number" 2 "must be whole numbers" env SEEKGO_PID="$pid" SEEKGO_MEASURE_PAUSE=1.5 sh scripts/measure.sh "$url"
expect "a process that is gone" 2 "cannot read /proc/999999999/status" env SEEKGO_PID=999999999 sh scripts/measure.sh "$url"
expect "help" 0 "scripts/measure.sh [base URL] [search text ...]" sh scripts/measure.sh --help

rm "$dir/img"
expect "pictures that fail" 0 "loaded 0, failed 3" run sh scripts/measure.sh "$url"
expect "why they fail" 0 "HTTP 404: 3" run sh scripts/measure.sh "$url"
: >"$dir/search"
expect "no pictures" 0 "no image search gave a page with pictures" run sh scripts/measure.sh "$url"
rm "$dir/search"
expect "searches that fail" 0 ' 1 web    HTTP 404' run sh scripts/measure.sh "$url"
kill "$pid" && wait "$pid" 2>/dev/null || true
expect "no server" 2 "no answer from" env SEEKGO_PID=$$ SEEKGO_MEASURE_PAUSE=0 sh scripts/measure.sh "$url"
pid=

exit "$fail"
