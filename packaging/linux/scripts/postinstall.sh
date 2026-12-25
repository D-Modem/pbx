#!/bin/sh
# postinstall.sh - after the dpbx package installs or upgrades.
#
# Arguments, from the package manager:
#   deb:  "configure" OLD-VERSION (OLD-VERSION is empty on a new install)
#   rpm:  the number of dpbx packages after this one (1 is a new install)
#   Arch: NEW-VERSION [OLD-VERSION] (post_install and post_upgrade)
#
# A new install does not start the service: the administrator enables it
# ("systemctl enable --now dpbx"). An upgrade restarts a running service.
upgrade=false
case "$1" in
	[2-9] | [1-9][0-9]) upgrade=true ;;
esac
[ -n "${2:-}" ] && upgrade=true

if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
	if [ "$upgrade" = true ]; then
		systemctl try-restart dpbx.service || true
	fi
fi
exit 0
