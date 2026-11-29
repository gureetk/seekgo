#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Install or upgrade Seekgo as a service: OpenRC on Alpine, systemd where
# systemd is running. Run as root:
#
#   sh install.sh [path/to/seekgo-linux-ARCH]
#
# Without an argument it looks for seekgo-linux-ARCH, then seekgo, next to
# this script. It keeps an existing /etc/seekgo/config.toml, and restarts
# the service if it was running. Otherwise it does not start it.
#
# The service files below are copies of those in deploy/. CI checks that
# they match.
set -eu

BIN_DIR=/usr/local/bin
CONF_DIR=/etc/seekgo
CONF=$CONF_DIR/config.toml
CACHE_DIR=/var/cache/seekgo
LOG_DIR=/var/log/seekgo
USER_NAME=seekgo

say() { printf '%s\n' "install.sh: $*"; }
die() { printf '%s\n' "install.sh: $*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root"

case $(uname -m) in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*) die "unsupported CPU $(uname -m); seekgo is built for x86_64 and aarch64" ;;
esac

# --- find the binary ---------------------------------------------------------
SRC=${1:-}
if [ -z "$SRC" ]; then
	here=$(dirname "$0")
	for c in "$here/seekgo-linux-$ARCH" "$here/seekgo"; do
		if [ -f "$c" ]; then
			SRC=$c
			break
		fi
	done
fi
[ -n "$SRC" ] || die "no binary found; pass its path: sh install.sh ./seekgo-linux-$ARCH"
[ -f "$SRC" ] || die "$SRC: no such file"

# --- which service manager ---------------------------------------------------
if command -v openrc-run >/dev/null 2>&1 && [ -d /etc/init.d ]; then
	INIT=openrc
elif [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
	INIT=systemd
else
	INIT=none
fi
say "service manager: $INIT"

was_running=no
case $INIT in
	openrc) rc-service seekgo status >/dev/null 2>&1 && was_running=yes ;;
	systemd) systemctl is-active --quiet seekgo && was_running=yes ;;
esac

# --- system user -------------------------------------------------------------
nologin=/bin/false
for n in /sbin/nologin /usr/sbin/nologin; do
	if [ -x "$n" ]; then
		nologin=$n
		break
	fi
done
if ! id "$USER_NAME" >/dev/null 2>&1; then
	if command -v useradd >/dev/null 2>&1; then
		groupadd --system "$USER_NAME" 2>/dev/null || true
		useradd --system --gid "$USER_NAME" --no-create-home \
			--home-dir "$CACHE_DIR" --shell "$nologin" "$USER_NAME"
	else
		grep -q "^$USER_NAME:" /etc/group || addgroup -S "$USER_NAME"
		adduser -S -D -H -h "$CACHE_DIR" -s "$nologin" -G "$USER_NAME" "$USER_NAME"
	fi
	say "created system user $USER_NAME"
fi

# --- binary ------------------------------------------------------------------
mkdir -p "$BIN_DIR"
cp "$SRC" "$BIN_DIR/seekgo.new"
chmod 0755 "$BIN_DIR/seekgo.new"
"$BIN_DIR/seekgo.new" -version >/dev/null ||
	{ rm -f "$BIN_DIR/seekgo.new"; die "$SRC does not run on this host"; }
mv -f "$BIN_DIR/seekgo.new" "$BIN_DIR/seekgo"
say "installed $("$BIN_DIR/seekgo" -version)"

# --- config and directories --------------------------------------------------
mkdir -p "$CONF_DIR"
chmod 0755 "$CONF_DIR"
if [ -e "$CONF" ]; then
	say "kept existing $CONF"
else
	cat >"$CONF" <<'EOF_CONFIG'
# Seekgo config. Every key is optional: built-in defaults apply to the rest.
# Show the effective config: seekgo -config /etc/seekgo/config.toml -check-config

[server]
# Loopback suits a reverse proxy on this host. To open Seekgo from other
# machines, use "0.0.0.0:8087" or this host's LAN address.
listen = "127.0.0.1:8087"
EOF_CONFIG
	chown "root:$USER_NAME" "$CONF"
	chmod 0640 "$CONF"
	say "wrote $CONF"
fi
"$BIN_DIR/seekgo" -config "$CONF" -check-config >/dev/null ||
	die "$CONF is not valid; fix it and run install.sh again"

for d in "$CACHE_DIR" "$LOG_DIR"; do
	mkdir -p "$d"
	chown "$USER_NAME:$USER_NAME" "$d"
	chmod 0750 "$d"
done

# --- service -----------------------------------------------------------------
case $INIT in
openrc)
	cat >/etc/init.d/seekgo <<'EOF_INITD'
#!/sbin/openrc-run
# SPDX-License-Identifier: AGPL-3.0-or-later
# /etc/init.d/seekgo

name="seekgo"
description="Seekgo metasearch engine"

supervisor="supervise-daemon"
command="/usr/local/bin/seekgo"
command_args="-config /etc/seekgo/config.toml"
command_user="seekgo:seekgo"
pidfile="/run/${RC_SVCNAME}.pid"
output_log="/var/log/seekgo/seekgo.log"
error_log="/var/log/seekgo/seekgo.log"
respawn_delay=5
respawn_max=10
respawn_period=300
healthcheck_delay=10
healthcheck_timer=60

depend() {
	need net
	use dns logger
	after firewall
}

start_pre() {
	checkpath --directory --owner seekgo:seekgo --mode 0750 \
		/var/cache/seekgo /var/log/seekgo
}

healthcheck() {
	# shellcheck disable=SC2086 # command_args is a list of words
	"$command" $command_args -healthcheck
}
EOF_INITD
	chmod 0755 /etc/init.d/seekgo
	mkdir -p /etc/logrotate.d
	cat >/etc/logrotate.d/seekgo <<'EOF_LOGROTATE'
# SPDX-License-Identifier: AGPL-3.0-or-later
# /etc/logrotate.d/seekgo
/var/log/seekgo/*.log {
	weekly
	rotate 4
	compress
	delaycompress
	missingok
	notifempty
	copytruncate
}
EOF_LOGROTATE
	if [ ! -e /etc/runlevels/default/seekgo ]; then
		rc-update add seekgo default
	fi
	command -v logrotate >/dev/null 2>&1 ||
		say "logrotate is not installed; 'apk add logrotate' rotates $LOG_DIR"
	if [ "$was_running" = yes ]; then
		rc-service seekgo restart
	else
		say "start it with: rc-service seekgo start"
	fi
	;;
systemd)
	cat >/etc/systemd/system/seekgo.service <<'EOF_SERVICE'
# SPDX-License-Identifier: AGPL-3.0-or-later
# /etc/systemd/system/seekgo.service
[Unit]
Description=Seekgo metasearch engine
Documentation=https://github.com/gureetk/seekgo
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=seekgo
Group=seekgo
ExecStart=/usr/local/bin/seekgo -config /etc/seekgo/config.toml
Restart=on-failure
RestartSec=5
CacheDirectory=seekgo
CacheDirectoryMode=0750
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native

[Install]
WantedBy=multi-user.target
EOF_SERVICE
	systemctl daemon-reload
	systemctl enable seekgo
	if [ "$was_running" = yes ]; then
		systemctl restart seekgo
	else
		say "start it with: systemctl start seekgo"
	fi
	;;
none)
	say "no OpenRC or running systemd found, so no service was installed"
	say "run it with: $BIN_DIR/seekgo -config $CONF"
	;;
esac

say "listen address: $(sed -n 's/^listen *= *//p' "$CONF" | head -n 1) (edit $CONF to change it)"
