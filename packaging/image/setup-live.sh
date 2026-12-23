#!/bin/sh
# setup-live.sh: makes a live system the live system of the D-PBX
# install CD. genapkovl-dpbx.sh runs it in the overlay folder; the VM
# test runs it in a chroot. It needs the files of this folder in $1 and
# the dpbx-setup binary at /usr/sbin/dpbx-setup.
#
# Usage: setup-live.sh IMAGE-FOLDER [ROOT]
set -eu
src=$1 root=${2-}

install -Dm755 "$src/dpbx-setup.initd" "$root/etc/init.d/dpbx-setup"
install -Dm644 "$src/sshd-installer.conf" "$root/etc/ssh/sshd_config.d/50-dpbx-installer.conf"
install -Dm600 "$src/doas-installer.conf" "$root/etc/doas.d/dpbx-installer.conf"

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
