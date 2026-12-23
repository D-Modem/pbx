package installer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// example is a cloud-init file with all the keys.
const example = `#cloud-config
autoinstall:
  version: 1
  interactive-sections: [identity]
  keyboard: {layout: de, variant: de-nodeadkeys}
  proxy: http://proxy.example:3128/
  apk: {mirror: https://mirror.example/alpine}
  early-commands: ["echo early"]
  network:
    version: 2
    ethernets:
      eth1:
        dhcp4: false
        addresses: [192.0.2.10/24]
        routes: [{to: default, via: 192.0.2.1}]
        nameservers: {addresses: [192.0.2.53]}
  timezone: Europe/Berlin
  storage:
    layout: {name: lvm, password: luks-pass, match: {size: largest}}
    boot: bios
  identity: {hostname: pbx1, password: "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"}
  ssh: {install-server: true, allow-pw: true, authorized-keys: ["ssh-ed25519 AAAA a@b"]}
  restore: {source: "https://backup.example/dpbx.tar.gz"}
  packages: [htop]
  late-commands: ["echo late"]
  error-commands: ["echo error"]
  user-data: {runcmd: [[touch, /x]]}
  shutdown: poweroff
`

// TestParseCloudConfig reads all the keys, then writes the plan and
// reads it again.
func TestParseCloudConfig(t *testing.T) {
	p, dm, err := ParseCloudConfig([]byte(example), NewPlan(BootUEFI, "stable"))
	if err != nil {
		t.Fatal(err)
	}
	want := NetConfig{Iface: "eth1", Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}}
	if !reflect.DeepEqual(p.Network, want) {
		t.Errorf("network: %+v", p.Network)
	}
	if p.Mode != ModeRestore || p.Restore == "" || p.Boot != BootBIOS || !p.LVM || p.Passphrase != "luks-pass" ||
		p.Keyboard.Variant != "de-nodeadkeys" || p.Proxy == "" || p.Mirror == "" || p.Hostname != "pbx1" ||
		!p.SSH.AllowPassword || p.Shutdown != "poweroff" || len(p.Early) != 1 || len(p.OnError) != 1 ||
		!p.Asks("identity") || p.Asks("network") || dm.Size != "largest" {
		t.Errorf("plan: %+v %+v", p, dm)
	}
	// BIOS with LVM has a /boot partition.
	if p.Parts[0].Mount != "/boot" {
		t.Errorf("parts: %+v", p.Parts)
	}
	p.Disk = "/dev/sda"
	if err := p.Check(); err != nil {
		t.Error(err)
	}
	out, err := p.CloudConfig()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "luks-pass") {
		t.Error("the copy of the plan has the passphrase")
	}
	q, dm2, err := ParseCloudConfig(out, NewPlan(BootUEFI, "stable"))
	if err != nil {
		t.Fatal(err)
	}
	q.Disk, q.Passphrase, q.Interactive, p.Interactive = dm2.Path, p.Passphrase, nil, nil
	if !reflect.DeepEqual(p, q) {
		t.Errorf("round trip:\n%+v\n%+v\n%s", p, q, out)
	}
}

// TestParseCloudConfigErrors checks the errors of bad files.
func TestParseCloudConfigErrors(t *testing.T) {
	for _, bad := range []string{
		"#cloud-config\nhostname: x\n",
		"autoinstall: {version: 2}",
		"autoinstall: {version: 1, identity: {hostname: x, password: plain}}",
		"autoinstall: {version: 1, storage: {layout: {name: zfs}}}",
		"autoinstall: {version: 1, storage: {layout: {name: direct}, partitions: [{mount: /, fs: ext4, size: big}]}}",
		"autoinstall: {version: 1, network: {version: 2, ethernets: {eth0: {addresses: [10.0.0.1]}}}}",
	} {
		if _, _, err := ParseCloudConfig([]byte(bad), NewPlan(BootUEFI, "stable")); err == nil {
			t.Errorf("no error for %q", bad)
		}
	}
}

// TestSizes checks ParseSize and FormatSize.
func TestSizes(t *testing.T) {
	for in, want := range map[string]int64{"512M": 512, "2G": 2048, "2GiB": 2048, "1.5G": 1536, "1T": 1 << 20, "-1": 0, "100": 100} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d %v", in, got, err)
		}
	}
	if FormatSize(2048) != "2G" || FormatSize(512) != "512M" || FormatSize(0) != "rest" {
		t.Error("FormatSize")
	}
}

