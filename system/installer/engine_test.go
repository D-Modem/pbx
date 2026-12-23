package installer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeRunner records the commands and makes the files that the commands
// of the copy would make.
type fakeRunner struct {
	cmds   []string
	target string
	fail   string // a command that fails
}

// Run records a command. blkid gives a UUID; apk makes an inittab and
// the init scripts of the services.
func (f *fakeRunner) Run(ctx context.Context, log func(string), stdin, name string, args ...string) error {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if stdin != "" {
		line += " <<" + strings.TrimSpace(stdin)
	}
	f.cmds = append(f.cmds, line)
	if f.fail != "" && strings.HasPrefix(line, f.fail) {
		return os.ErrInvalid
	}
	switch name {
	case "blkid":
		log("uuid-" + filepath.Base(args[len(args)-1]))
	case "apk":
		os.MkdirAll(filepath.Join(f.target, "etc/init.d"), 0o755)
		for _, s := range []string{"devfs", "networking", "chronyd", "sshd"} {
			os.WriteFile(filepath.Join(f.target, "etc/init.d", s), nil, 0o755)
		}
		os.MkdirAll(filepath.Join(f.target, "usr/bin"), 0o755)
		os.WriteFile(filepath.Join(f.target, "usr/bin/dpbx"), nil, 0o755)
		os.MkdirAll(filepath.Join(f.target, "bin"), 0o755)
		os.WriteFile(filepath.Join(f.target, "bin/dmesg"), nil, 0o755)
		os.MkdirAll(filepath.Join(f.target, "usr/share/dpbx"), 0o755)
		os.WriteFile(filepath.Join(f.target, "usr/share/dpbx/nanorc"), []byte("set minibar\n"), 0o644)
		os.WriteFile(filepath.Join(f.target, "etc/nanorc"), []byte("set autoindent"), 0o644)
		os.WriteFile(filepath.Join(f.target, "bin/bash"), nil, 0o755)
		os.WriteFile(filepath.Join(f.target, "etc/passwd"), []byte("root:x:0:0:root:/root:/bin/sh\nbin:x:1:1:bin:/bin:/sbin/nologin\n"), 0o644)
		os.WriteFile(filepath.Join(f.target, "etc/inittab"), []byte("::sysinit:/sbin/openrc sysinit\ntty1::respawn:/sbin/getty 38400 tty1\ntty2::respawn:/sbin/getty 38400 tty2\n"), 0o644)
	}
	return nil
}

// testEngine returns an engine with a fake runner on a temporary
// target, and device nodes that exist (the test files).
func testEngine(t *testing.T, p *Plan) (*Engine, *fakeRunner) {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "mnt")
	keys := filepath.Join(dir, "keys")
	os.MkdirAll(keys, 0o755)
	os.WriteFile(filepath.Join(keys, "a.rsa.pub"), []byte("KEY"), 0o644)
	p.Disk = filepath.Join(dir, "sda")
	for i := range p.Parts {
		os.WriteFile(PartDev(p.Disk, i+1), nil, 0o644)
	}
	r := &fakeRunner{target: target}
	return &Engine{Plan: p, Run: r, Target: target, KeysDir: keys, RepoFile: "/etc/apk/repositories",
		Base: []string{"alpine-base", "linux-lts"}, Work: dir}, r
}

