#!/bin/bash
# boot-test.sh - boot the D-PBX install CD in QEMU and check that the
# live system starts.
#
# Usage: boot-test.sh ISO bios|uefi OUT-FOLDER
#
# The test boots the default menu entry. It passes when the SSH server
# of the live system answers: then the CD booted, the initramfs found
# the CD repository, and the live system installed its packages and
# started its services. The test saves pictures of the screen (the boot
# menu, tty1 with the wizard, and tty12 with the kernel log) in
# OUT-FOLDER.
#
# It needs qemu-system-x86_64, and OVMF for uefi. It uses KVM when
# /dev/kvm exists.
set -euo pipefail

iso=${1:?usage: boot-test.sh ISO bios|uefi OUT-FOLDER}
mode=${2:?usage: boot-test.sh ISO bios|uefi OUT-FOLDER}
out=${3:?usage: boot-test.sh ISO bios|uefi OUT-FOLDER}
limit=${BOOT_TIMEOUT:-900} # seconds
port=$((20000 + RANDOM % 10000))
mkdir -p "$out"
qmp=$out/qmp-$mode.sock

args=(-m 2048 -smp 2 -cdrom "$iso" -boot d -display none -vga std
	-netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$port-:22" -device virtio-net-pci,netdev=n0
	-qmp "unix:$qmp,server,nowait" -serial "file:$out/serial-$mode.log")
if [ -w /dev/kvm ]; then
	args+=(-enable-kvm -cpu host)
fi
if [ "$mode" = uefi ]; then
	fw=$(ls /usr/share/ovmf/OVMF.fd /usr/share/OVMF/OVMF_CODE.fd 2>/dev/null | head -1 || true)
	args+=(-bios "$fw")
fi

qemu-system-x86_64 "${args[@]}" &
vm=$!
trap 'kill $vm 2>/dev/null || true' EXIT

# qmp - send QMP commands to the VM, one on each argument.
qmp() {
	{
		echo '{"execute":"qmp_capabilities"}'
		for c in "$@"; do
			echo "$c"
			sleep 1
		done
	} | socat - "UNIX-CONNECT:$qmp" >/dev/null
}

# shot - save a picture of the screen.
#   $1: the file name, without ".png".
shot() {
	qmp "{\"execute\":\"screendump\",\"arguments\":{\"filename\":\"$out/$1.png\",\"format\":\"png\"}}"
}

# key - press keys together.
#   $@: the QEMU key names, for example alt f12.
key() {
	local keys=
	for k in "$@"; do
		keys+="${keys:+,}{\"type\":\"qcode\",\"data\":\"$k\"}"
	done
	qmp "{\"execute\":\"send-key\",\"arguments\":{\"keys\":[$keys]}}"
}

start=$SECONDS
# The boot menu waits 5 s. MENU_AT is when the picture of the menu is
# taken; a slow VM (no KVM, or UEFI) needs a later time.
sleep "${MENU_AT:-3}"
shot "menu-$mode" || true
ok=false
while [ $((SECONDS - start)) -lt "$limit" ]; do
	if ! kill -0 $vm 2>/dev/null; then
		echo "boot-test.sh: QEMU stopped" >&2
		break
	fi
	# The SSH server sends its version first.
	if banner=$(timeout 5 bash -c "exec 3<>/dev/tcp/127.0.0.1/$port && head -c 7 <&3" 2>/dev/null) &&
		[ "$banner" = "SSH-2.0" ]; then
		ok=true
		break
	fi
	sleep 5
done

if $ok; then
	echo "boot-test.sh: $mode: SSH answers after $((SECONDS - start)) s"
	# Let the wizard draw its first screen.
	sleep 15
	shot "tty1-$mode"
	key alt f12
	sleep 3
	shot "tty12-$mode"
	exit 0
fi
shot "failed-$mode" || true
echo "boot-test.sh: $mode: no SSH after $limit s" >&2
exit 1
