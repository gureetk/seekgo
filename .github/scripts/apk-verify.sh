#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: look inside the packages apk-build.sh made. An .apk is gzip'd tar
# streams, one after the other, so tar reads the whole file.
#
#   sh .github/scripts/apk-verify.sh <dist dir> <out dir> <apk version>
set -eu

if [ $# -ne 3 ]; then
	echo "usage: $0 <dist dir> <out dir> <apk version>" >&2
	exit 2
fi
dist=$1
out=$2
version=$3
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "apk-verify: $*" >&2
	exit 1
}

for arch in x86_64 aarch64; do
	case $arch in
	x86_64) goarch=amd64 ;;
	aarch64) goarch=arm64 ;;
	esac
	apk=$out/seekgo-$arch.apk
	(cd "$out" && sha256sum -c "seekgo-$arch.apk.sha256")
	d=$tmp/$arch
	mkdir -p "$d"
	tar --warning=no-unknown-keyword -xzf "$apk" -C "$d"
	tar --warning=no-unknown-keyword -tzvf "$apk"

	pkginfo=$d/.PKGINFO
	grep -qx 'pkgname = seekgo' "$pkginfo" || fail "$arch: pkgname"
	grep -qx "pkgver = $version-r0" "$pkginfo" || fail "$arch: pkgver is not $version-r0: $(grep '^pkgver' "$pkginfo")"
	grep -qx "arch = $arch" "$pkginfo" || fail "$arch: arch"
	grep -qx 'license = AGPL-3.0-or-later' "$pkginfo" || fail "$arch: license"
	grep -qx 'depend = openrc' "$pkginfo" || fail "$arch: depend"

	# Every file of the package is what the build job and the repo hold.
	cmp "$d/usr/bin/seekgo" "$dist/seekgo-linux-$goarch" || fail "$arch: /usr/bin/seekgo is not the build job's binary"
	cmp "$d/usr/share/licenses/seekgo/LICENSE" LICENSE || fail "$arch: licence"
	cmp "$d/etc/logrotate.d/seekgo" deploy/seekgo.logrotate || fail "$arch: logrotate"
	cmp "$d/etc/seekgo/config.toml" deploy/config.toml || fail "$arch: config.toml"
	sed 's#/usr/local/bin/seekgo#/usr/bin/seekgo#' deploy/seekgo.initd | cmp - "$d/etc/init.d/seekgo" || fail "$arch: init script"
	test -x "$d/usr/bin/seekgo" || fail "$arch: binary is not executable"
	test -x "$d/etc/init.d/seekgo" || fail "$arch: init script is not executable"
	for s in pre-install post-install post-upgrade pre-deinstall; do
		test -s "$d/.$s" || fail "$arch: no .$s script"
	done
	cmp "$d/.pre-install" deploy/apk/pre-install.sh || fail "$arch: pre-install script"
	cmp "$d/.post-install" deploy/apk/post-install.sh || fail "$arch: post-install script"
	cmp "$d/.post-upgrade" deploy/apk/post-install.sh || fail "$arch: post-upgrade script"
	cmp "$d/.pre-deinstall" deploy/apk/pre-deinstall.sh || fail "$arch: pre-deinstall script"
done
echo "apk-verify: both packages hold what the build job and the repo hold"
