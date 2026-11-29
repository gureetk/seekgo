#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Builds the release dependency set: copies go.mod and go.sum to
# go.release.mod and go.release.sum, then applies the upgrades listed in
# deploy/release-upgrades.txt. Use the result with -modfile=go.release.mod
# (Go then reads go.release.sum). It needs a Go new enough for those
# modules, which may be newer than go.mod's own go line.
set -eu

cd "$(dirname "$0")/../.."
cp go.mod go.release.mod
cp go.sum go.release.sum

mods=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' deploy/release-upgrades.txt | grep -v '^$' || true)
if [ -z "$mods" ]; then
	echo "release-deps: no upgrades listed; the release set is the base set"
	exit 0
fi
for m in $mods; do
	case "$m" in
	*@v*) ;;
	*)
		echo "release-deps: want module@version, got: $m" >&2
		exit 1
		;;
	esac
done

# The list is word-split on purpose: one argument per module.
# shellcheck disable=SC2086
go get -modfile=go.release.mod $mods

echo "release-deps: go.release.mod differs from go.mod by:"
diff go.mod go.release.mod || true
