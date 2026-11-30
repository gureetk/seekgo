#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Measure a running Seekgo on its own host, with real engines: the binary's
# size, the service's memory before and after a few searches, and how long
# one page of image results takes to load every picture through /img.
#
#   scripts/measure.sh [base URL] [search text ...]
#   scripts/measure.sh
#   scripts/measure.sh http://127.0.0.1:8087 "red panda" "alpine linux"
#
# Run it on the host the service runs on, as root or as the service's user:
# it reads /proc/<pid>/status. Needs curl. Paste its whole output back.
#
# It is gentle on purpose, because the searches go to real engines from
# your address: 10 searches, web and images in turn, 5 seconds apart, then
# the pictures of one image page, 6 at a time as a browser loads them.
# Environment:
#
#   SEEKGO_PID               the service's process (default: found by name)
#   SEEKGO_MEASURE_SEARCHES  how many searches (default 10)
#   SEEKGO_MEASURE_PAUSE     seconds between two searches (default 5)
#   SEEKGO_MEASURE_PARALLEL  pictures loaded at a time (default 6)
#
# A second run with the same texts is answered from Seekgo's caches (searches
# for 10 minutes, pictures for a week), so give other texts to measure again.
# Exits 0 when the run is complete, whatever the figures are, and 2 when it
# cannot run.
set -eu

die() {
	echo "measure: $*" >&2
	exit 2
}

case ${1:-} in
-h | --help)
	sed -n '3,28p' "$0" | sed 's/^# \{0,1\}//'
	exit 0
	;;
esac

