#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: run inside an alpine container with the release files in /opt/dist.
# Installs Seekgo with install.sh and drives the OpenRC service.
set -eux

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

sh /opt/dist/install.sh /opt/dist/seekgo-linux-amd64
test -L /etc/runlevels/default/seekgo
test "$(stat -c %U:%G /etc/seekgo/config.toml)" = root:seekgo
test "$(stat -c %U /var/log/seekgo)" = seekgo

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
/usr/local/bin/seekgo -config /etc/seekgo/config.toml -healthcheck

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

# Running install.sh again keeps the config and restarts the service.
echo '# kept' >>/etc/seekgo/config.toml
pid3=$(pidof seekgo)
sh /opt/dist/install.sh /opt/dist/seekgo-linux-amd64
healthy
test "$(pidof seekgo)" != "$pid3"
grep -q '^# kept' /etc/seekgo/config.toml

rc-service seekgo stop
if pidof seekgo; then
	echo "still running after stop" >&2
	exit 1
fi
grep -q 'seekgo started' /var/log/seekgo/seekgo.log
cat /var/log/seekgo/seekgo.log
echo "OpenRC service test passed"
