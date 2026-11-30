#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# May this run publish? Prints "go" or "skip" and exits 0, or exits 1 with a
# reason on stderr. Needs gh and GH_TOKEN, GITHUB_REPOSITORY and GITHUB_SHA.
#
#   sh .github/scripts/publish-guard.sh dev|tag
#
# dev: only the newest commit of main publishes the dev pre-release and the
#      dev image; a run for an older commit skips.
# tag: the tagged commit must be on main, as main's head or behind it.
set -eu

kind=${1:-}
repo=${GITHUB_REPOSITORY:?}
sha=${GITHUB_SHA:?}

case $kind in
dev)
	head=$(gh api "repos/${repo}/commits/main" --jq .sha)
	if [ "$head" = "$sha" ]; then
		echo go
	else
		echo "publish-guard: main has moved on to $head; its own run publishes" >&2
		echo skip
	fi
	;;
tag)
	status=$(gh api "repos/${repo}/compare/main...${sha}" --jq .status)
	case $status in
	identical | behind) echo go ;;
	*)
		echo "publish-guard: the tagged commit $sha is not on main (compare says: $status); nothing is published" >&2
		exit 1
		;;
	esac
	;;
*)
	echo "usage: $0 dev|tag" >&2
	exit 2
	;;
esac
