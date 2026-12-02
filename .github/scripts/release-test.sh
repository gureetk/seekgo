#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: test release-names.sh, publish-guard.sh, changelog-entry.sh and
# publish-release.sh without publishing anything. gh is a stub, and publish-release.sh runs with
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
# Run release-names.sh in a controlled temporary git repo so tests do not
# depend on tags in the real checkout.
repo=$tmp/repo
mkdir "$repo"
git -C "$repo" init -q
git -C "$repo" -c user.name=t -c user.email=t@t commit --allow-empty -m init -q

names() { (cd "$repo" && sh "$here/release-names.sh" "$@"); }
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

# First tag ever (no existing tags, and with itself present): gets latest.
expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.1.0
SEEKGO_APK_VERSION=0.1.0
SEEKGO_RELEASE_TAG=v0.1.0
SEEKGO_IMAGE_TAGS=0.1.0 latest' refs/tags/v0.1.0 "$sha" 79

git -C "$repo" tag v0.1.0
git -C "$repo" tag dev
git -C "$repo" tag v99.0.0-rc1
expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.1.0
SEEKGO_APK_VERSION=0.1.0
SEEKGO_RELEASE_TAG=v0.1.0
SEEKGO_IMAGE_TAGS=0.1.0 latest' refs/tags/v0.1.0 "$sha" 79

# Higher tag: v0.9.0, then v0.10.0 (numeric comparison: 10 > 9), then v1.2.3 and v10.20.30.
git -C "$repo" tag v0.9.0
expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.9.0
SEEKGO_APK_VERSION=0.9.0
SEEKGO_RELEASE_TAG=v0.9.0
SEEKGO_IMAGE_TAGS=0.9.0 latest' refs/tags/v0.9.0 "$sha" 79

git -C "$repo" tag v0.10.0
expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.10.0
SEEKGO_APK_VERSION=0.10.0
SEEKGO_RELEASE_TAG=v0.10.0
SEEKGO_IMAGE_TAGS=0.10.0 latest' refs/tags/v0.10.0 "$sha" 79

# Lower tags once v0.10.0 exists: no latest.
expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.9.0
SEEKGO_APK_VERSION=0.9.0
SEEKGO_RELEASE_TAG=v0.9.0
SEEKGO_IMAGE_TAGS=0.9.0' refs/tags/v0.9.0 "$sha" 79

expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=0.1.1
SEEKGO_APK_VERSION=0.1.1
SEEKGO_RELEASE_TAG=v0.1.1
SEEKGO_IMAGE_TAGS=0.1.1' refs/tags/v0.1.1 "$sha" 79

expect_names 'SEEKGO_KIND=tag
SEEKGO_VERSION=1.2.3
SEEKGO_APK_VERSION=1.2.3
SEEKGO_RELEASE_TAG=v1.2.3
SEEKGO_IMAGE_TAGS=1.2.3 latest' refs/tags/v1.2.3 "$sha" 78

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

# --- the changelog -------------------------------------------------------------
# An entry runs from its heading to the next "## " heading, and a "## " inside
# a code fence is not a heading.
cat >"$tmp/CHANGELOG.md" <<'EOF_CL'
# Changelog

## 1.2.4

The entry of another version.

## 1.2.3

The first line of the entry.

- A list item.
- Another one, with `code` and @BASE@.

```sh
## not a heading: it is inside a fence
```

Engines change their pages.

## 1.2.2

An older entry.

## 1.2.1   

An entry whose heading has spaces after it.

## 1.2.0

## 1.1.9

First of two.

## 1.1.9

Second of two.
EOF_CL
cat >"$tmp/entry-1.2.3.txt" <<'EOF_ENTRY'
The first line of the entry.

- A list item.
- Another one, with `code` and @BASE@.

```sh
## not a heading: it is inside a fence
```

Engines change their pages.
EOF_ENTRY
entry() { SEEKGO_CHANGELOG="$tmp/CHANGELOG.md" sh "$here/changelog-entry.sh" "$@"; }

entry 1.2.3 >"$tmp/got-entry.txt" || fail "changelog-entry.sh failed for 1.2.3"
cmp -s "$tmp/got-entry.txt" "$tmp/entry-1.2.3.txt" || fail "changelog-entry.sh 1.2.3 gave
$(cat "$tmp/got-entry.txt")
want
$(cat "$tmp/entry-1.2.3.txt")"
[ "$(entry 1.2.2)" = "An older entry." ] || fail "changelog-entry.sh 1.2.2: $(entry 1.2.2)"
[ "$(entry 1.2.1)" = "An entry whose heading has spaces after it." ] || fail "changelog-entry.sh 1.2.1 does not read a heading with spaces after it"
for bad in 1.2.5 1.2 1.2.30 1.2.0 1.1.9 v1.2.3 1.2.3-rc1 ''; do
	if out=$(entry "$bad" 2>/dev/null); then
		fail "changelog-entry.sh gave an entry for '$bad': $out"
	fi
	[ -z "$out" ] || fail "changelog-entry.sh printed text for '$bad'"
