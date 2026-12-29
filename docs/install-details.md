# The setup wizard: technical details

This file is the technical data of the setup wizard of the install CD.
[install.md](install.md) tells how to use it.

## Parts

| Part | Function |
| --- | --- |
| `system/installer/plan.go` | `Plan`: all the answers of an install, the default partitions, and the checks |
| `system/installer/cloudconfig.go` | Reads and writes a plan as a cloud-init file with an `autoinstall` key |
| `system/installer/disk.go` | The disks of `/sys/block`, the disk match of a cloud-init file, the `sfdisk` input, the devices of the partitions and the logical volumes |
| `system/installer/engine.go` | `Engine`: the steps of the install (partition, LVM and LUKS, format, mount, copy, configure, boot loader, restore, late commands) |
| `system/installer/crypt.go` | The SHA-512 crypt hash (`$6$`) of the root password |
| `system/installer/backups.go` | Finds D-PBX backups on the drives and copies a backup into memory |
| `system/installer/ui.go`, `pages.go`, `wizard.go` | The screens: fields, lists, the pages of the steps, the boxes and the progress page |
| `system/installer/session.go` | The shared wizard: one wizard for all the terminals, through a Unix socket |
| `system/installer/env.go` | `LiveEnv`: the actions on the install CD (network, keyboard, mirror test, key import, SSH help), and the search for a cloud-init file |
| `cmd/dpbx-setup` | The command: the service, the terminal client, the text mode |
| `packaging/image/` | The files of the live system of the CD: the OpenRC service, the SSH and doas settings, the package lists |

The wizard uses the `Canvas` and the key decoder of the `console`
package. It uses the same colors as the D-PBX console.

## The steps

The name of each step is its name in `interactive-sections`.

| Step | Screen | Notes |
| --- | --- | --- |
| `keyboard` | Keyboard configuration | Layouts of `/usr/share/bkeymaps` (package `kbd-bkeymaps`). Done loads the layout on the console of the CD. The new system loads it at boot (`loadkmap`). |
| `source` | Choose the type of installation | A new system, or a new system with a D-PBX backup. |
| `network` | Network configuration | One interface: DHCP, a static IPv4 address, or no network. Done applies the setting to the CD too, so that SSH and the mirror test work. |
| `proxy` | Proxy configuration | An http(s) proxy. apk on the CD and the new system use it. |
| `apk` | Alpine archive mirror configuration | Done gets `APKINDEX.tar.gz` of the main repository from the mirror. If the test fails, a second Done keeps the mirror. |
| `timezone` | Time zone | The call records and the time conditions use the time zone. |
| `restore` | Restore a D-PBX backup | Only for a restore. The backups on the drives, or a path or URL. |
| `storage` | Guided storage configuration | The disk, LVM, LUKS and its passphrase. |
| `storage-layout` | Storage configuration | The partitions: size, file system, add and remove. |
| (box) | Confirm destructive action | Continue starts the install. The steps before it do not open again. |
| `identity` | Profile configuration | The host name and the root password. |
| `ssh` | SSH configuration | The OpenSSH server, password log-in, and keys from GitHub or Launchpad. |
| `packages` | Optional packages | Only if the CD has the file `/usr/share/dpbx-setup/optional`. |
| (page) | Installing system | The steps, the end of the log, "View full log", then "Reboot Now". |

F1 opens the help menu on all screens: About this installer, Keyboard
shortcuts, Help on SSH access, Enter shell, and View the full log.

### What the installer does not ask

| Item | Reason |
| --- | --- |
| Language | The wizard and Alpine have English only. |
| An update of the installer | The CD has one version of the wizard. |
| A user account | The profile sets the root password. D-PBX runs as root on its own machine. |
| Bonds, VLANs, IPv6 | The installer sets one interface with IPv4. The D-PBX console sets the other items after the install. |

## The install

The install starts after "Confirm destructive action". It runs these
steps. Each step and each command goes to the log.

