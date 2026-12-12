#!/bin/sh
# Reload systemd so it sees the new unit. geodns isn't enabled,
# started or restarted; a running geodns keeps the old version until
# it is restarted.

set -e

if ! command -v systemctl >/dev/null 2>&1 || [ ! -d /run/systemd/system ]; then
	exit 0
fi

systemctl daemon-reload

if systemctl is-active --quiet geodns.service; then
	echo "geodns: restart geodns to run the new version (systemctl restart geodns)" >&2
fi
