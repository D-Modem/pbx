# mkimg.dpbx.sh - the profile of the D-PBX install CD for mkimage.sh of
# Alpine (aports/scripts). build-iso.sh puts this file next to the
# scripts of aports, and mkimage.sh reads it after mkimg.base.sh. Thus
# the functions here replace the functions of the same name there.
#
# Environment (build-iso.sh sets them):
#   DPBX_ISO_DIR       This folder: the pictures of the boot menus.
#   DPBX_ISO_PACKAGES  A file with the packages of the CD repository,
#                      one on each line (dpbx-setup -cd-packages).
#   DPBX_ISO_LIVE      A file with the packages of the live system,
#                      one on each line (packaging/image/live-packages).
#   DPBX_ISO_CMDLINE   The kernel options of the D-PBX look
#                      (dpbx-setup -cd-cmdline).

profile_dpbx() {
	profile_standard
	profile_abbrev="dpbx"
	title="D-PBX"
	desc="The install CD of D-PBX."
	arch="x86_64 x86"
	hostname="dpbx-install"
	apkovl="genapkovl-dpbx.sh"
	# BootOptions of the Go code has "quiet".
	initfs_cmdline="modules=loop,squashfs,sd-mod,usb-storage"
	kernel_cmdline="$DPBX_ISO_CMDLINE"
	# The live system and all the packages that an install can need.
	# linux-firmware-none satisfies the firmware of linux-lts: the
	# modloop of the CD has the firmware.
	apks="$apks $(grep -v '^#' "$DPBX_ISO_LIVE") $(cat "$DPBX_ISO_PACKAGES")
		dpbx-setup linux-firmware-none"
	grub_mod="$grub_mod gfxterm gfxterm_background gfxmenu png font"
	syslinux_timeout=50
}

