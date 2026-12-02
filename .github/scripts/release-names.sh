#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# What a CI run is called, from the ref it runs on. The dev path (main) and
# the tag path (v1.2.3) are the same steps with different names; this is
# where the names come from. Prints NAME=value lines, for $GITHUB_ENV:
#
#   sh .github/scripts/release-names.sh <ref> <sha> <run number> >>"$GITHUB_ENV"
#
#   SEEKGO_KIND         dev (main), tag (v1.2.3), or ci (anything else: pull requests)
#   SEEKGO_VERSION      what `seekgo -version` and the image label say
#   SEEKGO_APK_VERSION  an apk version
#   SEEKGO_RELEASE_TAG  the GitHub release: dev, or v1.2.3; empty for ci
#   SEEKGO_IMAGE_TAGS   the image's tags, separated by spaces; empty for ci
#
# A tag that is not exactly v1.2.3 (no leading zeros, nothing after) gets
# an error and no names: nothing is published for it.
set -eu

if [ $# -ne 3 ]; then
	echo "usage: $0 <ref> <sha> <run number>" >&2
	exit 2
fi
ref=$1
sha=$2
run=$3
short=$(printf '%s' "$sha" | cut -c1-7)

case $ref in
refs/heads/main)
	kind=dev
	;;
refs/tags/*)
	tag=${ref#refs/tags/}
	if ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
		echo "release-names: the tag '$tag' is not of the form v1.2.3; nothing is published for it" >&2
		exit 1
	fi
	kind=tag
	;;
*)
	kind=ci
	;;
esac

is_latest_tag() {
	cur=${1#v}
	IFS=. read -r cmaj cmin cpat <<EOF
$cur
EOF
	git tag -l 'v*' 2>/dev/null | while IFS= read -r other; do
		printf '%s\n' "$other" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || continue
		o=${other#v}
		IFS=. read -r omaj omin opat <<EOF
$o
EOF
		if [ "$omaj" -gt "$cmaj" ] ||
			{ [ "$omaj" -eq "$cmaj" ] && [ "$omin" -gt "$cmin" ]; } ||
			{ [ "$omaj" -eq "$cmaj" ] && [ "$omin" -eq "$cmin" ] && [ "$opat" -gt "$cpat" ]; }; then
			exit 1
		fi
	done
}

case $kind in
tag)
	version=${tag#v}
	apk_version=$version
	release_tag=$tag
	if is_latest_tag "$tag"; then
		image_tags="$version latest"
	else
		image_tags=$version
	fi
	;;
dev)
	version=dev-$short
	apk_version=0.0.0_git$run
	release_tag=dev
	image_tags=dev
	;;
ci)
	version=dev-$short
	apk_version=0.0.0_git$run
	release_tag=
	image_tags=
	;;
esac

printf 'SEEKGO_KIND=%s\n' "$kind"
printf 'SEEKGO_VERSION=%s\n' "$version"
printf 'SEEKGO_APK_VERSION=%s\n' "$apk_version"
printf 'SEEKGO_RELEASE_TAG=%s\n' "$release_tag"
printf 'SEEKGO_IMAGE_TAGS=%s\n' "$image_tags"
