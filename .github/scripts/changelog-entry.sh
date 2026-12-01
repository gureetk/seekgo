#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# The entry of one version in CHANGELOG.md, without its heading: the lines
# under "## <version>" up to the next "## " heading, with the blank lines at
# both ends cut off. Exits 1 with a reason on stderr when the file has no
# such entry, has two, or the entry is empty.
#
#   sh .github/scripts/changelog-entry.sh <version>
#
# publish-release.sh puts the entry at the top of the notes of a release,
# and the build job runs this first on a tag, so that a tag without an
# entry fails before anything is built for it, let alone published.
#
# SEEKGO_CHANGELOG names another file. The default is CHANGELOG.md at the top
# of the repo, found from this script's own place.
set -eu

if [ $# -ne 1 ]; then
	echo "usage: $0 <version>" >&2
	exit 2
fi
version=$1
if ! printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
	echo "changelog-entry: '$version' is not a version of the form 1.2.3" >&2
	exit 2
fi
here=$(cd "$(dirname "$0")" && pwd)
file=${SEEKGO_CHANGELOG:-$here/../../CHANGELOG.md}
if [ ! -f "$file" ]; then
	echo "changelog-entry: there is no file $file" >&2
	exit 1
fi

# A line that starts a code fence toggles it, and "## " inside a fence is not
# a heading. The exit codes of awk say what was wrong.
rc=0
entry=$(awk -v ver="$version" '
BEGIN { want = "## " ver }
{ line = $0; sub(/\r$/, "", line) }
line ~ /^```/ { fence = !fence }
!fence && line ~ /^## / {
	on = 0
	t = line
	sub(/[ \t]+$/, "", t)
	if (t == want) {
		seen++
		if (seen == 1) on = 1
	}
	next
}
on { n++; buf[n] = line }
END {
	if (seen == 0) exit 2
	if (seen > 1) exit 3
	first = 1
	while (first <= n && buf[first] ~ /^[ \t]*$/) first++
	last = n
	while (last >= first && buf[last] ~ /^[ \t]*$/) last--
	if (last < first) exit 4
	for (i = first; i <= last; i++) print buf[i]
}' "$file") || rc=$?

case $rc in
0) printf '%s\n' "$entry" ;;
2)
	echo "changelog-entry: $file has no entry headed '## $version'" >&2
	exit 1
	;;
3)
	echo "changelog-entry: $file has two entries headed '## $version'" >&2
	exit 1
	;;
4)
	echo "changelog-entry: the entry '## $version' in $file has no text" >&2
	exit 1
	;;
*)
	echo "changelog-entry: awk failed with status $rc on $file" >&2
	exit 1
	;;
esac