# build_apks makes the repository of the CD (the function of
# mkimg.base.sh), then adds the noarch folder: apk 3 gets the noarch
# packages from <repository>/noarch/.
build_apks() {
	local _apksdir="$DESTDIR/apks"
	local _archdir="$_apksdir/$ARCH"
	local _f _a
	mkdir -p "$_archdir"

	apk fetch --root "$APKROOT" --link --recursive --output "$_archdir" $apks
	ls "$_archdir"/*.apk >/dev/null 2>&1 || return 1

	# Find the noarch packages before the index rewrites their arch.
	mkdir -p "$_apksdir/noarch"
	apk index --root "$APKROOT" --output "$WORKDIR/noarch-index.tar.gz" "$_archdir"/*.apk
	tar -xzOf "$WORKDIR/noarch-index.tar.gz" APKINDEX | awk -F: '
		/^P:/ { p = $2 } /^V:/ { v = $2 }
		/^A:/ && $2 == "noarch" { print p "-" v ".apk" }' |
	while read -r _f; do
		cp "$_archdir/$_f" "$_apksdir/noarch/"
	done

	apk index \
		--root "$APKROOT" \
		--description "$RELEASE" \
		--rewrite-arch "$ARCH" \
		--index "$_archdir"/APKINDEX.tar.gz \
		--output "$_archdir"/APKINDEX.tar.gz \
		"$_archdir"/*.apk
	abuild-sign "$_archdir"/APKINDEX.tar.gz
	touch "$_apksdir/.boot_repository"
}

# build_syslinux copies SYSLINUX to the CD (the function of
# mkimg.base.sh), with the graphic menu and its picture.
build_syslinux() {
	local _fn
	mkdir -p "$DESTDIR"/boot/syslinux
	apk fetch --root "$APKROOT" --stdout syslinux | tar -C "$DESTDIR" -xz usr/share/syslinux
	for _fn in isohdpfx.bin isolinux.bin ldlinux.c32 libutil.c32 libcom32.c32 mboot.c32 vesamenu.c32; do
		mv "$DESTDIR"/usr/share/syslinux/$_fn "$DESTDIR"/boot/syslinux/$_fn
	done
	rm -rf "$DESTDIR"/usr
	cp "$DPBX_ISO_DIR"/installer-640x480.png "$DESTDIR"/boot/syslinux/
}

# syslinux_gen_config writes the BIOS boot menu: the D-PBX picture and
# colors (the brand repository, docs/boot.md).
syslinux_gen_config() {
	local _f="${kernel_flavors%% *}"
	cat <<- EOF
	UI vesamenu.c32
	MENU TITLE D-PBX install CD
	MENU BACKGROUND installer-640x480.png
	MENU WIDTH 50
	MENU MARGIN 6
	MENU ROWS 6
	MENU VSHIFT 7
	MENU COLOR border       30;44 #80a66bff #00000000 none
	MENU COLOR title        1;36  #ffe8f0ff #00000000 none
	MENU COLOR sel          7;37  #ff0a0f1c #ffa66bff none
	MENU COLOR unsel        37;44 #ffe8f0ff #00000000 none
	MENU COLOR help         37;40 #ff7f8bab #00000000 none
	MENU COLOR timeout_msg  37;40 #ff7f8bab #00000000 none
	MENU COLOR timeout      1;37  #ffe8f0ff #00000000 none
	MENU COLOR tabmsg       37;40 #ff7f8bab #00000000 none
	TIMEOUT $syslinux_timeout
	PROMPT 0
	DEFAULT dpbx

	LABEL dpbx
		MENU LABEL Install D-PBX
		KERNEL /boot/vmlinuz-$_f
		INITRD /boot/initramfs-$_f
		APPEND $initfs_cmdline $kernel_cmdline

	LABEL serial
		MENU LABEL Install D-PBX, serial ttyS0
		KERNEL /boot/vmlinuz-$_f
		INITRD /boot/initramfs-$_f
		APPEND $initfs_cmdline $kernel_cmdline console=ttyS0,115200
	EOF
}

# grub_gen_config writes the UEFI boot menu: the D-PBX picture when the
# firmware has a graphic mode, else the text menu in the D-PBX colors.
# theme.txt puts the menu in the empty middle of the picture. GRUB
# stretches the picture to the screen mode.
grub_gen_config() {
	local _f="${kernel_flavors%% *}"
	cat <<- EOF
	set timeout=5
	set default=0
	set menu_color_normal=white/black
	set menu_color_highlight=black/magenta
	if loadfont /boot/grub/unicode.pf2; then
		insmod all_video
		insmod gfxterm
		insmod png
		set gfxmode=1920x1080,1024x768,auto
		terminal_output gfxterm
		set theme=/boot/grub/theme/theme.txt
	fi

	menuentry "Install D-PBX" {
		linux	/boot/vmlinuz-$_f $initfs_cmdline $kernel_cmdline
		initrd	/boot/initramfs-$_f
	}

	menuentry "Install D-PBX, serial ttyS0" {
		linux	/boot/vmlinuz-$_f $initfs_cmdline $kernel_cmdline console=ttyS0,115200
		initrd	/boot/initramfs-$_f
	}
	EOF
}

# build_grub_cfg writes grub.cfg (the function of mkimg.base.sh), with
# the font and the pictures of the graphic menu.
build_grub_cfg() {
	local grub_cfg="$1"
	mkdir -p "${DESTDIR}/$(dirname $grub_cfg)"
	grub_gen_config > "${DESTDIR}"/$grub_cfg
	apk fetch --root "$APKROOT" --quiet --stdout grub | tar -C "$WORKDIR" -zx usr/share/grub/unicode.pf2
	cp "$WORKDIR"/usr/share/grub/unicode.pf2 "${DESTDIR}/$(dirname $grub_cfg)"/
	mkdir -p "${DESTDIR}/$(dirname $grub_cfg)"/theme
	cp "$DPBX_ISO_DIR"/theme.txt "$DPBX_ISO_DIR"/select_c.png "$DPBX_ISO_DIR"/installer-1920x1080.png \
		"${DESTDIR}/$(dirname $grub_cfg)"/theme/
}

# gen_volid returns the label of the CD (the function of mkimg.base.sh).
# The GRUB of the CD finds its files by this label.
gen_volid() {
	printf "%s" "D-PBX $RELEASE $ARCH" | cut -c1-32
}
