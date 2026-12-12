#!/bin/sh
# Create the geodns system group and user if they don't exist.
# The home directory, /var/lib/geodns, is created by systemd
# (StateDirectory= in geodns.service).

set -e

name=geodns
home=/var/lib/geodns

shell=/bin/false
for s in /usr/sbin/nologin /sbin/nologin; do
	if [ -x "$s" ]; then
		shell=$s
		break
	fi
done

if ! getent group "$name" >/dev/null; then
	if command -v groupadd >/dev/null 2>&1; then
		groupadd -r "$name"
	else
		addgroup -S "$name"
	fi
fi

if ! getent passwd "$name" >/dev/null; then
	if command -v useradd >/dev/null 2>&1; then
		useradd -r -M -g "$name" -d "$home" -s "$shell" -c "GeoDNS server" "$name"
	else
		adduser -S -D -H -G "$name" -h "$home" -s "$shell" -g "GeoDNS server" "$name"
	fi
fi

exit 0
