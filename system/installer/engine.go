package installer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/console"
)

// BasePackages are the packages of each new system: the base of Alpine,
// the tools of the first release checklist, the monitor tools of the
// sysop (htop, btop, iotop-c, iftop, nethogs), the GNU tools in place
// of the BusyBox ones, and D-PBX. The install CD can replace the list
// (Engine.Base).
var BasePackages = []string{
	"alpine-base", "linux-lts", "linux-firmware-none", "mkinitfs", "e2fsprogs", "dosfstools",
	"bash", "busybox", "nano", "nano-syntax", "shadow", "shadow-login", "linux-pam",
	"openssh", "openssh-server-pam", "chrony", "ca-certificates", "tzdata",
	"iproute2", "ethtool", "pciutils", "usbutils", "nftables", "tcpdump", "sngrep",
	"htop", "screen", "iotop-c", "iftop", "nethogs", "btop", "less", "7zip", "dmesg", "bash-completion", "kbd", "font-terminus", "ncurses-terminfo",
	"coreutils", "findutils", "grep", "sed", "diffutils", "procps-ng", "psmisc",
	"ffmpeg", "ghostscript", "flite", "espeak-ng", "ppp-daemon", "sox",
	"dpbx",
}

// Services are the OpenRC services of a new system, by run level.
var Services = map[string][]string{
	"sysinit":  {"devfs", "dmesg", "mdev", "hwdrivers", "dpbx-splash"},
	"boot":     {"consolefont", "modules", "sysctl", "hostname", "bootmisc", "syslog", "hwclock", "swap", "networking", "seedrng"},
	"default":  {"chronyd", "crond", "acpid", "dpbx", "local"},
	"shutdown": {"mount-ro", "killprocs", "savecache"},
}

// Engine runs the install of a plan.
type Engine struct {
	Plan   *Plan
	Run    Runner
	Target string   // the mount point of the new system, "/mnt"
	Base   []string // the base packages; nil: BasePackages
	// RepoFile and KeysDir are the apk repositories and keys of the
	// install CD, for the copy: "/etc/apk/repositories" and
	// "/etc/apk/keys".
	RepoFile, KeysDir string
	Assets            string // the boot pictures: splash.bmp; "/usr/share/dpbx-setup"
	// Staged is the local copy of the backup of a restore. If it is
	// empty, the install gets the backup first, before it erases the
	// disk; Work is the folder for the copy.
	Staged, Work string
	Log          func(line string)
	// Step tells that a step starts: its number from 1, the count and
	// its name.
	Step func(n, total int, name string)
	// Ready, if set, waits for the rest of the answers (profile, SSH,
	// packages) before the install configures the system, and returns
	// the full plan. The wizard starts the install after the storage
	// screens, and asks the rest while the
	// copy runs.
	Ready func(ctx context.Context) (*Plan, error)

	mounts []string // what to unmount at the end, in reverse order
	devs   []string // the device of each partition of the plan
	pv     string   // the partition of the LVM physical volume
	lvm    bool     // the volume group is active
	crypt  bool     // the LUKS device is open
}

// cryptName is the device-mapper name of the LUKS partition.
const cryptName = "dpbx-crypt"

// step is one step of the install.
type step struct {
	name string
	fn   func(context.Context) error
}

// steps returns the steps of the plan.
func (e *Engine) steps() []step {
	var s []step
	if e.Plan.Mode == ModeRestore && e.Staged == "" {
		s = append(s, step{"Get the backup", e.stage})
	}
	s = append(s, step{"Partition the disk", e.partition})
	if e.Plan.LVM {
		s = append(s, step{"Make the logical volumes", e.volumes})
	}
	s = append(s, []step{
		{"Format the partitions", e.format},
		{"Mount the file systems", e.mount},
		{"Copy the system", e.copySystem},
		{"Configure the system", e.configure},
		{"Install the boot loader", e.bootLoader},
	}...)
	// The packages screen comes after the start of the install: the
	// step is always there, and does nothing with no packages.
	s = append(s, step{"Install the selected packages", e.extraPackages})
	if e.Plan.Mode == ModeRestore {
		s = append(s, step{"Restore the backup", e.restore})
	}
	if len(e.Plan.Late) > 0 {
		s = append(s, step{"Run the late commands", e.late})
	}
	return s
}

// Install runs all the steps. It unmounts the new system at the end,
// also after an error.
//
//   - ctx: stops the install between commands.
func (e *Engine) Install(ctx context.Context) (err error) {
	check := *e.Plan
	if e.Ready != nil && check.RootHash == "" {
		check.RootHash = "$6$x$y" // the profile comes later; Ready checks it
	}
	if err := check.Check(); err != nil {
		return err
	}
	if e.Log == nil {
		e.Log = func(string) {}
	}
	if e.Plan.Proxy != "" {
		// apk and the other commands use the proxy of the environment.
		for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
			os.Setenv(k, e.Plan.Proxy)
		}
	}
	e.devs, e.pv = e.Plan.Devices()
	defer func() {
		err = errors.Join(err, e.unmount())
		if err != nil {
			e.shell(context.Background(), e.Plan.OnError)
		}
	}()
	steps := e.steps()
	for i, s := range steps {
		if s.name == "Configure the system" && e.Ready != nil {
			e.Log("== Wait for the profile and the SSH setting")
			p, err := e.Ready(ctx)
			if err != nil {
				return err
			}
			e.Plan = p
		}
		if e.Step != nil {
			e.Step(i+1, len(steps), s.name)
		}
		e.Log("== " + s.name)
		if err := s.fn(ctx); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	e.Log("== The install is complete.")
	return nil
}