// TestPlanChecks checks the errors of the partitions.
func TestPlanChecks(t *testing.T) {
	base := func() *Plan {
		p := NewPlan(BootUEFI, "stable")
		p.Disk, p.RootHash = "/dev/sda", "$6$x$y"
		return p
	}
	for name, f := range map[string]func(p *Plan){
		"no root":       func(p *Plan) { p.Parts = p.Parts[:2] },
		"two rest":      func(p *Plan) { p.Parts[1].Size = 0 },
		"no ESP":        func(p *Plan) { p.Parts = p.Parts[1:] },
		"bad fs":        func(p *Plan) { p.Parts[2].FS = "ntfs" },
		"bad host":      func(p *Plan) { p.Hostname = "a_b" },
		"crypt w/o lvm": func(p *Plan) { p.Passphrase = "x" },
		"bios lvm":      func(p *Plan) { p.Boot, p.LVM, p.Parts = BootBIOS, true, DefaultParts(BootBIOS, false) },
	} {
		p := base()
		f(p)
		if p.Check() == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := base().Check(); err != nil {
		t.Error(err)
	}
	p := base()
	if p.Fits(4096) != nil || p.Fits(2048) == nil {
		t.Error("Fits")
	}
}

// TestDisks reads disks from a fake sysfs, and selects one.
func TestDisks(t *testing.T) {
	sys := t.TempDir()
	add := func(name, size, model, removable string) {
		os.MkdirAll(filepath.Join(sys, name, "device"), 0o755)
		os.WriteFile(filepath.Join(sys, name, "size"), []byte(size+"\n"), 0o644)
		os.WriteFile(filepath.Join(sys, name, "device/model"), []byte(model+"\n"), 0o644)
		os.WriteFile(filepath.Join(sys, name, "removable"), []byte(removable), 0o644)
	}
	add("sda", "41943040", "SSD", "0")       // 20 GiB
	add("sdb", "83886080", "USB stick", "1") // 40 GiB, removable
	add("nvme0n1", "209715200", "NVMe", "0") // 100 GiB
	add("loop0", "1000", "", "0")
	add("sr0", "1000", "", "1")
	disks := ListDisks(sys, []string{"/dev/sdc"})
	if len(disks) != 3 || disks[0].Path != "/dev/nvme0n1" || disks[0].Size != 102400 {
		t.Fatalf("disks: %+v", disks)
	}
	for m, want := range map[DiskMatch]string{
		{}:                 "/dev/nvme0n1",
		{Size: "smallest"}: "/dev/sda",
		{Path: "/dev/sdb"}: "/dev/sdb",
		{Model: "SSD"}:     "/dev/sda",
	} {
		if d, err := m.Select(disks); err != nil || d.Path != want {
			t.Errorf("%+v: %v %v", m, d, err)
		}
	}
	if PartDev("/dev/nvme0n1", 2) != "/dev/nvme0n1p2" || PartDev("/dev/sda", 1) != "/dev/sda1" {
		t.Error("PartDev")
	}
	if got := MediaDisks("/dev/sdb1 /media/sdb1 vfat ro 0 0\n/dev/sr0 /media/cdrom iso9660 ro 0 0\n/dev/sda2 / ext4 rw 0 0\n"); !reflect.DeepEqual(got, []string{"/dev/sdb", "/dev/sr0"}) {
		t.Errorf("MediaDisks: %v", got)
	}
}

// TestLVMLayout checks the partitions and devices of an LVM plan.
func TestLVMLayout(t *testing.T) {
	p := NewPlan(BootBIOS, "stable")
	p.LVM, p.Parts, p.Disk = true, DefaultParts(BootBIOS, true), "/dev/sda"
	p.Parts = append(p.Parts, Part{Mount: "/var/spool/dpbx", FS: "xfs", Size: 4096})
	p.SortParts()
	devs, pv := p.Devices()
	want := []string{"/dev/sda1", "/dev/dpbx/swap", "/dev/dpbx/var_spool_dpbx", "/dev/dpbx/root"}
	if !reflect.DeepEqual(devs, want) || pv != "/dev/sda2" {
		t.Errorf("devices: %v %s", devs, pv)
	}
	if got := SfdiskScript(p); got != "label: dos\nsize=1024MiB, type=L, bootable\ntype=V\n" {
		t.Errorf("sfdisk: %q", got)
	}
}
