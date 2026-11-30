#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Sets up the build context of the Dockerfile from CI's build output: the
# two seekgo binaries (checked against their SHA-256 files), the licence and
# an empty directory that becomes /var/cache/seekgo in the image.
#
# Run from the repo root:
#   sh .github/scripts/image-context.sh dist ctx
set -eu

if [ $# -ne 2 ]; then
	echo "usage: $0 <dist dir> <context dir>" >&2
	exit 2
fi
dist=$1
ctx=$2

rm -rf "$ctx"
mkdir -p "$ctx/cache"
for arch in amd64 arm64; do
	(cd "$dist" && sha256sum -c "seekgo-linux-$arch.sha256")
	cp "$dist/seekgo-linux-$arch" "$ctx/seekgo-linux-$arch"
done
cp LICENSE "$ctx/LICENSE"
ls -l "$ctx"