// cmd runs a command and logs it.
//
//   - name, args: the command.
func (e *Engine) cmd(ctx context.Context, name string, args ...string) error {
	e.Log("$ " + name + " " + strings.Join(args, " "))
	return e.Run.Run(ctx, e.Log, "", name, args...)
}

// output runs a command and returns its output with no log.
//
//   - name, args: the command.
func (e *Engine) output(ctx context.Context, name string, args ...string) (string, error) {
	var lines []string
	err := e.Run.Run(ctx, func(l string) { lines = append(lines, l) }, "", name, args...)
	return strings.TrimSpace(strings.Join(lines, "\n")), err
}

// chroot runs a command in the new system.
//
//   - name, args: the command.
func (e *Engine) chroot(ctx context.Context, name string, args ...string) error {
	return e.cmd(ctx, "chroot", append([]string{e.Target, name}, args...)...)
}

// path returns a path in the new system.
//
//   - p: the absolute path in the new system.
func (e *Engine) path(p string) string { return filepath.Join(e.Target, p) }

// write writes a file in the new system and makes its folder.
//
//   - p: the absolute path in the new system.
//   - text: the content.
//   - mode: the permissions.
func (e *Engine) write(p, text string, mode os.FileMode) error {
	full := e.path(p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	e.Log("write " + p)
	return os.WriteFile(full, []byte(text), mode)
}

// dev returns the device of the partition at index i of the plan: a
// partition of the disk, or a logical volume.
//
//   - i: the index in Plan.Parts.
func (e *Engine) dev(i int) string { return e.devs[i] }

// shell runs shell commands on the CD, for the early and error
// commands. It logs the errors and goes on.
//
//   - cmds: the commands.
func (e *Engine) shell(ctx context.Context, cmds []string) {
	for _, c := range cmds {
		if err := e.cmd(ctx, "/bin/sh", "-c", c); err != nil {
			e.Log(err.Error())
		}
	}
}

// partition erases the disk and writes the partition table.
func (e *Engine) partition(ctx context.Context) error {
	e.Plan.SortParts()
	// Old signatures of RAID or LVM on the disk stop the kernel from
	// reading the new table.
	if err := e.cmd(ctx, "wipefs", "-a", e.Plan.Disk); err != nil {
		return err
	}
	script := SfdiskScript(e.Plan)
	e.Log("$ sfdisk " + e.Plan.Disk + " <<EOF\n" + script + "EOF")
	if err := e.Run.Run(ctx, e.Log, script, "sfdisk", "--wipe", "always", "--wipe-partitions", "always", e.Plan.Disk); err != nil {
		return err
	}
	// mdev makes the device nodes of the new partitions.
	e.Run.Run(ctx, e.Log, "", "mdev", "-s")
	for i, pt := range e.Plan.Parts {
		if e.Plan.OnDisk(pt) {
			if err := waitFor(ctx, e.dev(i)); err != nil {
				return err
			}
		}
	}
	if e.pv != "" {
		return waitFor(ctx, e.pv)
	}
	return nil
}

// volumes encrypts the physical volume with LUKS if the plan has a
// passphrase, then makes the volume group and a logical volume for each
// partition that is not on the disk. The logical volume with the
// remaining space is the last.
func (e *Engine) volumes(ctx context.Context) error {
	pv := e.pv
	if pass := e.Plan.Passphrase; pass != "" {
		e.Log("$ cryptsetup luksFormat " + pv)
		if err := e.Run.Run(ctx, e.Log, pass, "cryptsetup", "luksFormat", "--type", "luks2", "--batch-mode", "--key-file", "-", pv); err != nil {
			return err
		}
		e.Log("$ cryptsetup open " + pv + " " + cryptName)
		if err := e.Run.Run(ctx, e.Log, pass, "cryptsetup", "open", "--key-file", "-", pv, cryptName); err != nil {
			return err
		}
		e.crypt = true
		pv = "/dev/mapper/" + cryptName
	}
	if err := e.cmd(ctx, "pvcreate", "-ff", "-y", pv); err != nil {
		return err
	}
	if err := e.cmd(ctx, "vgcreate", VG, pv); err != nil {
		return err
	}
	e.lvm = true
	for _, pt := range e.Plan.Parts {
		if e.Plan.OnDisk(pt) {
			continue
		}
		size := []string{"-L", fmt.Sprintf("%dM", pt.Size)}
		if pt.Size == 0 {
			size = []string{"-l", "100%FREE"}
		}
		args := append([]string{"-y", "-W", "y", "-n", LVName(pt.Mount)}, size...)
		if err := e.cmd(ctx, "lvcreate", append(args, VG)...); err != nil {
			return err
		}
	}
	return nil
}

// waitFor waits up to 10 seconds for a device node.
//
//   - dev: the device.
func waitFor(ctx context.Context, dev string) error {
	for range 50 {
		if _, err := os.Stat(dev); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s did not appear", dev)
}

// label returns the file system label of a partition: "dpbx-root" for
// the root, else "dpbx-" and the last part of the mount point. A FAT
// label has 11 characters or less.
//
//   - pt: the partition.
func label(pt Part) string {
	switch pt.Mount {
	case "/":
		return "dpbx-root"
	case "/boot/efi":
		return "EFI"
	}
	return "dpbx-" + path.Base(pt.Mount)
}

// format makes the file systems.
func (e *Engine) format(ctx context.Context) error {
	for i, pt := range e.Plan.Parts {
		dev, l := e.dev(i), label(pt)
		var err error
		switch pt.FS {
		case "vfat":
			err = e.cmd(ctx, "mkfs.vfat", "-F", "32", "-n", l, dev)
		case "swap":
			err = e.cmd(ctx, "mkswap", "-L", l, dev)
		case "ext4":
			err = e.cmd(ctx, "mkfs.ext4", "-F", "-q", "-L", l, dev)
		case "xfs":
			err = e.cmd(ctx, "mkfs.xfs", "-f", "-q", "-L", l, dev)
		case "btrfs":
			err = e.cmd(ctx, "mkfs.btrfs", "-f", "-q", "-L", l, dev)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// mounted returns the indexes of the partitions with a mount point,
// with the shortest mount point first, so that "/" comes before "/var".
func (e *Engine) mounted() []int {
	var idx []int
	for i, pt := range e.Plan.Parts {
		if pt.Mount != "swap" {
			idx = append(idx, i)
		}
	}
	// A mount point is longer than the mount point of its parent.
	slices.SortStableFunc(idx, func(a, b int) int {
		return len(e.Plan.Parts[a].Mount) - len(e.Plan.Parts[b].Mount)
	})
	return idx
}

// mount mounts the file systems of the new system on Target, then the
// /dev, /proc and /sys of the install CD for the commands in chroot.
func (e *Engine) mount(ctx context.Context) error {
	for _, i := range e.mounted() {
		dir := e.path(e.Plan.Parts[i].Mount)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := e.cmd(ctx, "mount", "-t", e.Plan.Parts[i].FS, e.dev(i), dir); err != nil {
			return err
		}
		e.mounts = append(e.mounts, dir)
	}
	for _, m := range [][]string{
		{"-t", "proc", "proc", "/proc"},
		{"--rbind", "/sys", "/sys"},
		{"--rbind", "/dev", "/dev"},
	} {
		dir := e.path(m[len(m)-1])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := e.cmd(ctx, "mount", append(m[:len(m)-1], dir)...); err != nil {
			return err
		}
		e.mounts = append(e.mounts, dir)
	}
	return nil
}

// unmount unmounts all that mount mounted, in reverse order. A tree
// of --rbind has mounts under it, thus the unmount is lazy (-l).
func (e *Engine) unmount() error {
	var errs []error
	for i := len(e.mounts) - 1; i >= 0; i-- {
		if err := e.Run.Run(context.Background(), e.Log, "", "umount", "-l", e.mounts[i]); err != nil {
			errs = append(errs, err)
		}
	}
	e.mounts = nil
	if e.lvm {
		errs = append(errs, e.Run.Run(context.Background(), e.Log, "", "vgchange", "-an", VG))
		e.lvm = false
	}
	if e.crypt {
		errs = append(errs, e.Run.Run(context.Background(), e.Log, "", "cryptsetup", "close", cryptName))
		e.crypt = false
	}
	return errors.Join(errs...)
}

// The packages that a plan adds to the base packages.
var (
	UEFIPackages  = []string{"ukify", "systemd-efistub", "efibootmgr", "kernel-hooks"}
	BIOSPackages  = []string{"syslinux"}
	XFSPackages   = []string{"xfsprogs"}
	BtrfsPackages = []string{"btrfs-progs"}
	LVMPackages   = []string{"lvm2"}
	CryptPackages = []string{"cryptsetup"}
	// cloud-init grows the root file system with resize2fs.
	CloudPackages = []string{"cloud-init", "e2fsprogs-extra"}
)

// setupPackage is the package of the setup wizard. It is only on the CD.
const setupPackage = "dpbx-setup"

// sortPackages sorts the list, removes the copies and removes the setup
// wizard: an installed system never gets it, even from a base list of a
// CD that names it.
//
//   - pk: the package names. The function changes the list.
func sortPackages(pk []string) []string {
	pk = slices.DeleteFunc(pk, func(p string) bool { return p == setupPackage })
	slices.Sort(pk)
	return slices.Compact(pk)
}

// CDPackages returns all the packages that an install can need: the
// base and the packages of all plans. The repository of the install CD
// must have them (packaging/iso).
//
//   - base: the base packages; nil: BasePackages.
func CDPackages(base []string) []string {
	if base == nil {
		base = BasePackages
	}
	pk := slices.Concat(base, UEFIPackages, BIOSPackages, XFSPackages, BtrfsPackages,
		LVMPackages, CryptPackages, CloudPackages)
	return sortPackages(pk)
}

// packages returns the packages of the new system: the base, the tools
// of the boot loader and the file systems, and the packages of the plan.
func (e *Engine) packages() []string {
	pk := slices.Clone(e.Base)
	if pk == nil {
		pk = slices.Clone(BasePackages)
	}
	if e.Plan.Boot == BootUEFI {
		pk = append(pk, UEFIPackages...)
	} else {
		pk = append(pk, BIOSPackages...)
	}
	for _, pt := range e.Plan.Parts {
		switch pt.FS {
		case "xfs":
			pk = append(pk, XFSPackages...)
		case "btrfs":
			pk = append(pk, BtrfsPackages...)
		}
	}
	if e.Plan.LVM {
		pk = append(pk, LVMPackages...)
	}
	if e.Plan.Passphrase != "" {
		pk = append(pk, CryptPackages...)
	}
	if e.Plan.UserData != nil {
		pk = append(pk, CloudPackages...)
	}
	return sortPackages(pk)
}

// mkinitfsFeatures are the features of the initramfs of a new system:
// the drivers of the disks that D-PBX can boot from, and its file
// systems. The install adds lvm and cryptsetup when the plan needs them.
const mkinitfsFeatures = "ata base ide scsi usb virtio nvme mmc ext4 xfs btrfs vfat keymap kms"

// features returns the mkinitfs features of the plan.
func (e *Engine) features() string {
	f := mkinitfsFeatures
	if e.Plan.LVM {
		f += " lvm"
	}
	if e.Plan.Passphrase != "" {
		f += " cryptsetup"
	}
	return f
}

// copySystem installs the packages in the new system with apk, from the
// repositories of the install CD.
func (e *Engine) copySystem(ctx context.Context) error {
	keys, err := os.ReadDir(e.KeysDir)
	if err != nil {
		return err
	}
	for _, k := range keys {
		b, err := os.ReadFile(filepath.Join(e.KeysDir, k.Name()))
		if err != nil {
			return err
		}
		if err := e.write("/etc/apk/keys/"+k.Name(), string(b), 0o644); err != nil {
			return err
		}
	}
	// The kernel package makes the initramfs with this file, thus it
	// must be there before apk.
	if err := e.write("/etc/mkinitfs/mkinitfs.conf", "features=\""+e.features()+"\"\n", 0o644); err != nil {
		return err
	}
	return e.apkAdd(ctx, true, e.packages())
}

// apkAdd installs packages in the new system with the apk of the CD,
// from the repositories of the CD.
//
//   - initdb: make the package database (the first apk only).
//   - pkgs: the packages.
func (e *Engine) apkAdd(ctx context.Context, initdb bool, pkgs []string) error {
	args := []string{"add", "--root", e.Target, "--no-progress", "--keys-dir", e.KeysDir, "--repositories-file", e.RepoFile}
	if initdb {
		args = append(args, "--initdb")
	}
	return e.cmd(ctx, "apk", append(args, pkgs...)...)
}

// uuid returns the file system UUID of a device.
//
//   - dev: the device.
func (e *Engine) uuid(ctx context.Context, dev string) (string, error) {
	u, err := e.output(ctx, "blkid", "-s", "UUID", "-o", "value", dev)
	if err == nil && u == "" {
		err = fmt.Errorf("%s has no UUID", dev)
	}
	return u, err
}

// Fstab returns the fstab of the plan.
//
//   - uuids: the UUID of each partition of the plan, by index.
func (p *Plan) Fstab(uuids []string) string {
	var b strings.Builder
	b.WriteString("# <device>\t<mount point>\t<type>\t<options>\t<dump>\t<pass>\n")
	for i, pt := range p.Parts {
		opts, pass := "rw,relatime", 2
		switch {
		case pt.FS == "swap":
			opts, pass = "sw", 0
		case pt.Mount == "/":
			pass = 1
		case pt.FS == "vfat":
			opts = "rw,relatime,fmask=0177,dmask=0077"
		}
		if pt.FS == "xfs" || pt.FS == "btrfs" {
			pass = 0 // fsck does nothing for these file systems
		}
		fmt.Fprintf(&b, "UUID=%s\t%s\t%s\t%s\t0\t%d\n", uuids[i], map[bool]string{true: "none", false: pt.Mount}[pt.FS == "swap"], pt.FS, opts, pass)
	}
	b.WriteString("tmpfs\t/tmp\ttmpfs\tnosuid,nodev\t0\t0\n")
	return b.String()
}

// DModemRepos are the D-Modem apk repositories of a new system, as
// "<site>/%s/<repository>" with the Alpine branch in place of %s. Each
// repository of the D-Modem suite publishes its own packages: D-PBX
// (dpbx), dmodem-login (login) and the BBS (bbs). The key
// d-modem-alpine.pub signs all of them.
var DModemRepos = []string{
	"https://d-modem.github.io/pbx/%s/dpbx",
	"https://d-modem.github.io/login/%s/login",
	"https://d-modem.github.io/bbs/%s/bbs",
}

// Repositories returns the apk repositories of the new system: those of
// the plan, or the main and community repositories of the channel and
// the D-Modem repositories (DModemRepos), so that apk updates D-PBX and
// can install dmodem-login and the BBS.
//
//   - alpine: the Alpine branch of the stable channel, for example
//     "v3.25".
func (p *Plan) Repositories(alpine string) string {
	if len(p.Repos) > 0 {
		return strings.Join(p.Repos, "\n") + "\n"
	}
	branch := alpine
	if p.Channel == "edge" {
		branch = "edge"
	}
	mirror := strings.TrimRight(cmp.Or(p.Mirror, DefaultMirror), "/")
	var b strings.Builder
	for _, r := range []string{"main", "community"} {
		fmt.Fprintf(&b, "%s/%s/%s\n", mirror, branch, r)
	}
	for _, r := range DModemRepos {
		fmt.Fprintf(&b, r+"\n", branch)
	}
	return b.String()
}

// file is a file that the install writes in the new system.
type file struct {
	path, text string
	mode       os.FileMode
}

// configure writes the setting of the new system: fstab, host name,
// network, time zone, repositories, console, services, root password,
// SSH, cloud-init, and a copy of the plan.
func (e *Engine) configure(ctx context.Context) error {
	p := e.Plan
	uuids := make([]string, len(p.Parts))
	for i := range p.Parts {
		u, err := e.uuid(ctx, e.dev(i))
		if err != nil {
			return err
		}
		uuids[i] = u
	}
	short, _, _ := strings.Cut(p.Hostname, ".")
	hosts := fmt.Sprintf("127.0.0.1\t%s %s localhost.localdomain localhost\n::1\t\tlocalhost localhost.localdomain\n", p.Hostname, short)
	files := []file{
		{"/etc/fstab", p.Fstab(uuids), 0o644},
		{"/etc/hostname", p.Hostname + "\n", 0o644},
		{"/etc/hosts", hosts, 0o644},
		{"/etc/timezone", p.Timezone + "\n", 0o644},
		{"/etc/apk/repositories", p.Repositories(alpineBranch()), 0o644},
		// The text of Alpine for a new user goes: the MOTD of D-PBX
		// (/etc/profile.d/dpbx-motd.sh) shows the live status instead.
		{"/etc/motd", "", 0o644},
	}
	if p.Network.Iface != "" {
		ifaces := console.SetStanza("auto lo\niface lo inet loopback\n", p.Network)
		files = append(files, file{"/etc/network/interfaces", ifaces, 0o644})
		if !p.Network.DHCP && len(p.Network.DNS) > 0 {
			var r strings.Builder
			for _, d := range p.Network.DNS {
				fmt.Fprintf(&r, "nameserver %s\n", d)
			}
			files = append(files, file{"/etc/resolv.conf", r.String(), 0o644})
		}
	}
	if p.Proxy != "" {
		files = append(files, file{"/etc/profile.d/proxy.sh",
			"export http_proxy=" + p.Proxy + " https_proxy=" + p.Proxy + "\n", 0o644})
	}
	for _, f := range files {
		if err := e.write(f.path, f.text, f.mode); err != nil {
			return err
		}
	}
	if err := e.timezone(); err != nil {
		return err
	}
	if err := e.keymap(ctx); err != nil {
		return err
	}
	if err := e.inittab(); err != nil {
		return err
	}
	if err := e.shellFiles(); err != nil {
		return err
	}
	for _, lvl := range []string{"sysinit", "boot", "default", "shutdown"} {
		for _, s := range Services[lvl] {
			// A service of a package that the CD replaced is not there:
			// that is not an error.
			if _, err := os.Stat(e.path("/etc/init.d/" + s)); err != nil {
				e.Log("skip the service " + s + ": not installed")
				continue
			}
			if err := e.chroot(ctx, "rc-update", "add", s, lvl); err != nil {
				return err
			}
		}
	}
	e.Log("$ chpasswd -e (root)")
	if err := e.Run.Run(ctx, e.Log, "root:"+p.RootHash+"\n", "chroot", e.Target, "chpasswd", "-e"); err != nil {
		return err
	}
	if err := e.ssh(ctx); err != nil {
		return err
	}
	if err := e.cloudInit(ctx); err != nil {
		return err
	}
	cc, err := p.CloudConfig()
	if err != nil {
		return err
	}
	// The copy of the plan can make the same install again. It has the
	// hash of the root password: only root can read it.
	return e.write("/var/log/dpbx-setup/autoinstall-user-data", string(cc), 0o600)
}

// alpineBranch returns the Alpine branch of the install CD, from
// /etc/alpine-release, for example "v3.25". With no file, it is "edge".
func alpineBranch() string {
	b, err := os.ReadFile("/etc/alpine-release")
	if err != nil {
		return "edge"
	}
	parts := strings.SplitN(strings.TrimSpace(string(b)), ".", 3)
	if len(parts) < 2 || strings.Contains(parts[1], "_") {
		return "edge" // an edge release is "3.26_alpha20261201"
	}
	return "v" + parts[0] + "." + parts[1]
}

// timezone sets /etc/localtime to the zone file of the plan.
func (e *Engine) timezone() error {
	lt := e.path("/etc/localtime")
	os.Remove(lt)
	return os.Symlink("/usr/share/zoneinfo/"+e.Plan.Timezone, lt)
}

// DmesgTTY is the inittab line of the kernel log on tty12 (Alt+F12): the
// dmesg of util-linux follows the new messages, with times and colors.
const DmesgTTY = "tty12::respawn:/bin/dmesg --follow --ctime --color=always --nopager"

// OpenRCColors are the colors of the boot messages of OpenRC in the
// D-PBX palette: the 8 terminal colors, with ";1" for bold. Magenta is
// the purple of D-PBX.
const OpenRCColors = "good=5;1:hilite=5;1:bracket=7:warn=3;1:bad=1;1"

// Palette is the 16 colors of the Linux console in the D-PBX palette (the
// brand repository, docs/palette.md), in the order of the ANSI colors:
// black, red, green, yellow, blue, magenta, cyan and white, then their
// bright forms. Black is the navy of the brand; magenta is its purple.
var Palette = [16]uint32{
	0x0a0f1c, 0xc8102e, 0x2fae6a, 0xff8a3d, 0x3d8bff, 0xa66bff, 0x2fb8c8, 0xc8d2ea,
	0x7f8bab, 0xff4d5e, 0x3ddc84, 0xffd23d, 0x6ea8ff, 0xc49bff, 0x5ee0ef, 0xf2f4fa,
}

// BootOptions returns the kernel options of the D-PBX look, for a new
// system and for the install CD. The boot messages go to tty12, so that
// tty1 shows only the logo of dpbx-splash and then the status screen.
// No Tux. The consoles use the D-PBX palette.
func BootOptions() string {
	return "quiet logo.nologo console=tty12 " + VTPalette()
}

// VTPalette returns the kernel options that set the colors of the Linux
// console to Palette: vt.default_red, vt.default_grn and vt.default_blu.
func VTPalette() string {
	var r, g, b []string
	for _, c := range Palette {
		r = append(r, strconv.Itoa(int(c>>16)))
		g = append(g, strconv.Itoa(int(c>>8&0xff)))
		b = append(b, strconv.Itoa(int(c&0xff)))
	}
	return "vt.default_red=" + strings.Join(r, ",") + " vt.default_grn=" + strings.Join(g, ",") +
		" vt.default_blu=" + strings.Join(b, ",")
}

// shellFiles turns on the shell settings of the dpbx package: the
// console font, the colors of nano and screen, and the btop theme of
// root. A system with no dpbx keeps the settings of Alpine.
func (e *Engine) shellFiles() error {
	if _, err := os.Stat(e.path("/usr/share/dpbx/nanorc")); err != nil {
		return nil
	}
	if err := e.write("/etc/conf.d/consolefont", "# The console font of D-PBX: Terminus, 8x16.\nconsolefont=\"ter-v16n.psf.gz\"\n", 0o644); err != nil {
		return err
	}
	// nano allows no "set" in an included file: add the whole file.
	nano, err := os.ReadFile(e.path("/usr/share/dpbx/nanorc"))
	if err != nil {
		return err
	}
	if err := e.appendText("/etc/nanorc", string(nano)); err != nil {
		return err
	}
	if err := e.appendText("/etc/screenrc", "source /usr/share/dpbx/screenrc\n"); err != nil {
		return err
	}
	if err := e.rootBash(); err != nil {
		return err
	}
	return e.write("/root/.config/btop/btop.conf", "color_theme = \"/usr/share/btop/themes/dpbx.theme\"\ntheme_background = True\n", 0o644)
}

// rootBash makes bash the log-in shell of root, so that SSH and the
// consoles get the prompt and the colors of /etc/bash/dpbx.sh. A system
// with no bash keeps the shell of Alpine (/bin/sh).
func (e *Engine) rootBash() error {
	if _, err := os.Stat(e.path("/bin/bash")); err != nil {
		return nil
	}
	b, err := os.ReadFile(e.path("/etc/passwd"))
	if err != nil {
		return err
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if f := strings.Split(l, ":"); len(f) == 7 && f[0] == "root" {
			f[6] = "/bin/bash"
			lines[i] = strings.Join(f, ":")
		}
	}
	return e.write("/etc/passwd", strings.Join(lines, "\n"), 0o644)
}

// appendText adds a text to the end of a file of the new system, once:
// a file that has the text already does not change.
//
//   - p: the absolute path in the new system.
//   - text: the text, with its last newline.
func (e *Engine) appendText(p, text string) error {
	b, err := os.ReadFile(e.path(p))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	old := string(b)
	if strings.Contains(old, text) {
		return nil
	}
	if old != "" && !strings.HasSuffix(old, "\n") {
		old += "\n"
	}
	return e.write(p, old+text, 0o644)
}

// inittab puts the D-PBX console on tty1 in place of its getty, the
// kernel log on tty12, and the D-PBX colors on the OpenRC lines. A system with no dpbx (a test, or a base list with
// no D-PBX) keeps the getty. A system with only the dmesg of BusyBox (a
// link, which cannot follow) gets no kernel log.
func (e *Engine) inittab() error {
	b, err := os.ReadFile(e.path("/etc/inittab"))
	if err != nil {
		return err
	}
	_, err = os.Stat(e.path("/usr/bin/dpbx"))
	console := err == nil
	if !console {
		e.Log("keep the getty on tty1: /usr/bin/dpbx is not installed")
	}
	fi, err := os.Lstat(e.path("/bin/dmesg"))
	dmesg := err == nil && fi.Mode().IsRegular()

	var lines []string
	last := -1 // the index of the last ttyN line
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case console && strings.HasPrefix(l, "tty1::"):
			l = "tty1::respawn:/usr/bin/dpbx -console -config /etc/dpbx/dpbx.json"
		case dmesg && strings.HasPrefix(l, "tty12::"):
			continue // the new line follows the other terminals
		case strings.HasPrefix(l, "::") && strings.Contains(l, ":/sbin/openrc"):
			// BusyBox init runs a line with quotes through sh.
			l = strings.Replace(l, ":/sbin/openrc", ":/usr/bin/env 'EINFO_COLOR="+OpenRCColors+"' /sbin/openrc", 1)
		}
		lines = append(lines, l)
		if strings.HasPrefix(l, "tty") {
			last = len(lines) - 1
		}
	}
	if dmesg {
		lines = slices.Insert(lines, last+1, DmesgTTY)
	}
	return e.write("/etc/inittab", strings.Join(lines, "\n"), 0o644)
}

// ssh writes the keys of root and the setting of the SSH server, and
// adds the server to the boot.
func (e *Engine) ssh(ctx context.Context) error {
	s := e.Plan.SSH
	if len(s.Keys) > 0 {
		if err := e.write("/root/.ssh/authorized_keys", strings.Join(s.Keys, "\n")+"\n", 0o600); err != nil {
			return err
		}
		os.Chmod(e.path("/root/.ssh"), 0o700)
	}
	if !s.Server {
		return nil
	}
	root := "prohibit-password"
	if s.AllowPassword {
		root = "yes"
	}
	conf := "# Written by dpbx-setup.\nUsePAM yes\nPermitRootLogin " + root + "\n"
	if !s.AllowPassword {
		conf += "PasswordAuthentication no\nKbdInteractiveAuthentication no\n"
	}
	if err := e.write("/etc/ssh/sshd_config.d/50-dpbx-setup.conf", conf, 0o644); err != nil {
		return err
	}
	return e.chroot(ctx, "rc-update", "add", "sshd", "default")
}

// cloudInit gives the user-data of the plan to cloud-init on the first
// boot of the new system, with the NoCloud seed folder.
func (e *Engine) cloudInit(ctx context.Context) error {
	if e.Plan.UserData == nil {
		return nil
	}
	ud, err := userData(e.Plan.UserData)
	if err != nil {
		return err
	}
	// Only the seed folder: the search of the other data sources takes
	// time at each boot.
	if err := e.write("/etc/cloud/cloud.cfg.d/90-dpbx.cfg", "datasource_list: [NoCloud, None]\n", 0o644); err != nil {
		return err
	}
	seed := "/var/lib/cloud/seed/nocloud/"
	if err := e.write(seed+"meta-data", "instance-id: dpbx-"+e.Plan.Hostname+"\nlocal-hostname: "+e.Plan.Hostname+"\n", 0o600); err != nil {
		return err
	}
	if err := e.write(seed+"user-data", ud, 0o600); err != nil {
		return err
	}
	return e.chroot(ctx, "setup-cloud-init")
}

// bootLoader makes the new system bootable: a unified kernel image on
// the EFI system partition for UEFI, or extlinux for BIOS.
func (e *Engine) bootLoader(ctx context.Context) error {
	ri := e.partIndex("/")
	root, err := e.uuid(ctx, e.dev(ri))
	if err != nil {
		return err
	}
	fs := e.Plan.Parts[ri].FS
	rootArg := "UUID=" + root
	if e.Plan.LVM {
		rootArg = e.dev(ri) // the initramfs finds a volume by its path
	}
	cmdline := fmt.Sprintf("root=%s rootfstype=%s modules=sd-mod,usb-storage,%s", rootArg, fs, fs)
	if e.Plan.Passphrase != "" {
		luks, err := e.uuid(ctx, e.pv)
		if err != nil {
			return err
		}
		cmdline += " cryptroot=UUID=" + luks + " cryptdm=" + cryptName
	}
	cmdline += " " + BootOptions()
	if e.Plan.Boot == BootBIOS {
		return e.extlinux(ctx, cmdline)
	}
	if err := e.write("/etc/kernel/cmdline", cmdline+"\n", 0o644); err != nil {
		return err
	}
	if err := e.write(ukiHookPath, ukiHook, 0o755); err != nil {
		return err
	}
	if b, err := os.ReadFile(filepath.Join(e.Assets, "splash.bmp")); err == nil {
		if err := e.write("/usr/share/dpbx/boot/splash.bmp", string(b), 0o644); err != nil {
			return err
		}
	}
	// The hook makes the image now; kernel-hooks runs it again after
	// each update of the kernel.
	if err := e.chroot(ctx, ukiHookPath, "lts", "", ""); err != nil {
		return err
	}
	// A boot entry in the firmware. Some firmware does not let the
	// operating system add entries: the copy at the removable path
	// (BOOTX64.EFI), which the hook writes, then boots.
	if err := e.cmd(ctx, "efibootmgr", "--create", "--disk", e.Plan.Disk, "--part", fmt.Sprint(e.partIndex("/boot/efi")+1),
		"--label", "D-PBX", "--loader", `\EFI\Linux\dpbx.efi`); err != nil {
		e.Log("efibootmgr failed; the system boots from \\EFI\\BOOT\\BOOTX64.EFI")
	}
	return nil
}

// partIndex returns the index of the partition of a mount point, or -1.
//
//   - mount: the mount point.
func (e *Engine) partIndex(mount string) int {
	return slices.IndexFunc(e.Plan.Parts, func(p Part) bool { return p.Mount == mount })
}

// ukiHookPath is the kernel hook that makes the unified kernel image.
const ukiHookPath = "/etc/kernel-hooks.d/50-dpbx-uki.hook"

// ukiHook makes the unified kernel image of a kernel flavor with ukify,
// with the D-PBX splash. kernel-hooks runs it with the flavor, the new
// version and the old version; an empty new version is a removal.
const ukiHook = `#!/bin/sh
# Written by dpbx-setup: makes the unified kernel image of D-PBX.
set -eu
flavor=$1 new=${2-}
[ "$flavor" = lts ] || exit 0
esp=/boot/efi
if [ -z "$new" ] && [ -n "${3-}" ]; then
	rm -f "$esp/EFI/Linux/dpbx.efi"
	exit 0
fi
splash=
[ -f /usr/share/dpbx/boot/splash.bmp ] && splash=--splash=/usr/share/dpbx/boot/splash.bmp
mkdir -p "$esp/EFI/Linux" "$esp/EFI/BOOT"
ukify build --linux=/boot/vmlinuz-$flavor --initrd=/boot/initramfs-$flavor \
	--cmdline=@/etc/kernel/cmdline --os-release=@/etc/os-release $splash \
	--output="$esp/EFI/Linux/dpbx.efi.new"
mv "$esp/EFI/Linux/dpbx.efi.new" "$esp/EFI/Linux/dpbx.efi"
cp "$esp/EFI/Linux/dpbx.efi" "$esp/EFI/BOOT/BOOTX64.EFI"
`

// extlinux installs extlinux in /boot and its MBR code on the disk.
//
//   - cmdline: the kernel command line.
func (e *Engine) extlinux(ctx context.Context, cmdline string) error {
	conf := "# Written by dpbx-setup.\nDEFAULT dpbx\nPROMPT 0\nTIMEOUT 30\n" +
		"LABEL dpbx\n  MENU LABEL D-PBX\n  LINUX /boot/vmlinuz-lts\n  INITRD /boot/initramfs-lts\n" +
		"  APPEND " + cmdline + "\n"
	if err := e.write("/boot/extlinux.conf", conf, 0o644); err != nil {
		return err
	}
	if err := e.chroot(ctx, "extlinux", "--install", "/boot"); err != nil {
		return err
	}
	return e.cmd(ctx, "dd", "bs=440", "count=1", "conv=notrunc", "if="+e.path("/usr/share/syslinux/mbr.bin"), "of="+e.Plan.Disk)
}

// extraPackages installs the packages that the plan adds to the base,
// for example the packages of the optional packages screen.
func (e *Engine) extraPackages(ctx context.Context) error {
	if len(e.Plan.Packages) == 0 {
		e.Log("No packages were selected.")
		return nil
	}
	return e.apkAdd(ctx, false, e.Plan.Packages)
}

// keymap copies the keyboard layout of the plan from the CD to the new
// system and loads it at boot.
func (e *Engine) keymap(ctx context.Context) error {
	k := e.Plan.Keyboard
	if k.Layout == "" {
		return nil
	}
	v := cmp.Or(k.Variant, k.Layout)
	b, err := os.ReadFile(filepath.Join(KeymapDir, k.Layout, v+".bmap.gz"))
	if err != nil {
		return err
	}
	if err := e.write("/etc/keymap/"+v+".bmap.gz", string(b), 0o644); err != nil {
		return err
	}
	if err := e.write("/etc/conf.d/loadkmap", "KEYMAP=/etc/keymap/"+v+".bmap.gz\n", 0o644); err != nil {
		return err
	}
	return e.chroot(ctx, "rc-update", "add", "loadkmap", "boot")
}

// KeymapDir is the folder of the keyboard layouts of the CD (package
// kbd-bkeymaps).
var KeymapDir = "/usr/share/bkeymaps"

// restorePath is where the backup goes in the new system for the
// restore.
const restorePath = "/var/tmp/dpbx-restore.tar.gz"

// stage gets the backup before the install erases the disk, because
// the backup can be on that disk.
func (e *Engine) stage(ctx context.Context) error {
	dst := filepath.Join(e.Work, "dpbx-restore.tar.gz")
	b, err := StageFromDevice(ctx, e.Run, e.Plan.Restore, e.Work, dst)
	if err != nil {
		return err
	}
	e.Log("backup of " + b.String())
	e.Staged = dst
	return nil
}

// restore copies the backup into the new system and restores it with
// dpbx. The configuration of the backup replaces the default one.
func (e *Engine) restore(ctx context.Context) error {
	if err := fetchBackup(ctx, e.Staged, e.path(restorePath)); err != nil {
		return err
	}
	defer os.Remove(e.path(restorePath))
	os.Remove(e.path("/etc/dpbx/dpbx.json"))
	return e.chroot(ctx, "dpbx", "-config", "/etc/dpbx/dpbx.json", "-restore", restorePath, "-replace", "-overwrite")
}

// fetchBackup copies a backup from a file or an http(s) URL.
//
//   - src: the path or the URL.
//   - dst: the file to write, with mode 0600.
func fetchBackup(ctx context.Context, src, dst string) error {
	var r io.ReadCloser
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return fmt.Errorf("%s: %s", src, resp.Status)
		}
		r = resp.Body
	} else {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		r = f
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// late runs the late commands of the plan in the new system.
func (e *Engine) late(ctx context.Context) error {
	for _, c := range e.Plan.Late {
		if err := e.chroot(ctx, "/bin/sh", "-c", c); err != nil {
			return err
		}
	}
	return nil
}