// TestInstallUEFI runs the install of a UEFI plan and checks the
// commands and the files of the new system.
func TestInstallUEFI(t *testing.T) {
	p := NewPlan(BootUEFI, "stable")
	p.RootHash, _ = HashPassword("pw")
	p.Timezone = "Europe/Berlin"
	p.Network = NetConfig{Iface: "eth0", Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}}
	p.SSH.Keys = []string{"ssh-ed25519 AAAA test"}
	p.Late = []string{"echo done"}
	e, r := testEngine(t, p)
	var steps []string
	e.Step = func(n, total int, name string) { steps = append(steps, name) }
	if err := e.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"Partition the disk", "Format the partitions", "Mount the file systems", "Copy the system",
		"Configure the system", "Install the boot loader", "Install the selected packages", "Run the late commands"}
	if !slices.Equal(steps, want) {
		t.Errorf("steps: %v", steps)
	}
	all := strings.Join(r.cmds, "\n")
	for _, w := range []string{
		"sfdisk --wipe always --wipe-partitions always " + p.Disk + " <<label: gpt\nsize=512MiB, type=U\nsize=2048MiB, type=S\ntype=L",
		"mkfs.vfat -F 32 -n EFI " + p.Disk + "1",
		"mkswap -L dpbx-swap " + p.Disk + "2",
		"mkfs.ext4 -F -q -L dpbx-root " + p.Disk + "3",
		"mount -t ext4 " + p.Disk + "3 " + e.Target,
		"apk add --root " + e.Target + " --no-progress",
		"efibootmgr kernel-hooks linux-lts systemd-efistub ukify",
		"chroot " + e.Target + " rc-update add networking boot",
		"chroot " + e.Target + " chpasswd -e <<root:$6$",
		"chroot " + e.Target + " " + ukiHookPath + " lts",
		"chroot " + e.Target + " /bin/sh -c echo done",
		"umount -l " + e.Target,
	} {
		if !strings.Contains(all, w) {
			t.Errorf("no command %q in:\n%s", w, all)
		}
	}
	// The root mounts before the EFI system partition.
	if strings.Index(all, "mount -t ext4") > strings.Index(all, "mount -t vfat") {
		t.Error("the EFI system partition mounts before the root")
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(e.Target, p))
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	for f, w := range map[string]string{
		"/etc/fstab":                                "UUID=uuid-sda3\t/\text4\trw,relatime\t0\t1",
		"/etc/network/interfaces":                   "iface eth0 inet static\n\taddress 192.0.2.10/24\n\tgateway 192.0.2.1",
		"/etc/resolv.conf":                          "nameserver 192.0.2.53",
		"/etc/inittab":                              "tty1::respawn:/usr/bin/dpbx -console",
		"/etc/kernel/cmdline":                       "root=UUID=uuid-sda3 rootfstype=ext4",
		"/root/.ssh/authorized_keys":                "ssh-ed25519 AAAA test",
		"/etc/ssh/sshd_config.d/50-dpbx-setup.conf": "PermitRootLogin prohibit-password",
		"/etc/apk/keys/a.rsa.pub":                   "KEY",
		"/var/log/dpbx-setup/autoinstall-user-data": "timezone: Europe/Berlin",
	} {
		if got := read(f); !strings.Contains(got, w) {
			t.Errorf("%s: no %q in:\n%s", f, w, got)
		}
	}
	// The shell settings of the dpbx package.
	for f, w := range map[string]string{
		"/etc/nanorc":                  "set autoindent\nset minibar\n",
		"/etc/screenrc":                "source /usr/share/dpbx/screenrc\n",
		"/etc/conf.d/consolefont":      `consolefont="ter-v16n.psf.gz"`,
		"/root/.config/btop/btop.conf": "dpbx.theme",
		"/etc/kernel/cmdline":          "console=tty12 vt.default_red=10,200,",
		"/etc/passwd":                  "root:x:0:0:root:/root:/bin/bash\nbin:x:1:1:bin:/bin:/sbin/nologin\n",
	} {
		if got := read(f); !strings.Contains(got, w) {
			t.Errorf("%s: no %q in:\n%s", f, w, got)
		}
	}
	// The OpenRC lines get the colors.
	if got := read("/etc/inittab"); !strings.Contains(got, "::sysinit:/usr/bin/env 'EINFO_COLOR="+OpenRCColors+"' /sbin/openrc sysinit\n") {
		t.Errorf("no OpenRC colors in:\n%s", got)
	}
	// The kernel log follows the other terminals.
	if got := read("/etc/inittab"); !strings.Contains(got, "tty2::respawn:/sbin/getty 38400 tty2\n"+DmesgTTY+"\n") {
		t.Errorf("no kernel log on tty12 in:\n%s", got)
	}
	if l, _ := os.Readlink(filepath.Join(e.Target, "etc/localtime")); l != "/usr/share/zoneinfo/Europe/Berlin" {
		t.Errorf("localtime: %q", l)
	}
	if st, _ := os.Stat(filepath.Join(e.Target, "var/log/dpbx-setup/autoinstall-user-data")); st.Mode().Perm() != 0o600 {
		t.Errorf("the copy of the plan has mode %v", st.Mode())
	}
}

