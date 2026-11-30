#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# apk pre-deinstall (not run on an upgrade): stop the service and take it
# out of the default runlevel before its files go. The config, the cache and
# the log stay, and so does the user.
set -eu

if command -v rc-service >/dev/null 2>&1; then
	rc-service seekgo stop >/dev/null 2>&1 || true
	rc-update del seekgo default >/dev/null 2>&1 || true
fi
exit 0
