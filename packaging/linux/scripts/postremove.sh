#!/bin/sh
# postremove.sh - after the dpbx package is removed. systemd forgets the
# unit file. The configuration and the data in /etc/dpbx and
# /var/lib/dpbx stay.
if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
fi
exit 0