| Step | Commands |
| --- | --- |
| Get the backup | Only for a restore with no copy yet (autoinstall). The copy goes to `/run/dpbx-setup/dpbx-restore.tar.gz`. |
| Partition the disk | `wipefs -a`, `sfdisk` (GPT for UEFI, MBR for BIOS), `mdev -s` |
| Make the logical volumes | Only with LVM: `cryptsetup luksFormat` and `open` (LUKS2), `pvcreate`, `vgcreate dpbx`, one `lvcreate` for each partition. The volume with the remaining space is the last (`-l 100%FREE`). |
| Format the partitions | `mkfs.vfat -F 32`, `mkswap`, `mkfs.ext4`, `mkfs.xfs` or `mkfs.btrfs`. The labels are `EFI`, `dpbx-root` and `dpbx-NAME`. |
| Mount the file systems | The root on `/mnt`, then the others; then `/proc`, `/sys` and `/dev` |
| Copy the system | `apk add --root /mnt --initdb` with the repositories and keys of the CD. `/etc/mkinitfs/mkinitfs.conf` comes first, with the features of the disks, the file systems, `lvm` and `cryptsetup`. |
| (wait) | The install waits for the profile, SSH and package screens. |
| Configure the system | `fstab` (by UUID), host name, `hosts`, network, `resolv.conf`, time zone, apk repositories of the channel (Alpine and D-Modem), proxy, keyboard, the D-PBX console on tty1, the kernel log on tty12, the boot logo, the console colors and font, the colors of nano, screen and btop, the OpenRC services, the root password (`chpasswd -e`), SSH, cloud-init, and a copy of the plan |
| Install the boot loader | UEFI: a unified kernel image. BIOS: extlinux. |
| Install the selected packages | The packages of the optional packages screen |
| Restore the backup | Only for a restore: `dpbx -config /etc/dpbx/dpbx.json -restore FILE -replace -overwrite` in the new system. The configuration of the backup replaces the default one. |
| Run the late commands | `late-commands` of the cloud-init file, in the new system |

At the end, or after an error, the install unmounts all, deactivates the
volume group and closes the LUKS device. After an error, it runs the
`error-commands`.

The CD keeps the full log in `/var/log/dpbx-setup-install.log`.

### The boot loader

- **UEFI.** The file `/etc/kernel-hooks.d/50-dpbx-uki.hook` makes a
  unified kernel image with `ukify`: the kernel, the initramfs,
  `/etc/kernel/cmdline`, `/etc/os-release` and the D-PBX splash
  (`/usr/share/dpbx/boot/splash.bmp`). It writes
  `\EFI\Linux\dpbx.efi` and a copy at the removable path
  `\EFI\BOOT\BOOTX64.EFI`. The package `kernel-hooks` runs the hook
  again after each kernel update. `efibootmgr` adds a "D-PBX" boot
  entry; if the firmware refuses it, the removable path boots.
- **BIOS.** `extlinux --install /boot` and `mbr.bin` on the disk. With
  LVM, `/boot` is a partition, because extlinux cannot read LVM.

The kernel command line has `root=UUID=...`, or the path of the logical
volume with LVM. With LUKS, it has `cryptroot=UUID=... cryptdm=dpbx-crypt`:
the initramfs asks for the passphrase at boot.

## The cloud-init file

The file is a `#cloud-config` document with an `autoinstall` key. The
keys use the common `autoinstall` format, with some D-PBX keys.

