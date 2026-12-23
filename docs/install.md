# Install D-PBX from the install CD

The D-PBX install CD puts Alpine Linux and D-PBX on a disk. The D-PBX
installer is a setup wizard that asks one question at a time. The
wizard can also put a D-PBX backup on the new
system. [install-details.md](install-details.md) has the technical
data.

![The storage screen of the setup wizard](images/install-layout.png)

## What the wizard does

- **The steps.** Keyboard, type of install,
  network, proxy, mirror, time zone, disk, partitions, profile, SSH and
  optional packages. Then the wizard installs the system and asks you
  to restart.
- **A new system or a restored one.** Select "restored from a backup",
  then a backup on a USB drive or at an http(s) address. The new system
  gets the D-PBX configuration, database and spool files of the backup.
- **Partitions, LVM and encryption.** Use the full disk with partitions,
  or with LVM. With LVM, you can encrypt the disk with LUKS. You can
  change the size and the file system (ext4, xfs or btrfs) of each
  partition, and add partitions such as `/var`.
- **Continue from SSH.** The wizard on the screen of the machine and the
  wizard on SSH are the same wizard. Start on the machine, then
  continue from your desk. Press F1, then "Help on SSH access", for the
  address and the password.
- **Install with no questions.** Put the answers in a cloud-init file.
  The CD reads the file from a `CIDATA` drive, from the CD, or from a
  URL on the kernel command line. The wizard keeps a copy of the
  answers of each install on the new system, so you can make the same
  install again.
- **Less time to wait.** The copy of the system starts after the disk
  screens. The wizard asks for the profile and SSH while the copy runs.

## Get the CD

Download the newest x86_64 CD from the
[iso-latest release](https://github.com/D-Modem/pbx/releases/tag/iso-latest).
Each change to D-PBX makes a new CD. Compare the file with its
`.sha256` file:

    sha256sum -c dpbx-*-x86_64.iso.sha256

To make a USB drive, write the ISO file to the full drive. This erases
the drive. On Linux:

    dd if=dpbx-VERSION-x86_64.iso of=/dev/sdX bs=4M conv=fsync

The CD boots on a PC with BIOS or with UEFI. Secure Boot must be off.
The boot menu has two items:

| Item | Use |
| --- | --- |
| Install D-PBX | Starts after 5 seconds |
| Install D-PBX, serial ttyS0 | Also sends the kernel messages to the first serial port at 115200 baud |

![The boot menu of the CD with UEFI](images/iso-grub.png)

## Install

1. Boot the machine from the install CD (USB drive or ISO).
2. Answer the questions of each screen. Press Enter for Done and Esc for
   Back.
3. Read the "Confirm destructive action" box. Continue erases the disk.
4. Answer the profile, SSH and package screens.
5. When the wizard shows "Install complete!", remove the CD and select
   "Reboot Now".

The new system starts with the D-PBX console on its screen
([console.md](console.md)).

## Continue from SSH

1. On the machine, press F1, then select "Help on SSH access".
2. On your computer, type the `ssh installer@ADDRESS` command that the
   box shows.
3. Compare the host key with a fingerprint in the box, then type the
   password of the box.

Your computer and the machine show the same screen. A key on either one
changes it. The title bar shows the number of terminals.

## Restore a backup

Make a backup on the old system first ([backup.md](backup.md)):

    dpbx -config /etc/dpbx/dpbx.json -backup /media/usb/dpbx-backup.tar.gz

On the "Choose the type of installation" screen, select "restored from
a backup". The wizard finds the backups on the USB drives. You can also
type a path or an http(s) URL. The wizard copies the backup into memory
before it erases the disk, thus the backup can be on the old disk of the
same machine.
