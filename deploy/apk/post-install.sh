#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# apk post-install, and post-upgrade (apk gives it the old version as $2).
# It makes the cache and log directories, and on a first install it writes
# a random server.secret into the config. It never enables or starts the
# service.
set -eu

BIN=/usr/bin/seekgo
CONF=/etc/seekgo/config.toml
CACHE_DIR=/var/cache/seekgo
LOG_DIR=/var/log/seekgo
USER_NAME=seekgo
old=${2:-}

say() { printf '%s\n' "seekgo: $*"; }

for d in "$CACHE_DIR" "$LOG_DIR"; do
	mkdir -p "$d"
	chown "$USER_NAME:$USER_NAME" "$d"
	chmod 0750 "$d"
done

if [ -e "$CONF" ]; then
	# Only a config that still has the default empty secret gets one. A
	# config that holds a secret, the admin's or an earlier install's, is
	# not touched, and neither is any config on an upgrade.
	if [ -z "$old" ] && grep -q '^secret = ""$' "$CONF"; then
		secret=$(od -An -v -tx1 -N32 /dev/urandom | tr -d ' \n')
		case $secret in
		*[!0-9a-f]* | '') say "could not make a server secret" >&2; exit 1 ;;
		esac
		[ "${#secret}" -eq 64 ] || { say "could not make a server secret" >&2; exit 1; }
		# Keep the new file out of other users' reach while sed writes it.
		(umask 077 && printf 's/^secret = ""$/secret = "%s"/\n' "$secret" | sed -i -f - "$CONF")
		grep -Eq '^secret = "[0-9a-f]{64}"$' "$CONF" || { say "could not write the server secret to $CONF" >&2; exit 1; }
		say "wrote a random server.secret to $CONF"
	fi
	chown "root:$USER_NAME" "$CONF"
	chmod 0640 "$CONF"
	"$BIN" -config "$CONF" -check-config >/dev/null 2>&1 ||
		say "WARNING: $CONF is not valid for this version; run: $BIN -config $CONF -check-config"
fi

command -v logrotate >/dev/null 2>&1 ||
	say "logrotate is not installed; 'apk add logrotate' rotates $LOG_DIR"

if [ -z "$old" ]; then
	say "installed. To start Seekgo now and at every boot, run:"
	say "  rc-update add seekgo default"
	say "  rc-service seekgo start"
	say "It listens on 127.0.0.1:8087; edit $CONF to change that."
elif rc-service seekgo status >/dev/null 2>&1; then
	say "upgraded from $old. The running service keeps the old version until: rc-service seekgo restart"
fi
exit 0
