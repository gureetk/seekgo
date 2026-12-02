#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: run inside an alpine container. Installs Seekgo and drives the OpenRC
# service. The first argument says how Seekgo is installed:
#
#   install.sh  (default) with /opt/dist/install.sh and /opt/dist/seekgo-linux-amd64
#   apk         with /opt/apk/seekgo-x86_64.apk, and /opt/apk-newer/seekgo-x86_64.apk
#               (a higher version of the same package, for the upgrade)
set -eux

mode=${1:-install.sh}
case $mode in
install.sh) BIN=/usr/local/bin/seekgo ;;
apk) BIN=/usr/bin/seekgo ;;
*)
	echo "usage: $0 [install.sh|apk]" >&2
	exit 2
	;;
esac
CONF=/etc/seekgo/config.toml

# CI never talks to a search engine: every binary started here sends
# engine requests to a proxy on a closed port, so Mojeek's handshake at
# start fails at once. The service gets it from /etc/conf.d/seekgo below.
export SEEKGO_OUTBOUND_PROXY=http://127.0.0.1:9

apk add --no-cache openrc >/dev/null
# Let OpenRC run services in a container it did not boot. These lines
# change only the container, not the service script.
sed -i 's/^#\?rc_sys=.*/rc_sys="docker"/' /etc/rc.conf
echo 'rc_provide="loopback net"' >>/etc/rc.conf
mkdir -p /run/openrc
touch /run/openrc/softlevel

healthy() {
	i=0
	while [ "$i" -lt 30 ]; do
		if [ "$(wget -q -O - http://127.0.0.1:8087/healthz 2>/dev/null)" = ok ]; then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	echo "not healthy after 30s" >&2
	cat /var/log/seekgo/seekgo.log >&2 || true
	return 1
}

secret_of() { sed -n 's/^secret = "\(.*\)"$/\1/p' "$CONF"; }

if [ "$mode" = install.sh ]; then
	sh /opt/dist/install.sh /opt/dist/seekgo-linux-amd64
	test -L /etc/runlevels/default/seekgo
else
	(cd /opt/apk && sha256sum -c seekgo-x86_64.apk.sha256)
	# The package does not come from Alpine's repositories and is not signed.
	apk add --no-cache --allow-untrusted /opt/apk/seekgo-x86_64.apk >/tmp/apk-add.log 2>&1 ||
		{ cat /tmp/apk-add.log; exit 1; }
	cat /tmp/apk-add.log
	# It says how to enable and start the service, and does neither.
	grep -q 'rc-update add seekgo default' /tmp/apk-add.log
	grep -q 'rc-service seekgo start' /tmp/apk-add.log
	test ! -e /etc/runlevels/default/seekgo
	if rc-service seekgo status >/dev/null 2>&1; then
		echo "the package started the service" >&2
		exit 1
	fi
	rc-update add seekgo default
	test -L /etc/runlevels/default/seekgo
fi
"$BIN" -version
test "$(stat -c %U:%G "$CONF")" = root:seekgo
test "$(stat -c %a "$CONF")" = 640
test "$(stat -c %U:%G /var/log/seekgo)" = seekgo:seekgo
test "$(stat -c %a /var/log/seekgo)" = 750
test "$(stat -c %U:%G /var/cache/seekgo)" = seekgo:seekgo
test "$(stat -c %a /var/cache/seekgo)" = 750
# A new config holds a random secret of 64 hex digits, once.
grep -Eq '^secret = "[0-9a-f]{64}"$' "$CONF"
test "$(grep -c '^secret = ' "$CONF")" = 1
secret=$(secret_of)
test "${#secret}" = 64
"$BIN" -config "$CONF" -check-config >/dev/null

# Before the service first starts (see the top).
echo "export SEEKGO_OUTBOUND_PROXY=$SEEKGO_OUTBOUND_PROXY" >/etc/conf.d/seekgo

rc-service seekgo start
healthy
rc-service seekgo status
test "$(ps -o user,comm | awk '$2 == "seekgo" { print $1 }')" = seekgo
# The service has the proxy: Mojeek's handshake at start failed there. (The
# container cannot read the environment of the seekgo user's process.)
i=0
until grep 'msg="engine handshake failed" engine=mojeek' /var/log/seekgo/seekgo.log | grep -q '127.0.0.1:9'; do
	i=$((i + 1))
	if [ "$i" -ge 10 ]; then
		echo "no failed handshake at the closed proxy in the log" >&2
		cat /var/log/seekgo/seekgo.log >&2
		exit 1
	fi
	sleep 1
