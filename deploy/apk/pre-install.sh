#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# apk pre-install: the system user and group, made as install.sh makes them.
set -eu

USER_NAME=seekgo
CACHE_DIR=/var/cache/seekgo

nologin=/bin/false
for n in /sbin/nologin /usr/sbin/nologin; do
	if [ -x "$n" ]; then
		nologin=$n
		break
	fi
done
if ! id "$USER_NAME" >/dev/null 2>&1; then
	grep -q "^$USER_NAME:" /etc/group || addgroup -S "$USER_NAME"
	adduser -S -D -H -h "$CACHE_DIR" -s "$nologin" -G "$USER_NAME" "$USER_NAME"
fi
exit 0