```yaml
#cloud-config
autoinstall:
  version: 1
  interactive-sections: [identity]   # the steps to show; "*" for all
  keyboard: {layout: de, variant: de-nodeadkeys}
  proxy: http://proxy.example:3128/
  apk: {mirror: https://dl-cdn.alpinelinux.org/alpine}
  early-commands: ["echo on the CD, before the install"]
  network:                           # cloud-init network version 2
    version: 2
    ethernets:
      eth0:
        dhcp4: false
        addresses: [192.0.2.10/24]
        routes: [{to: default, via: 192.0.2.1}]
        nameservers: {addresses: [192.0.2.53]}
  timezone: Europe/Berlin
  storage:
    layout:
      name: lvm                      # or direct
      password: a-luks-passphrase    # encrypts the LVM group
      match: {size: largest}         # or path, model, serial
    boot: uefi                       # default: the firmware of the machine
    partitions:                      # default: ESP, 2G swap, the root
      - {mount: /boot/efi, fs: vfat, size: 512M}
      - {mount: swap, fs: swap, size: 4G}
      - {mount: /var/spool/dpbx, fs: xfs, size: 50G}
      - {mount: /, fs: ext4, size: -1}
  identity:
    hostname: pbx1
    password: "$6$..."               # SHA-512 crypt: mkpasswd -m sha-512
  ssh:
    install-server: true
    allow-pw: false
    authorized-keys: ["ssh-ed25519 AAAA... admin@example"]
  restore: {source: https://backup.example/dpbx-20261223.tar.gz}
  packages: [htop]
  late-commands: ["echo in the new system"]
  error-commands: ["echo on the CD, after a failed install"]
  user-data:                         # cloud-init on the first boot
    runcmd: [[touch, /root/first-boot]]
  shutdown: reboot                   # or poweroff
```

| Key | Origin | Notes |
| --- | --- | --- |
| `version`, `interactive-sections`, `keyboard`, `proxy`, `network`, `timezone`, `early-commands`, `late-commands`, `error-commands`, `user-data`, `shutdown` | Common | `network` has one ethernet. |
| `storage.layout` | Common (`direct`, `lvm`, `password`, `match`) | `match.size` is `largest` (default) or `smallest`. A removable disk matches only by `path`. |
| `storage.boot`, `storage.partitions` | D-PBX | A size is `K`, `M`, `G` or `T`, or `-1` for the remaining space. |
| `identity` | Common: `hostname` and `password` | The password is that of root. There is no user. |
| `ssh` | Common | |
| `apk.mirror` | D-PBX | |
| `packages` | Common | apk packages |
| `mode`, `restore.source` | D-PBX | `restore.source` sets `mode: restore`. |
| `channel`, `repositories` | D-PBX | The apk repositories of the new system. Default: `main` and `community` of the mirror, and the shared D-Modem repository (D-PBX, dmodem-login and the BBS), for the Alpine branch of the CD, or `edge` for the edge channel. |

The new system keeps the plan of each install in
`/var/log/dpbx-setup/autoinstall-user-data` (mode 0600). It has the
hash of the root password, but not the LUKS passphrase.

### Where the CD finds the file

The CD looks in this order:

1. `ds=nocloud;s=URL/` on the kernel command line: the file
   `URL/user-data`.
2. A file system with the label `CIDATA` or `cidata` (the NoCloud
   drive of cloud-init), with a `user-data` file.
3. `autoinstall.yaml` at the top of the install medium.

With 2 or 3, the wizard asks "Continue with autoinstall?" before it
erases a disk, unless the kernel command line has the word
`autoinstall`. "No" shows all the screens, with the answers of the
file.

`dpbx-setup -autoinstall FILE` uses a file. `dpbx-setup -autoinstall
FILE -text` installs with no screens and writes the log to standard
output.

## The shared wizard and SSH

The live system of the CD runs one wizard (the OpenRC service
`dpbx-setup`, `dpbx-setup -serve`). Each terminal attaches to it through
the socket `/run/dpbx-setup/wizard.sock` with `dpbx-setup -attach`:

- tty1 (`/etc/inittab`).
- Each SSH log-in of the user `installer`. `sshd` runs `dpbx-setup
  -attach` for that user (`ForceCommand`), not a shell.

All the terminals show the same screen, each at its own size (80 x 24 or
larger). A key of any terminal goes to the wizard. The terminal sends
its keys and its size; the wizard sends the full screen after each
change. A frame on the socket is one type byte, a 4-byte length and the
data.

