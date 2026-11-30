#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Runs the measuring runs (the TestMeasure tests) with their figures shown,
# and copies the figures to the job's summary when there is one. They ask
# no engine: the saved pages of testdata/ answer. A plain "go test ./..."
# skips them, because they build the binary and start child processes;
# SEEKGO_MEASURE=1 asks for them. Run from the repo root:
# sh .github/scripts/measure-run.sh
set -eu
cd "$(dirname "$0")/../.."

log=$(mktemp)
trap 'rm -f "$log"' EXIT
status=0
SEEKGO_MEASURE=1 go test -count=1 -v -run '^TestMeasure$' ./cmd/seekgo ./internal/server ./internal/imgproxy >"$log" 2>&1 || status=$?
# A run that was skipped measured nothing.
if grep -q -e '^--- SKIP' -e '^    --- SKIP' "$log"; then
	echo "measure-run: a measuring run was skipped" >&2
	status=1
fi
cat "$log"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
	{
		echo '```'
		go version
		grep -v -e '^=== ' -e '^--- ' -e '^PASS' -e '^ok ' -e 'measure_test.go:' "$log" || true
		echo '```'
	} >>"$GITHUB_STEP_SUMMARY"
fi
exit "$status"
