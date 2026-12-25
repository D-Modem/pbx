#!/bin/sh
# preremove.sh - before the dpbx package is removed or upgraded.
#
# Arguments, from the package manager:
#   deb:  "remove", "upgrade" NEW-VERSION, and others
#   rpm:  the number of dpbx packages after this one (0 is a removal)
#   Arch: OLD-VERSION (pre_remove runs only for a removal)
#
# A removal stops and disables the service. An upgrade does nothing:
# postinstall.sh restarts the service.
case "$1" in
	remove | 0) ;;
	upgrade | deconfigure | failed-upgrade | [1-9] | [1-9][0-9]) exit 0 ;;
	*[!0-9]*) ;; # Arch: a version
	*) exit 0 ;;
esac

if [ -d /run/systemd/system ]; then
	systemctl disable --now dpbx.service || true
fi
exit 0