done
if SEEKGO_CHANGELOG="$tmp/missing.md" sh "$here/changelog-entry.sh" 1.2.3 >/dev/null 2>&1; then
	fail "changelog-entry.sh found an entry in a file that is not there"
fi
# The repo's own file has the entry for the first release.
sh "$here/changelog-entry.sh" 0.1.0 >/dev/null || fail "CHANGELOG.md has no entry for 0.1.0"

# --- publishing, as a dry run --------------------------------------------------
changelog=$tmp/CHANGELOG.md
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
		SEEKGO_CHANGELOG=$changelog SEEKGO_KIND=$1 SEEKGO_RELEASE_TAG=$2 SEEKGO_VERSION=$3 SEEKGO_IMAGE_TAGS=$4 \
		sh "$here/publish-release.sh" "$dist"
}

# A tag whose version has no entry fails before anything is published: no gh
# command, no SHA256SUMS and no notes.
rm -f "$dist/SHA256SUMS" "$tmp/notes-tag.md"
if out=$(publish tag v1.2.5 1.2.5 "1.2.5 latest" 2>&1); then
	fail "a tag with no entry in the changelog was published: $out"
fi
echo "$out" | grep -q 'CHANGELOG.md' || fail "the failure does not name CHANGELOG.md: $out"
if echo "$out" | grep -q '^gh '; then fail "a tag with no entry ran gh: $out"; fi
[ ! -e "$dist/SHA256SUMS" ] || fail "a tag with no entry made SHA256SUMS"
[ ! -e "$tmp/notes-tag.md" ] || fail "a tag with no entry made notes"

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
# The notes open with the entry, without its heading, then the install steps.
lines=$(grep -c '' "$tmp/entry-1.2.3.txt")
head -n "$lines" "$tmp/notes-tag.md" | cmp -s - "$tmp/entry-1.2.3.txt" || fail "the notes do not open with the entry:
$(cat "$tmp/notes-tag.md")"
[ -z "$(sed -n "$((lines + 1))p" "$tmp/notes-tag.md")" ] || fail "no blank line after the entry"
sed -n "$((lines + 2))p" "$tmp/notes-tag.md" | grep -q 'lists every file here' || fail "the install steps do not follow the entry"
grep -q 'wget https://github.com/gureetk/seekgo/releases/download/v1.2.3/install.sh' "$tmp/notes-tag.md" || fail "the notes lost the install steps"
if grep -q -e '^Seekgo 1.2.3\.$' -e '^## 1\.2\.3$' "$tmp/notes-tag.md"; then fail "the notes keep the old first line or the entry's heading"; fi
# The entry comes in as it is: @BASE@ in it is not a place for the release's address.
grep -q 'and @BASE@\.$' "$tmp/notes-tag.md" || fail "the entry was changed by the notes' own substitutions"
echo "$out" | grep '^gh release create' | grep -q -- '--title Seekgo 1.2.3 ' || fail "the title of the tag's release"

# A lower tag (image tags without latest) publishes with --latest=false.
rm -f "$dist/SHA256SUMS"
out=$(publish tag v1.2.2 1.2.2 1.2.2) || fail "publishing a lower tag failed"
echo "$out" | grep -q '^gh release create v1.2.2 ' || fail "the lower tag path does not create the release v1.2.2"
echo "$out" | grep '^gh release create' | grep -q -- '--verify-tag' || fail "the lower tag path does not verify the tag"
echo "$out" | grep '^gh release create' | grep -q -- '--latest=false' || fail "the lower tag path does not pass --latest=false"
if echo "$out" | grep '^gh release create' | grep -q -- '--latest '; then
	fail "the lower tag path marked the release latest"
fi
grep -q 'SEEKGO_IMAGE=ghcr.io/gureetk/seekgo:1.2.2 ' "$tmp/notes-tag.md" || fail "the lower tag notes do not name the image"

# The dev path: the same steps, other names. It does not read the changelog.
rm -f "$dist/SHA256SUMS"
changelog=$tmp/there-is-no-changelog.md
out=$(publish dev dev dev-abcdef1 dev) || fail "publishing dev failed"
head -n 1 "$tmp/notes-dev.md" | grep -qx "Rolling test build of \`main\` at $sha. It is replaced on every push to \`main\` and is not a release." || fail "the dev notes' first line"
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
