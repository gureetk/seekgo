#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Check that the copies embedded in install.sh match the files in deploy/.
# Run from the repo root: sh deploy/check-install-sync.sh
set -eu

status=0
check() {
	marker=$1
	file=$2
	sed -n "/<<'$marker'\$/,/^$marker\$/p" deploy/install.sh | sed '1d;$d' >"$tmp"
	if [ ! -s "$tmp" ]; then
		echo "install.sh has no $marker block" >&2
		status=1
	elif ! diff -u "$file" "$tmp"; then
		echo "install.sh's $marker block differs from $file" >&2
		status=1
	fi
}

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
check EOF_CONFIG deploy/config.toml
check EOF_INITD deploy/seekgo.initd
check EOF_LOGROTATE deploy/seekgo.logrotate
check EOF_SERVICE deploy/seekgo.service
[ "$status" = 0 ] && echo "install.sh matches deploy/"
exit "$status"
