// Package installer is the setup wizard of the D-PBX install CD. It
// installs Alpine Linux with D-PBX on a disk: network, time zone,
// partitions, file systems, root password, then the copy of the
// packages and the boot loader. It can also restore a D-PBX backup on
// the new system.
//
// The answers of the wizard are a Plan. A Plan can also come from a
// cloud-init file (#cloud-config with an "autoinstall" key), for an
// install with no questions. The wizard writes the Plan of each install
// to the new system in the same form.
package installer

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/D-Modem/pbx/system/console"
)

// The modes of an install.
const (
	ModeInstall = "install" // a new system
	ModeRestore = "restore" // a new system, then a D-PBX backup on it
)

// The boot firmware of the machine.
const (
	BootUEFI = "uefi"
	BootBIOS = "bios"
)

// NetConfig is the setting of the network interface of the new system.
type NetConfig = console.NetConfig

// Part is one partition of the disk.
type Part struct {
	Mount string // the mount point, or "swap"
	FS    string // vfat, ext4, xfs, btrfs or swap
	Size  int64  // MiB; 0 is the remaining space
}

// SSH is the setting of the SSH server of the new system.
type SSH struct {
	Server        bool     // install and start the SSH server
	AllowPassword bool     // root can log in with the password
	Keys          []string // authorized keys of root
}

// Keyboard is the keyboard layout of the console, as Alpine names it
// in /usr/share/bkeymaps: for example "de" and "de-nodeadkeys".
type Keyboard struct {
	Layout  string
	Variant string
}

// Plan is all the answers of an install.
type Plan struct {
	Mode     string
	Keyboard Keyboard
	Proxy    string // an http(s) proxy for apk; empty for none
	Mirror   string // the Alpine mirror; empty for dl-cdn.alpinelinux.org
	Hostname string
	Network  NetConfig // Iface empty: no network setting
	Timezone string    // for example "Europe/Berlin"
	Disk     string    // the device, for example "/dev/sda"
	Boot     string    // BootUEFI or BootBIOS
	Parts    []Part
	// LVM puts the partitions other than /boot/efi and /boot on logical
	// volumes of the volume group VG on one partition. Passphrase, if
	// set, encrypts that partition with LUKS.
	LVM         bool
	Passphrase  string
	RootHash    string // the crypt hash of the root password
	SSH         SSH
	Restore     string   // the backup: a path or an http(s) URL
	Channel     string   // "stable" or "edge"
	Repos       []string // the apk repositories of the new system
	Packages    []string // packages in addition to the base set
	Early       []string // shell commands on the CD, before the install
	Late        []string // shell commands in the new system, after the install
	OnError     []string // shell commands on the CD after a failed install
	UserData    map[string]any
	Shutdown    string   // "reboot" (default) or "poweroff"
	Interactive []string // the wizard steps to show; "*" for all
}

// VG is the name of the LVM volume group.
const VG = "dpbx"

// DefaultMirror is the Alpine mirror of a plan with no mirror.
const DefaultMirror = "https://dl-cdn.alpinelinux.org/alpine"

// FileSystems are the file systems that a partition can have, in the
// order of the wizard. Swap and the EFI system partition have their own.
var FileSystems = []string{"ext4", "xfs", "btrfs"}

// MountChoices are the mount points that the partition screen adds, in
// order.
var MountChoices = []string{"/var", "/var/spool/dpbx", "/home", "/srv"}

// hostRe is a host name of RFC 1123: labels of letters, digits and "-".
var hostRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

// DefaultParts returns the default partitions for a boot firmware: the
// EFI system partition (UEFI only), a /boot partition (BIOS with LVM
// only, because extlinux cannot read LVM), 2 GiB of swap, and the root
// file system on the remaining space.
//
//   - boot: BootUEFI or BootBIOS.
//   - lvm: the plan uses LVM.
func DefaultParts(boot string, lvm bool) []Part {
	var p []Part
	switch {
	case boot == BootUEFI:
		p = append(p, Part{Mount: "/boot/efi", FS: "vfat", Size: 512})
	case lvm:
		p = append(p, Part{Mount: "/boot", FS: "ext4", Size: 1024})
	}
	return append(p, Part{Mount: "swap", FS: "swap", Size: 2048}, Part{Mount: "/", FS: "ext4"})
}

// OnDisk reports whether a partition of the plan is a partition of the
// disk. With LVM, the others are logical volumes.
//
//   - pt: the partition.
func (p *Plan) OnDisk(pt Part) bool {
	return !p.LVM || pt.Mount == "/boot/efi" || pt.Mount == "/boot"
}

// NewPlan returns a plan with the defaults: a new install, DHCP, UTC,
// the default partitions and the SSH server with keys only.
//
//   - boot: the boot firmware of the machine.
//   - channel: the release channel of the install CD.
func NewPlan(boot, channel string) *Plan {
	return &Plan{
		Mode:     ModeInstall,
		Hostname: "dpbx",
		Timezone: "UTC",
		Boot:     boot,
		Parts:    DefaultParts(boot, false),
		SSH:      SSH{Server: true},
		Channel:  channel,
		Shutdown: "reboot",
	}
}

