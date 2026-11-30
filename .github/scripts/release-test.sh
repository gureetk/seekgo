#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: test release-names.sh, publish-guard.sh and publish-release.sh without
# publishing anything. gh is a stub, and publish-release.sh runs with
# SEEKGO_DRY_RUN, which prints its gh commands. This is how the tag path is
# tested without pushing a tag.
#
#   sh .github/scripts/release-test.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "release-test: $*" >&2
	exit 1
}

# --- names -------------------------------------------------------------------
sha=abcdef1234567890abcdef1234567890abcdef12
names() { sh "$here/release-names.sh" "$@"; }
expect_names() {
	want=$1
	shift
	got=$(names "$@") || fail "release-names.sh $* failed"
	[ "$got" = "$want" ] || fail "release-names.sh $*: got
$got
want
$want"
}

expect_names 'SEEKGO_KIND=dev
SEEKGO_VERSION=dev-abcdef1
SEEKGO_APK_VERSION=0.0.0_git77
SEEKGO_RELEASE_TAG=dev
SEEKGO_IMAGE_TAGS=dev' refs/heads/main "$sha" 77

expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=1.2.3
SEEKGO_APK_VERSION=1.2.3
SEEKGO_RELEASE_TAG=v1.2.3
SEEKGO_IMAGE_TAGS=1.2.3 latest' refs/tags/v1.2.3 "$sha" 78

expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.1.0
SEEKGO_APK_VERSION=0.1.0
SEEKGO_RELEASE_TAG=v0.1.0
SEEKGO_IMAGE_TAGS=0.1.0 latest' refs/tags/v0.1.0 "$sha" 79

expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=10.20.30
SEEKGO_APK_VERSION=10.20.30
SEEKGO_RELEASE_TAG=v10.20.30
SEEKGO_IMAGE_TAGS=10.20.30 latest' refs/tags/v10.20.30 "$sha" 80

# A pull request builds and tests, and publishes nothing.
expect_names 'SEEKGO_KIND=ci
SEEKGO_VERSION=dev-abcdef1
SEEKGO_APK_VERSION=0.0.0_git81
SEEKGO_RELEASE_TAG=
SEEKGO_IMAGE_TAGS=' refs/pull/5/merge "$sha" 81

# A tag of another form publishes nothing: no names, an error.
for bad in v1.2 v1 v1.2.3-rc1 v1.2.3+build v01.2.3 v1.02.3 v1.2.3.4 V1.2.3 1.2.3 dev latest v1.2.x v; do
	if out=$(names "refs/tags/$bad" "$sha" 82 2>/dev/null); then
		fail "release-names.sh accepted the tag '$bad': $out"
	fi
	[ -z "$out" ] || fail "release-names.sh printed names for the tag '$bad'"
done

# --- the guard, with a gh that answers from the environment -------------------
mkdir "$tmp/bin"
cat >"$tmp/bin/gh" <<'EOF_GH'
#!/bin/sh
# Stub of: gh api repos/<repo>/commits/main --jq .sha
#          gh api repos/<repo>/compare/main...<sha> --jq .status
case $2 in
*/commits/main) echo "$FAKE_MAIN_SHA" ;;
*/compare/main...*) echo "$FAKE_COMPARE_STATUS" ;;
*) echo "gh stub: $*" >&2; exit 1 ;;
esac
EOF_GH
chmod 0755 "$tmp/bin/gh"
guard() { PATH="$tmp/bin:$PATH" GITHUB_REPOSITORY=gureetk/seekgo GITHUB_SHA=$sha sh "$here/publish-guard.sh" "$@" 2>/dev/null; }

[ "$(FAKE_MAIN_SHA=$sha guard dev)" = go ] || fail "dev guard: main's head did not go"
[ "$(FAKE_MAIN_SHA=0123456 guard dev)" = skip ] || fail "dev guard: an older commit did not skip"
for ok in identical behind; do
	[ "$(FAKE_COMPARE_STATUS=$ok guard tag)" = "go" ] || fail "tag guard: '$ok' did not go"
done
for bad in ahead diverged; do
	if FAKE_COMPARE_STATUS=$bad guard tag >/dev/null; then
		fail "tag guard: '$bad' went"
	fi
done
if guard other >/dev/null; then fail "guard accepted an unknown kind"; fi

