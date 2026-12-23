#!/bin/sh -e
# genapkovl-dpbx.sh - makes the overlay of the live system of the D-PBX
# install CD (<hostname>.apkovl.tar.gz). mkimage.sh runs it in the root
# folder of the CD. At boot, the initramfs puts the overlay on the live
# system, then installs the packages of etc/apk/world from the CD.
#
# Usage: genapkovl-dpbx.sh HOSTNAME
#
# Environment (build-iso.sh sets them):
#   DPBX_ISO_LIVE     A file with the packages of the live system.
#   DPBX_ISO_IMAGE    The folder packaging/image, with setup-live.sh.
#   DPBX_ISO_CHANNEL  "stable" or "edge".
#   DPBX_ISO_VERSION  The D-PBX version of the CD.
#   DPBX_ISO_KEYS     The folder with the public keys of the CD repository.

HOSTNAME="$1"
if [ -z "$HOSTNAME" ]; then
	echo "usage: $0 hostname"
	exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# makefile - write standard input to a file of the overlay.
#   $1: the mode. $2: the path in the overlay.
makefile() {
	mkdir -p "$(dirname "$tmp/$2")"
	cat > "$tmp/$2"
	chmod "$1" "$tmp/$2"
}

# rc_add - turn on a service in a run level.
#   $1: the service. $2: the run level.
rc_add() {
	mkdir -p "$tmp"/etc/runlevels/"$2"
	ln -sf /etc/init.d/"$1" "$tmp"/etc/runlevels/"$2"/"$1"
}

echo "$HOSTNAME" | makefile 0644 etc/hostname

# The network: DHCP on the first port, so that SSH to the wizard works.
makefile 0644 etc/network/interfaces <<EOF
auto lo
iface lo inet loopback

auto eth0
iface eth0 inet dhcp
EOF

# The packages of the live system: the tools of the wizard, the wizard
# and the D-PBX look of the consoles.
{
	grep -v '^#' "$DPBX_ISO_LIVE"
	echo dpbx-setup
	echo dpbx
	echo bash
} | sort -u | makefile 0644 etc/apk/world

# The repository of the CD. The installer installs a new system from it.
echo "/media/cdrom/apks" | makefile 0644 etc/apk/repositories
mkdir -p "$tmp"/etc/apk/keys
cp "$DPBX_ISO_KEYS"/*.pub "$tmp"/etc/apk/keys/

makefile 0644 etc/dpbx-release <<EOF
CHANNEL="$DPBX_ISO_CHANNEL"
VERSION="$DPBX_ISO_VERSION"
EOF

rc_add devfs sysinit
rc_add dmesg sysinit
rc_add mdev sysinit
rc_add hwdrivers sysinit
rc_add modloop sysinit
rc_add dpbx-splash sysinit

rc_add hwclock boot
rc_add modules boot
rc_add sysctl boot
rc_add hostname boot
rc_add bootmisc boot
rc_add syslog boot
rc_add networking boot
rc_add seedrng boot

rc_add mount-ro shutdown
rc_add killprocs shutdown
rc_add savecache shutdown

# The consoles: the wizard on tty1, the kernel log on tty12, the boot
# messages in the D-PBX colors. setup-live.sh also turns on the wizard
# and sshd. It starts from the inittab of Alpine.
mkdir -p "$tmp"/etc
cp /etc/inittab "$tmp"/etc/inittab
sh "$DPBX_ISO_IMAGE"/setup-live.sh "$tmp"

tar -c -C "$tmp" etc | gzip -9n > "$HOSTNAME".apkovl.tar.gz