base=${1:-http://127.0.0.1:8087}
base=${base%/}
[ $# -gt 0 ] && shift
[ $# -gt 0 ] || set -- "red panda" "alpine linux" "sourdough bread" "northern lights" \
	"mount fuji" "sea otter" "espresso machine" "bicycle touring" "lighthouse" "wind turbine"

searches=${SEEKGO_MEASURE_SEARCHES:-10}
pause=${SEEKGO_MEASURE_PAUSE:-5}
parallel=${SEEKGO_MEASURE_PARALLEL:-6}
for n in "$searches" "$pause" "$parallel"; do
	case $n in
	'' | *[!0-9]*) die "SEEKGO_MEASURE_SEARCHES, _PAUSE and _PARALLEL must be whole numbers" ;;
	esac
done
if [ "$searches" -lt 1 ] || [ "$searches" -gt 30 ]; then
	die "SEEKGO_MEASURE_SEARCHES must be 1 to 30: more is not gentle"
fi
if [ "$parallel" -lt 1 ] || [ "$parallel" -gt 8 ]; then
	die "SEEKGO_MEASURE_PARALLEL must be 1 to 8"
fi

command -v curl >/dev/null 2>&1 || die "needs curl (apk add curl)"
[ -r /proc/uptime ] || die "needs /proc: run it on the Linux host the service runs on"

pid=${SEEKGO_PID:-}
if [ -z "$pid" ]; then
	pid=$(pgrep -o -x seekgo 2>/dev/null || true)
fi
if [ -z "$pid" ]; then
	pid=$(pidof seekgo 2>/dev/null | awk '{print $NF}' || true)
fi
[ -n "$pid" ] || die "no running seekgo process found; set SEEKGO_PID=<pid>"
case $pid in
*[!0-9]*) die "SEEKGO_PID must be a process number" ;;
esac
[ -r "/proc/$pid/status" ] || die "cannot read /proc/$pid/status: is $pid running, and are you root or its user?"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# now prints the seconds since boot, with hundredths.
now() { awk '{print $1}' /proc/uptime; }

# since prints the seconds from $1 to $2 with two decimals.
since() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.2f", b - a }'; }

# mb prints a number of kB as MB with one decimal.
mb() { awk -v k="$1" 'BEGIN { printf "%.1f", k / 1024 }'; }

# mem prints one line of the memory table: VmRSS and VmHWM of the service.
mem() {
	[ -r "/proc/$pid/status" ] || die "process $pid has gone: did the service restart?"
	kb=$(awk '/^VmRSS:/ { r = $2 } /^VmHWM:/ { h = $2 } END { print r + 0, h + 0 }' "/proc/$pid/status")
	printf '%-28s VmRSS %6s MB   VmHWM %6s MB\n' "$1" "$(mb "${kb% *}")" "$(mb "${kb#* }")"
}

curl -fsS -o /dev/null --max-time 10 "$base/healthz" || die "no answer from $base/healthz"

echo "seekgo measure: $base, process $pid, $(date -u '+%Y-%m-%d %H:%M UTC')"
exe=/proc/$pid/exe
if size=$(wc -c <"$exe" 2>/dev/null) && [ -n "$size" ]; then
	path=$(readlink "$exe" 2>/dev/null || echo "$exe")
	echo "binary: $path, $size bytes ($(mb $((size / 1024))) MB)"
	case ${path##*/} in
	seekgo*)
		version=$("$exe" -version 2>/dev/null || true)
		[ -z "$version" ] || echo "version: $version"
		;;
	esac
else
	echo "binary: cannot read $exe (run as root for its size)"
fi
echo "host: $(uname -m), $(awk '/^MemTotal:/ { printf "%.0f MB RAM", $2 / 1024 }' /proc/meminfo 2>/dev/null || echo "RAM unknown")"
echo
mem "before the searches"

images_page=
images_query=
i=0
while [ "$i" -lt "$searches" ]; do
	i=$((i + 1))
	[ "$i" -eq 1 ] || sleep "$pause"
	# The i-th text, going round the list.
	k=$(((i - 1) % $# + 1))
	j=0
	query=
	for w in "$@"; do
		j=$((j + 1))
		[ "$j" -ne "$k" ] || query=$w
	done
	page=$tmp/page.$i
	if [ $((i % 2)) -eq 1 ]; then
		kind=web marker='class="result"' unit=results
		out=$(curl -sS -G -o "$page" -w '%{http_code} %{time_total}' --max-time 30 \
			--data-urlencode "q=$query" "$base/search" 2>/dev/null) || out="000 0"
	else
		kind=images marker='class="tile"' unit=pictures
		out=$(curl -sS -G -o "$page" -w '%{http_code} %{time_total}' --max-time 30 \
			--data-urlencode "q=$query" --data-urlencode "categories=images" "$base/search" 2>/dev/null) || out="000 0"
	fi
	code=${out% *}
	took=$(awk -v t="${out#* }" 'BEGIN { printf "%.2f", t }')
	count=0
	notice=
	if [ -s "$page" ]; then
		count=$(grep -o "$marker" "$page" | wc -l | tr -d ' ')
		notice=$(sed -n 's/.*<p class="notice"[^>]*>\([^<]*\).*/\1/p' "$page" | head -n 1)
	fi
	printf '%2d %-6s HTTP %s  %5s s  %4s %-8s  %s\n' "$i" "$kind" "$code" "$took" "$count" "$unit" "\"$query\"${notice:+  [$notice]}"
	if [ "$kind" = images ] && [ -z "$images_page" ] && [ "$code" = 200 ] && [ "$count" -gt 0 ]; then
		images_page=$page
		images_query=$query
	fi
done
mem "after $searches searches"
echo

if [ -z "$images_page" ]; then
	echo "pictures: no image search gave a page with pictures, so none were loaded"
	exit 0
fi

# Every picture of that page, as the page names them: signed /img paths.
grep -o 'src="/img?[^"]*"' "$images_page" | sed 's/^src="//; s/"$//; s/&amp;/\&/g' >"$tmp/pictures"
total=$(wc -l <"$tmp/pictures" | tr -d ' ')
while IFS= read -r path; do
	printf 'url = "%s%s"\noutput = "/dev/null"\n' "$base" "$path"
done <"$tmp/pictures" >"$tmp/curl.conf"

if curl --help all 2>/dev/null | grep -q -- '--parallel-max'; then
	how="$parallel at a time"
	t0=$(now)
	curl -sS --parallel --parallel-max "$parallel" --max-time 30 -K "$tmp/curl.conf" \
		-w '%{http_code} %{size_download}\n' >"$tmp/codes" 2>/dev/null || true
	t1=$(now)
else
	how="one at a time: this curl has no --parallel"
	t0=$(now)
	curl -sS --max-time 30 -K "$tmp/curl.conf" \
		-w '%{http_code} %{size_download}\n' >"$tmp/codes" 2>/dev/null || true
	t1=$(now)
fi
echo "pictures of \"$images_query\": $total on the page, loaded through /img $how"
awk -v total="$total" -v took="$(since "$t0" "$t1")" '
	{ seen++; if ($1 == 200) { ok++; bytes += $2 } else bad[$1]++ }
	END {
		failed = total - ok
		printf "loaded %d, failed %d, %.1f MB in %s s\n", ok, failed, bytes / 1048576, took
		for (c in bad) printf "  HTTP %s: %d%s\n", c, bad[c], (c == 429 ? "  (the [limits] images allowance)" : (c == "000" ? "  (no answer in time)" : ""))
		if (seen < total) printf "  no answer at all: %d\n", total - seen
	}' "$tmp/codes"
mem "after the pictures"