| Item | Value |
| --- | --- |
| The user | `installer`, group `installer`. The service makes the user at the first start. |
| The password | New and random at each boot (16 letters and digits). F1, "Help on SSH access" shows it, with the addresses and the fingerprints of the host keys. |
| The socket | Mode 0660, group `installer`, in a folder with mode 0750 |
| Enter shell | A root shell on that terminal. Over SSH, `doas /bin/sh -l` (`/etc/doas.d/dpbx-installer.conf`). The other terminals wait. |

The other consoles of the CD (Alt+F2 to Alt+F6) keep a root log-in.
Alt+F12 shows the kernel log (`dmesg --follow`).

## The live system of the CD

Only the CD has `dpbx-setup`. The installer removes it from the package
list of a new system. The wizard stops with an error when the root file
system is not in memory (tmpfs) or `/etc/dpbx-release` is missing: it
does not run on an installed system. `DPBX_SETUP_ANYWHERE=1` turns this
check off, for tests in a VM or a container.

The `dpbx-setup` apk package has the wizard and its files. Only the live
system of the CD installs it.

| File | Use |
| --- | --- |
| `/usr/sbin/dpbx-setup` | The wizard |
| `/etc/init.d/dpbx-setup` | The service (`packaging/image/dpbx-setup.initd`) |
| `/etc/ssh/sshd_config.d/50-dpbx-installer.conf` | The SSH setting of the installer user (`packaging/image/sshd-installer.conf`) |
| `/etc/doas.d/dpbx-installer.conf` | The shell of the installer user (`packaging/image/doas-installer.conf`) |
| `/usr/share/dpbx-setup/splash.bmp` | The splash of the unified kernel image |

The overlay of the CD (`dpbx-install.apkovl.tar.gz`) has these files:

| File | Use |
| --- | --- |
| `/etc/dpbx-release` | `CHANNEL=stable` or `edge`, and `VERSION=` |
| `/etc/apk/repositories`, `/etc/apk/keys` | The repository on the CD (`/media/cdrom/apks`), with all the packages of a new system, and its keys |
| `/etc/apk/world` | The packages of the live system: `packaging/image/live-packages`, `dpbx-setup`, `dpbx` and `bash` |
| `/etc/inittab` | The wizard on tty1 and the kernel log on tty12 (`packaging/image/setup-live.sh`) |
| `/etc/network/interfaces` | DHCP on `eth0` |
| `/etc/runlevels/` | The services: `dpbx-splash`, `networking`, `sshd`, `dpbx-setup` and the services of Alpine |

These files are optional:

| File | Use |
| --- | --- |
| `/usr/share/dpbx-setup/packages` | The base packages of a new system, one on each line. Without it, the wizard uses `installer.BasePackages`. |
| `/usr/share/dpbx-setup/optional` | The optional packages: a name and a description on each line |

The repository on the CD must have a `noarch` folder: apk 3 gets the
`noarch` packages from it.

## Build the CD

The `Packages` workflow (`.github/workflows/packages.yml`) builds the
x86_64 CD after the packages. A pull request does not build the CD,
because the CD takes a long time. A push to `main` signs the CD with
`APK_BUILD_PRIVATE_KEY` and puts it on the `iso-latest` release. Each
push replaces that release.

The `Alpine watch` workflow (`.github/workflows/alpine-watch.yml`)
rebuilds the CD when Alpine has a new release. Each day at 06:17 UTC, it
compares the newest stable release in
`https://alpinelinux.org/releases.json` with the "Built on Alpine" line of
the `iso-latest` notes. When they are different, it starts the `Packages`
workflow on `main`, unless a run is already active. A new stable branch
(for example 3.26) also gets its packages from that run.