# --- publishing, as a dry run --------------------------------------------------
dist=$tmp/dist
mkdir "$dist"
# As the workflow has them: the binaries and packages come with a .sha256
# file, install.sh and compose.yaml do not.
for f in seekgo-linux-amd64 seekgo-linux-arm64 fetchfixtures-linux-amd64 seekgo-x86_64.apk seekgo-aarch64.apk; do
	printf 'contents of %s\n' "$f" >"$dist/$f"
	(cd "$dist" && sha256sum "$f" >"$f.sha256")
done
for f in install.sh compose.yaml; do
	printf 'contents of %s\n' "$f" >"$dist/$f"
done

publish() {
	SEEKGO_DRY_RUN=1 GH_REPO=gureetk/seekgo GITHUB_SHA=$sha SEEKGO_NOTES="$tmp/notes-$1.md" \
		SEEKGO_KIND=$1 SEEKGO_RELEASE_TAG=$2 SEEKGO_VERSION=$3 SEEKGO_IMAGE_TAGS=$4 \
		sh "$here/publish-release.sh" "$dist"
}

# The tag path.
out=$(publish tag v1.2.3 1.2.3 "1.2.3 latest") || fail "publishing a tag failed"
echo "$out"
(cd "$dist" && sha256sum -c SHA256SUMS >/dev/null) || fail "SHA256SUMS does not check"
for f in seekgo-linux-amd64 seekgo-linux-arm64 fetchfixtures-linux-amd64 seekgo-x86_64.apk seekgo-aarch64.apk install.sh compose.yaml; do
	grep -q "  $f\$" "$dist/SHA256SUMS" || fail "SHA256SUMS does not list $f"
done
[ "$(grep -c . "$dist/SHA256SUMS")" = 7 ] || fail "SHA256SUMS lists something besides the 7 files"
echo "$out" | grep -q '^gh release create v1.2.3 ' || fail "the tag path does not create the release v1.2.3"
echo "$out" | grep '^gh release create' | grep -q -- '--verify-tag' || fail "the tag path does not verify the tag"
echo "$out" | grep '^gh release create' | grep -q -- '--latest ' || fail "the tag path does not make the release the latest"
echo "$out" | grep '^gh release create' | grep -q "$dist/SHA256SUMS" || fail "SHA256SUMS is not uploaded"
echo "$out" | grep '^gh release create' | grep -q "$dist/seekgo-aarch64.apk " || fail "the .apk is not uploaded"
if echo "$out" | grep -q -e '--prerelease' -e 'release delete' -e '--target'; then
	fail "the tag path deletes, or makes a pre-release, or has a target"
fi
grep -q 'releases/download/v1.2.3/seekgo-linux-' "$tmp/notes-tag.md" || fail "the notes do not name the release's URLs"
grep -q 'SEEKGO_IMAGE=ghcr.io/gureetk/seekgo:1.2.3 ' "$tmp/notes-tag.md" || fail "the notes do not name the image"
head -n 1 "$tmp/notes-tag.md" | grep -qx 'Seekgo 1.2.3.' || fail "the notes' first line"

# The dev path: the same steps, other names.
rm -f "$dist/SHA256SUMS"
out=$(publish dev dev dev-abcdef1 dev) || fail "publishing dev failed"
echo "$out" | grep -q '^gh release delete dev --cleanup-tag --yes' || fail "the dev path does not replace the pre-release"
echo "$out" | grep '^gh release create dev ' | grep -q -e '--prerelease' || fail "dev is not a pre-release"
echo "$out" | grep '^gh release create dev ' | grep -q -e '--latest=false' || fail "dev is the latest release"
echo "$out" | grep '^gh release create dev ' | grep -q "$dist/SHA256SUMS" || fail "dev: SHA256SUMS is not uploaded"
grep -q 'releases/download/dev/seekgo-linux-' "$tmp/notes-dev.md" || fail "the dev notes do not name the dev URLs"
grep -q 'SEEKGO_IMAGE=ghcr.io/gureetk/seekgo:dev ' "$tmp/notes-dev.md" || fail "the dev notes do not name the image dev"

# Nothing to publish for a pull request.
if SEEKGO_DRY_RUN=1 GH_REPO=gureetk/seekgo GITHUB_SHA=$sha SEEKGO_KIND=ci SEEKGO_RELEASE_TAG=x SEEKGO_VERSION=x SEEKGO_IMAGE_TAGS=x \
	sh "$here/publish-release.sh" "$dist" >/dev/null 2>&1; then
	fail "publish-release.sh published for a ci run"
fi
echo "release test passed"
