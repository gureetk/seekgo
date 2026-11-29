#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: run as root on the Ubuntu runner, where systemd is PID 1.
# Installs Seekgo with install.sh and drives the systemd service.
# Usage: sh .github/scripts/systemd-test.sh path/to/seekgo-linux-amd64
set -eux
bin=$1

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

systemctl start seekgo
healthy
test "$(ps -o user= -C seekgo)" = seekgo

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

systemctl stop seekgo
journalctl -u seekgo --no-pager | grep 'seekgo started'
echo "systemd service test passed"