// Clone returns a deep copy of the plan, for the install, which runs in
// another goroutine than the wizard.
func (p *Plan) Clone() *Plan {
	q := *p
	q.Network.DNS = slices.Clone(p.Network.DNS)
	q.Parts = slices.Clone(p.Parts)
	q.SSH.Keys = slices.Clone(p.SSH.Keys)
	q.Repos, q.Packages = slices.Clone(p.Repos), slices.Clone(p.Packages)
	q.Early, q.Late, q.OnError = slices.Clone(p.Early), slices.Clone(p.Late), slices.Clone(p.OnError)
	q.Interactive = slices.Clone(p.Interactive)
	q.UserData = maps.Clone(p.UserData)
	return &q
}

// Asks reports whether the wizard shows a step. With no list, an
// unattended plan shows no step.
//
//   - step: the name of the step, for example "network".
func (p *Plan) Asks(step string) bool {
	return slices.Contains(p.Interactive, "*") || slices.Contains(p.Interactive, step)
}

// SortParts puts the partition with the remaining space at the end,
// because sfdisk gives the remaining space only to the last partition.
func (p *Plan) SortParts() {
	slices.SortStableFunc(p.Parts, func(a, b Part) int {
		switch {
		case a.Size == 0 && b.Size != 0:
			return 1
		case a.Size != 0 && b.Size == 0:
			return -1
		}
		return 0
	})
}

// CheckParts finds the errors of the partitions.
func (p *Plan) CheckParts() error {
	var rest, efi int
	seen := map[string]bool{}
	for _, pt := range p.Parts {
		if seen[pt.Mount] && pt.Mount != "swap" {
			return fmt.Errorf("%s is on two partitions", pt.Mount)
		}
		seen[pt.Mount] = true
		switch {
		case pt.Size == 0:
			rest++
		case pt.Size < 32:
			return fmt.Errorf("%s must be 32 MiB or more", pt.Mount)
		}
		switch {
		case pt.Mount == "/boot/efi":
			efi++
			if pt.FS != "vfat" {
				return errors.New("the EFI system partition must be vfat")
			}
		case pt.Mount == "swap":
			if pt.FS != "swap" {
				return errors.New("a swap partition must have the swap file system")
			}
		case !strings.HasPrefix(pt.Mount, "/"):
			return fmt.Errorf("%q is not a mount point", pt.Mount)
		case !slices.Contains(FileSystems, pt.FS):
			return fmt.Errorf("%s: the file system must be %s", pt.Mount, strings.Join(FileSystems, ", "))
		}
	}
	switch {
	case !seen["/"]:
		return errors.New("there is no root (/) partition")
	case rest > 1:
		return errors.New("only one partition can use the remaining space")
	case p.Boot == BootUEFI && efi == 0:
		return errors.New("UEFI needs an EFI system partition (/boot/efi, vfat)")
	case p.Boot == BootBIOS && efi > 0:
		return errors.New("BIOS boot does not use an EFI system partition")
	case p.Boot == BootBIOS && p.diskParts() > 4:
		return errors.New("BIOS boot uses an MBR partition table: 4 partitions or less")
	case p.Boot == BootBIOS && p.LVM && !seen["/boot"]:
		return errors.New("BIOS boot with LVM needs a /boot partition: extlinux cannot read LVM")
	case p.Passphrase != "" && !p.LVM:
		return errors.New("encryption needs LVM")
	}
	return nil
}

// diskParts returns the count of the partitions on the disk: with LVM,
// the logical volumes are on one partition.
func (p *Plan) diskParts() int {
	n := 0
	for _, pt := range p.Parts {
		if p.OnDisk(pt) {
			n++
		}
	}
	if p.LVM {
		n++
	}
	return n
}

// Check finds the errors of a plan before the install starts.
func (p *Plan) Check() error {
	switch {
	case p.Mode != ModeInstall && p.Mode != ModeRestore:
		return fmt.Errorf("mode %q is not install or restore", p.Mode)
	case !hostRe.MatchString(p.Hostname) || len(p.Hostname) > 253:
		return fmt.Errorf("%q is not a host name", p.Hostname)
	case p.Timezone == "":
		return errors.New("there is no time zone")
	case p.Disk == "":
		return errors.New("there is no disk")
	case p.Boot != BootUEFI && p.Boot != BootBIOS:
		return fmt.Errorf("boot %q is not uefi or bios", p.Boot)
	case p.RootHash == "":
		return errors.New("there is no root password")
	case p.Mode == ModeRestore && p.Restore == "":
		return errors.New("there is no backup to restore")
	case p.Shutdown != "" && p.Shutdown != "reboot" && p.Shutdown != "poweroff":
		return fmt.Errorf("shutdown %q is not reboot or poweroff", p.Shutdown)
	}
	return p.CheckParts()
}