// TestInstallBIOSRestore runs a BIOS install with a restore from a
// local file and xfs, and checks the commands that differ.
func TestInstallBIOSRestore(t *testing.T) {
	p := NewPlan(BootBIOS, "edge")
	p.RootHash, _ = HashPassword("pw")
	p.Parts[1].FS = "xfs"
	p.Mode = ModeRestore
	src := filepath.Join(t.TempDir(), "b.tar.gz")
	os.WriteFile(src, []byte("not checked here"), 0o600)
	p.Restore = src
	e, r := testEngine(t, p)
	e.Staged = src
	if err := e.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(r.cmds, "\n")
	for _, w := range []string{
		"<<label: dos\nsize=2048MiB, type=S\ntype=L, bootable",
		"mkfs.xfs -f -q -L dpbx-root",
		"syslinux xfsprogs",
		"chroot " + e.Target + " extlinux --install /boot",
		"dd bs=440 count=1 conv=notrunc",
		"chroot " + e.Target + " dpbx -config /etc/dpbx/dpbx.json -restore /var/tmp/dpbx-restore.tar.gz -replace -overwrite",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("no command %q in:\n%s", w, all)
		}
	}
	if strings.Contains(all, "efibootmgr") || strings.Contains(all, "Get the backup") {
		t.Error("a BIOS install with a staged backup ran a UEFI or stage command")
	}
	b, _ := os.ReadFile(filepath.Join(e.Target, "etc/apk/repositories"))
	for _, w := range []string{"/alpine/edge/community\n", "https://d-modem.github.io/pbx/edge/dpbx\n",
		"https://d-modem.github.io/login/edge/login\n", "https://d-modem.github.io/bbs/edge/bbs\n"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("repositories of edge: no %q in:\n%s", w, b)
		}
	}
}

// TestInstallError stops at the failed command and still unmounts.
func TestInstallError(t *testing.T) {
	p := NewPlan(BootUEFI, "stable")
	p.RootHash = "$6$x$y"
	e, r := testEngine(t, p)
	r.fail = "apk"
	err := e.Install(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), "Copy the system:") {
		t.Fatalf("error: %v", err)
	}
	if last := r.cmds[len(r.cmds)-1]; !strings.HasPrefix(last, "umount -l") {
		t.Errorf("the last command is %q, not an unmount", last)
	}
}

// TestVTPalette checks the kernel options of the console colors.
func TestVTPalette(t *testing.T) {
	got := VTPalette()
	for _, w := range []string{
		"vt.default_red=10,200,47,255,61,166,",
		"vt.default_grn=15,16,174,138,139,107,",
		"vt.default_blu=28,46,106,61,255,255,",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in %q", w, got)
		}
	}
}

// TestCDPackages checks that the list of the CD has the packages of all
// plans, and never the setup wizard.
func TestCDPackages(t *testing.T) {
	pk := CDPackages([]string{"dpbx", "dpbx-setup", "bash", "bash"})
	for _, want := range []string{"dpbx", "bash", "ukify", "syslinux", "xfsprogs", "btrfs-progs", "lvm2", "cryptsetup", "cloud-init"} {
		if !slices.Contains(pk, want) {
			t.Errorf("CDPackages has no %s: %v", want, pk)
		}
	}
	if slices.Contains(pk, "dpbx-setup") {
		t.Errorf("CDPackages has dpbx-setup: %v", pk)
	}
	if !slices.IsSorted(pk) || len(slices.Compact(slices.Clone(pk))) != len(pk) {
		t.Errorf("CDPackages is not sorted or has copies: %v", pk)
	}
	if !slices.Contains(CDPackages(nil), "linux-lts") {
		t.Error("CDPackages(nil) does not use BasePackages")
	}
}
