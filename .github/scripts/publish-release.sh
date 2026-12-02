#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Publishes the files in a directory as a GitHub release: the rolling dev
# pre-release, or the release of a version tag. The two are the same steps;
# only the names differ (see release-names.sh).
#
#   sh .github/scripts/publish-release.sh <dist dir>
#
# Environment: SEEKGO_KIND (dev or tag), SEEKGO_RELEASE_TAG, SEEKGO_VERSION,
# SEEKGO_IMAGE_TAGS (the notes name the first), GH_REPO (owner/name),
# GITHUB_SHA, and GH_TOKEN for gh. With
# SEEKGO_DRY_RUN set, the gh commands are printed and not run. SEEKGO_NOTES
# names the file for the release notes (default: a temporary file).
#
# The notes of a tag open with that version's entry in CHANGELOG.md (see
# changelog-entry.sh; SEEKGO_CHANGELOG names another file). A tag whose
# version has no entry publishes nothing. The notes of dev do not read it.
set -eu

if [ $# -ne 1 ]; then
	echo "usage: $0 <dist dir>" >&2
	exit 2
fi
here=$(cd "$(dirname "$0")" && pwd)
dist=$1
kind=${SEEKGO_KIND:?}
rtag=${SEEKGO_RELEASE_TAG:?}
version=${SEEKGO_VERSION:?}
image_tags=${SEEKGO_IMAGE_TAGS:?}
repo=${GH_REPO:?}
sha=${GITHUB_SHA:?}
case $kind in
dev | tag) ;;
*)
	echo "publish-release: nothing to publish for kind '$kind'" >&2
	exit 2
	;;
esac

# Before the first check or gh command: a tag without its entry fails here,
# and nothing is published.
entry=
if [ "$kind" = tag ]; then
	entry=$(sh "$here/changelog-entry.sh" "$version") || {
		echo "publish-release: no release notes for $version in CHANGELOG.md; nothing is published" >&2
		exit 1
	}
fi

run_gh() {
	if [ -n "${SEEKGO_DRY_RUN:-}" ]; then
		echo "gh $*"
	else
		gh "$@"
	fi
}

(cd "$dist" && sha256sum -c ./*.sha256)

# One SHA256SUMS for everything that is published: the binaries, the
# packages and the scripts. (The binaries and packages also have their own
# .sha256 file; install.sh and compose.yaml do not.)
sums=$(mktemp)
(
	cd "$dist"
	LC_ALL=C
	for f in *; do
		case $f in
		*.sha256 | SHA256SUMS) ;;
		*) sha256sum "$f" ;;
		esac
	done
) >"$sums"
mv "$sums" "$dist/SHA256SUMS"
chmod 0644 "$dist/SHA256SUMS"
(cd "$dist" && sha256sum -c SHA256SUMS)

base="https://github.com/${repo}/releases/download/${rtag}"
# The notes name the image by the first of its tags: the version for a tag,
# dev for main. (The version of a dev build, dev-1234567, is not a tag.)
image="ghcr.io/$(printf '%s' "$repo" | tr '[:upper:]' '[:lower:]'):${image_tags%% *}"
notes=${SEEKGO_NOTES:-$(mktemp)}
{
	if [ "$kind" = dev ]; then
		printf '%s\n' "Rolling test build of \`main\` at ${sha}. It is replaced on every push to \`main\` and is not a release."
	else
		printf '%s\n' "$entry"
	fi
	sed -e "s#@BASE@#${base}#g" -e "s#@IMAGE@#${image}#g" <<'EOF_NOTES'

`SHA256SUMS` lists every file here. The binaries and the packages also have a `.sha256` file each.

The binary:

```sh
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
wget @BASE@/seekgo-linux-$ARCH @BASE@/seekgo-linux-$ARCH.sha256
sha256sum -c seekgo-linux-$ARCH.sha256
chmod +x seekgo-linux-$ARCH
```

`fetchfixtures-linux-$ARCH` is the engine fixture and probe tool, for example `./fetchfixtures-linux-$ARCH -probe`.

As a service (OpenRC on Alpine, or systemd), as root:

```sh
wget @BASE@/install.sh
sh install.sh seekgo-linux-$ARCH
```

On Alpine there is also a package, as root. It is not signed and does not come from Alpine's repositories, so apk needs `--allow-untrusted`:

```sh
wget @BASE@/seekgo-$(uname -m).apk @BASE@/seekgo-$(uname -m).apk.sha256
sha256sum -c seekgo-$(uname -m).apk.sha256
apk add --allow-untrusted ./seekgo-$(uname -m).apk
```

As a container, with `compose.yaml` from here:

```sh
wget @BASE@/compose.yaml
SEEKGO_IMAGE=@IMAGE@ podman compose up -d
```
EOF_NOTES
} >"$notes"

if [ "$kind" = dev ]; then
	run_gh release delete "$rtag" --cleanup-tag --yes || true
	run_gh release create "$rtag" "$dist"/* --prerelease --latest=false \
		--target "$sha" --title "dev ($(printf '%s' "$sha" | cut -c1-7))" --notes-file "$notes"
else
	latest_flag=--latest=false
	case " $image_tags " in
	*" latest "*) latest_flag=--latest ;;
	esac
	# The tag exists already (the run is for it); gh must not make another.
	run_gh release create "$rtag" "$dist"/* --verify-tag "$latest_flag" \
		--title "Seekgo ${version}" --notes-file "$notes"
fi
run_gh release view "$rtag" --json assets --jq '.assets[] | "\(.name) \(.size)"'
