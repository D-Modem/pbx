#!/bin/sh
# setup-live.sh: makes a live system the live system of the D-PBX
# install CD. genapkovl-dpbx.sh (packaging/iso) runs it in the overlay
# folder; the VM test runs it in a chroot. The dpbx-setup package has the
# wizard, its service and the SSH and doas files. This script changes
# /etc/inittab of ROOT and turns on the services.
#
# Usage: setup-live.sh [ROOT]
set -eu
root=${1-}

# The wizard is on tty1 in place of the getty; tty2 to tty6 keep a root
# log-in.
sed -i 's|^tty1::.*|tty1::respawn:/usr/sbin/dpbx-setup -attach|' "$root/etc/inittab"

# The boot messages of OpenRC in the D-PBX colors, as on an installed
# system (OpenRCColors of system/installer).
sed -i "s|^\(::[a-z]*:\)/sbin/openrc|\1/usr/bin/env 'EINFO_COLOR=good=5;1:hilite=5;1:bracket=7:warn=3;1:bad=1;1' /sbin/openrc|" "$root/etc/inittab"

# The kernel log is on tty12 (Alt+F12), as on an installed system.
sed -i '/^tty12::/d' "$root/etc/inittab"
sed -i '/^tty6::/a tty12::respawn:/bin/dmesg --follow --ctime --color=always --nopager' "$root/etc/inittab"

mkdir -p "$root/etc/runlevels/default"
for s in dpbx-setup sshd; do
	ln -sf "/etc/init.d/$s" "$root/etc/runlevels/default/$s"
done