| File | Use |
| --- | --- |
| `packaging/iso/build-iso.sh` | Runs `mkimage.sh` of Alpine in an Alpine container. It gets the scripts from the aports branch of the container. |
| `packaging/iso/mkimg.dpbx.sh` | The `dpbx` profile. It replaces some functions of `mkimg.base.sh`: the repository with the `noarch` folder, the boot menus and the volume label. |
| `packaging/iso/genapkovl-dpbx.sh` | Makes the overlay of the live system |
| `packaging/iso/theme.txt`, `select_c.png` | The GRUB theme (UEFI) |
| `packaging/iso/installer-*.png` | The pictures of the boot menus, from the brand repository (`boot/`) |
| `packaging/iso/boot-test.sh` | Boots the CD in QEMU and waits for the SSH server of the live system |

The Go code gives two lists to the build. Thus the CD and the
installer use the same data:

| Command | Output |
| --- | --- |
| `dpbx-setup -cd-packages` | All the packages that an install can need: `installer.CDPackages`. The repository of the CD has these packages and their dependencies. |
| `dpbx-setup -cd-cmdline` | The kernel options of the D-PBX look: `installer.BootOptions` |

To build the CD on a computer with Docker:

    go build -o out/bin/dpbx-x86_64 ./cmd/dpbx
    go build -o out/bin/dpbx-setup-x86_64 ./cmd/dpbx-setup
    docker run --rm -v "$PWD:/work" -e DPBX_PKGVER=0_git1 alpine:3.25 \
      /work/packaging/alpine/build.sh out/bin/dpbx-x86_64 out/bin/dpbx-setup-x86_64
    docker run --rm -v "$PWD:/work" -e DPBX_PKGVER=0_git1 alpine:3.25 \
      /work/packaging/iso/build-iso.sh
    packaging/iso/boot-test.sh out/iso/dpbx-0_git1-x86_64.iso bios out/boot

The CD is `out/iso/dpbx-<version>-x86_64.iso`, about 710 MB.

### The boot menus

| Firmware | Boot loader | Look |
| --- | --- | --- |
| BIOS | SYSLINUX with `vesamenu.c32` | `installer-640x480.png`, the colors of the brand repository (`docs/boot.md`) |
| UEFI | GRUB with `gfxterm` | `theme.txt`: `installer-1920x1080.png`, the menu in the empty middle. With no graphic mode, the text menu in the D-PBX colors. |

The two menus have the same items. The kernel options of the live
system are the same as on an installed system: the boot messages go to
tty12 and the console uses the D-PBX palette.

### The boot test

`boot-test.sh ISO bios|uefi OUT-FOLDER` boots the default item in QEMU
with 2 GB of memory, and with OVMF for UEFI. It passes when the SSH
server of the live system sends its version: then the CD booted, the
initramfs found the repository of the CD, and the live system installed
its packages and started its services. The test saves pictures in
OUT-FOLDER: the boot menu, tty1 with the wizard and tty12 with the
kernel log. The workflow keeps them as the `boot-test` artifact.

On 2026-12-23, with no KVM: the BIOS boot took 96 s and the UEFI boot
took 107 s to the SSH server.

## Tests

| Test | What it does |
| --- | --- |
| `go test ./installer` | The SHA-512 crypt vectors of the specification; the cloud-init keys and a round trip; the disk match, the partitions and LVM; the install of UEFI, BIOS, restore and error plans with a fake runner; all the screens with the keyboard, with a fake CD; the autoinstall question; two terminals on one wizard |
| VM test | On 2026-12-23: a UEFI live system in QEMU with OVMF, the wizard over SSH (`installer@`) and on tty1 at the same time, LVM with LUKS on a second disk |
| Container test | An unattended UEFI install into a disk image in an Alpine 3.25 container; the disk then boots in QEMU with OVMF to the log-in prompt, with the unified kernel image, cloud-init and the SSH setting |

One SHA-512 crypt hash (5,000 rounds) takes about 1.1 ms. One draw and
render of a screen at 80 x 24 for one terminal takes about 47 µs
(`BenchmarkScreen`); the session does this for each terminal after each
change. The install commands take all the other time.
