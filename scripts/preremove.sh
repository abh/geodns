#!/bin/sh
# Stop and disable geodns when the package is removed. Upgrades leave
# the service alone.

if ! command -v systemctl >/dev/null 2>&1 || [ ! -d /run/systemd/system ]; then
	exit 0
fi

# Upgrades: deb passes upgrade, failed-upgrade or deconfigure; rpm
# passes 1 (the number of package versions left after this one).
case "$1" in
upgrade | failed-upgrade | deconfigure | 1)
	exit 0
	;;
esac

# deb "remove", rpm "0", apk pre-deinstall (gets the package version)
systemctl disable --now geodns.service || true

exit 0
