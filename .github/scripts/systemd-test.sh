#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: run as root on the Ubuntu runner, where systemd is PID 1.
# Installs Seekgo with install.sh and drives the systemd service.
# Usage: sh .github/scripts/systemd-test.sh path/to/seekgo-linux-amd64
set -eux
bin=$1

# CI never talks to a search engine: every binary started here sends
# engine requests to a proxy on a closed port, so Mojeek's handshake at
# start fails at once. The service gets it from a drop-in below.
export SEEKGO_OUTBOUND_PROXY=http://127.0.0.1:9

healthy() {
	i=0
	while [ "$i" -lt 30 ]; do
		if [ "$(curl -fsS http://127.0.0.1:8087/healthz 2>/dev/null)" = ok ]; then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	echo "not healthy after 30s" >&2
	journalctl -u seekgo --no-pager >&2 || true
	return 1
}

sh deploy/install.sh "$bin"
systemd-analyze verify /etc/systemd/system/seekgo.service
systemctl is-enabled seekgo
# A new config is root:seekgo 0640 and holds a random secret of 64 hex digits.
test "$(stat -c %U:%G /etc/seekgo/config.toml)" = root:seekgo
test "$(stat -c %a /etc/seekgo/config.toml)" = 640
grep -Eq '^secret = "[0-9a-f]{64}"$' /etc/seekgo/config.toml
secret=$(sed -n 's/^secret = "\(.*\)"$/\1/p' /etc/seekgo/config.toml)

# Before the service first starts (see the top).
mkdir -p /etc/systemd/system/seekgo.service.d
printf '[Service]\nEnvironment=SEEKGO_OUTBOUND_PROXY=%s\n' "$SEEKGO_OUTBOUND_PROXY" \
	>/etc/systemd/system/seekgo.service.d/ci-no-network.conf
systemctl daemon-reload

systemctl start seekgo
healthy
test "$(ps -o user= -C seekgo)" = seekgo
tr '\0' '\n' <"/proc/$(systemctl show -p MainPID --value seekgo)/environ" | grep -qx "SEEKGO_OUTBOUND_PROXY=$SEEKGO_OUTBOUND_PROXY"

pid1=$(systemctl show -p MainPID --value seekgo)
systemctl restart seekgo
healthy
test "$(systemctl show -p MainPID --value seekgo)" != "$pid1"

# Restart=on-failure brings back a process that dies.
pid2=$(systemctl show -p MainPID --value seekgo)
kill -9 "$pid2"
sleep 2
healthy

# Running install.sh again restarts the running service.
pid3=$(systemctl show -p MainPID --value seekgo)
sh deploy/install.sh "$bin"
healthy
test "$(systemctl show -p MainPID --value seekgo)" != "$pid3"
test "$(sed -n 's/^secret = "\(.*\)"$/\1/p' /etc/seekgo/config.toml)" = "$secret"

systemctl stop seekgo
journalctl -u seekgo --no-pager | grep 'seekgo started'
echo "systemd service test passed"