done
"$BIN" -config "$CONF" -healthcheck

pid1=$(pidof seekgo)
rc-service seekgo restart
healthy
pid2=$(pidof seekgo)
test "$pid1" != "$pid2"

# supervise-daemon brings back a process that dies.
kill -9 "$pid2"
sleep 2
healthy
test "$(pidof seekgo)" != "$pid2"

echo '# kept' >>"$CONF"
if [ "$mode" = install.sh ]; then
	# Running install.sh again keeps the config and restarts the service.
	pid3=$(pidof seekgo)
	sh /opt/dist/install.sh /opt/dist/seekgo-linux-amd64
	healthy
	test "$(pidof seekgo)" != "$pid3"
else
	sum=$(sha256sum "$CONF")
	# The same package a second time changes nothing.
	apk add --no-cache --allow-untrusted /opt/apk/seekgo-x86_64.apk
	test "$(sha256sum "$CONF")" = "$sum"
	# An upgrade keeps the config and its secret, and leaves the running
	# service alone, with a word about restarting it.
	pid3=$(pidof seekgo)
	apk add --no-cache --allow-untrusted /opt/apk-newer/seekgo-x86_64.apk >/tmp/apk-up.log 2>&1 ||
		{ cat /tmp/apk-up.log; exit 1; }
	cat /tmp/apk-up.log
	grep -q 'rc-service seekgo restart' /tmp/apk-up.log
	apk list -I seekgo | grep -q '^seekgo-9999\.0\.0-r0 '
	test "$(sha256sum "$CONF")" = "$sum"
	test "$(pidof seekgo)" = "$pid3"
	ls -l /etc/seekgo
	rc-service seekgo restart
	healthy
fi
grep -q '^# kept' "$CONF"
test "$(secret_of)" = "$secret"
test "$(stat -c %U:%G "$CONF")" = root:seekgo
test "$(stat -c %a "$CONF")" = 640

# Log rotation: install logrotate, rotate the live log, and check that the
# rotated file exists and the running service still writes to its log.
apk add --no-cache logrotate >/dev/null
probe_fail=0
if ! logrotate -f /etc/logrotate.d/seekgo; then
	echo "PROBE: logrotate exited non-zero" >&2
	probe_fail=1
fi
ls -la /var/log/seekgo
if [ "$probe_fail" = 0 ]; then
	test -s /var/log/seekgo/seekgo.log.1
	grep -q 'seekgo started' /var/log/seekgo/seekgo.log.1
	wget -q -O /dev/null --header 'X-Forwarded-For: 198.51.100.1' http://127.0.0.1:8087/healthz
	grep -q 'X-Forwarded-For' /var/log/seekgo/seekgo.log
fi

# README sed -i check: verify owner, mode and restart after the README line.
sed -i 's/^listen = .*/listen = "0.0.0.0:8087"/' /etc/seekgo/config.toml
ls -l "$CONF"
echo "PROBE: after sed -i: owner=$(stat -c %U:%G "$CONF") mode=$(stat -c %a "$CONF")"
if [ "$(stat -c %U:%G "$CONF")" != root:seekgo ] || [ "$(stat -c %a "$CONF")" != 640 ]; then
	echo "PROBE: sed -i changed owner or mode" >&2
	probe_fail=1
else
	rc-service seekgo restart
	healthy
	"$BIN" -config "$CONF" -healthcheck
fi
test "$probe_fail" = 0

rc-service seekgo stop
if pidof seekgo; then
	echo "still running after stop" >&2
	exit 1
fi
grep -q 'seekgo started' /var/log/seekgo/seekgo.log
cat /var/log/seekgo/seekgo.log

if [ "$mode" = apk ]; then
	# Removing the package while it runs stops the service and takes it out
	# of the runlevel. The config, with its secret, stays.
	rc-service seekgo start
	healthy
	apk del seekgo
	if pidof seekgo; then
		echo "still running after apk del" >&2
		exit 1
	fi
	test ! -e /etc/runlevels/default/seekgo
	test ! -e "$BIN"
	test ! -e /etc/init.d/seekgo
	test "$(secret_of)" = "$secret"
	grep -q '^# kept' "$CONF"
	# Installing it again does not write another secret.
	apk add --no-cache --allow-untrusted /opt/apk/seekgo-x86_64.apk
	test "$(secret_of)" = "$secret"
fi
echo "OpenRC service test passed ($mode)"
