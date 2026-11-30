#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Builds the Alpine packages with nfpm from the binaries CI's build job
# made. Nothing is compiled here. Run from the repo root, with nfpm on PATH:
#
#   sh .github/scripts/apk-build.sh <dist dir> <out dir> <apk version> [arch...]
#
# The architectures are x86_64 and aarch64 (the default is both). The files
# are <out dir>/seekgo-<arch>.apk and a .sha256 file for each.
set -eu

if [ $# -lt 3 ]; then
	echo "usage: $0 <dist dir> <out dir> <apk version> [x86_64|aarch64 ...]" >&2
	exit 2
fi
dist=$1
out=$2
version=$3
shift 3
[ $# -gt 0 ] || set -- x86_64 aarch64

# An apk version: digits and dots, then optionally _git, _p, _rc ... and a number.
case $version in
*[!0-9a-z._]* | '' | .* | *..*)
	echo "apk-build: not an apk version: $version" >&2
	exit 2
	;;
esac
if ! printf '%s\n' "$version" | grep -Eq '^[0-9]+(\.[0-9]+)*(_(alpha|beta|pre|rc|git|p)[0-9]*)?$'; then
	echo "apk-build: not an apk version: $version" >&2
	exit 2
fi
command -v nfpm >/dev/null 2>&1 || { echo "apk-build: nfpm is not on PATH" >&2; exit 2; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The OpenRC script is deploy/seekgo.initd with the package's binary path,
# so there is no second copy to maintain. Exactly one line may change.
sed 's#/usr/local/bin/seekgo#/usr/bin/seekgo#' deploy/seekgo.initd >"$work/seekgo.initd"
changed=$(diff deploy/seekgo.initd "$work/seekgo.initd" | grep -c '^>' || true)
if [ "$changed" -ne 1 ] || grep -q '/usr/local' "$work/seekgo.initd"; then
	echo "apk-build: expected to change one line of deploy/seekgo.initd, changed $changed" >&2
	exit 1
fi
grep -q '^command="/usr/bin/seekgo"$' "$work/seekgo.initd"

rm -rf "$out"
mkdir -p "$out"
for arch in "$@"; do
	case $arch in
	x86_64) goarch=amd64 ;;
	aarch64) goarch=arm64 ;;
	*) echo "apk-build: unknown architecture $arch" >&2; exit 2 ;;
	esac
	(cd "$dist" && sha256sum -c "seekgo-linux-$goarch.sha256")
	SEEKGO_APK_ARCH=$goarch \
		SEEKGO_APK_VERSION=$version \
		SEEKGO_BIN="$dist/seekgo-linux-$goarch" \
		SEEKGO_INITD="$work/seekgo.initd" \
		nfpm package --config deploy/nfpm.yaml --packager apk --target "$out/seekgo-$arch.apk"
	(cd "$out" && sha256sum "seekgo-$arch.apk" >"seekgo-$arch.apk.sha256")
done
ls -l "$out"
