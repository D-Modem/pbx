package installer

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Disk is a block device that the installer can use.
type Disk struct {
	Path      string // for example "/dev/sda"
	Size      int64  // MiB
	Model     string
	Serial    string
	Removable bool
}

// String writes the disk for a list: the path, the size and the model.
func (d Disk) String() string {
	s := fmt.Sprintf("%-14s %8s  %s", d.Path, FormatSize(d.Size), d.Model)
	if d.Removable {
		s += " (removable)"
	}
	return strings.TrimRight(s, " ")
}

// skipDisk reports whether a block device is not a disk for an
// install: RAM disks, loop devices, optical drives, zram, device mapper
// and software RAID members.
//
//   - name: the name in /sys/block.
func skipDisk(name string) bool {
	for _, p := range []string{"loop", "ram", "sr", "zram", "fd", "dm-", "md", "nbd"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ListDisks returns the disks of the machine, largest first.
//
//   - sys: the sysfs folder of the block devices, "/sys/block".
//   - skip: the disks that the installer must not use, for example the
//     disk of the install medium.
func ListDisks(sys string, skip []string) []Disk {
	ents, _ := os.ReadDir(sys)
	var out []Disk
	for _, e := range ents {
		name := e.Name()
		dev := "/dev/" + name
		if skipDisk(name) || slices.Contains(skip, dev) {
			continue
		}
		read := func(f string) string {
			b, _ := os.ReadFile(filepath.Join(sys, name, f))
			return strings.TrimSpace(string(b))
		}
		sectors, _ := strconv.ParseInt(read("size"), 10, 64)
		if sectors == 0 || read("ro") == "1" {
			continue
		}
		serial := read("device/serial")
		if serial == "" {
			serial = read("serial") // NVMe
		}
		out = append(out, Disk{Path: dev, Size: sectors * 512 >> 20, Model: read("device/model"),
			Serial: serial, Removable: read("removable") == "1"})
	}
	slices.SortStableFunc(out, func(a, b Disk) int { return cmp.Compare(b.Size, a.Size) })
	return out
}

// DiskMatch selects the disk of an install with no questions.
type DiskMatch struct {
	Path, Model, Serial string
	Size                string // "largest" (default) or "smallest"
}

// Select returns the disk that matches, from the disks of ListDisks
// (largest first). A removable disk matches only by path.
//
//   - disks: the disks.
func (m DiskMatch) Select(disks []Disk) (Disk, error) {
	var ok []Disk
	for _, d := range disks {
		switch {
		case m.Path != "" && d.Path != m.Path:
		case m.Path == "" && d.Removable:
		case m.Model != "" && !strings.Contains(d.Model, m.Model):
		case m.Serial != "" && d.Serial != m.Serial:
		default:
			ok = append(ok, d)
		}
	}
	if len(ok) == 0 {
		return Disk{}, fmt.Errorf("no disk matches %+v", m)
	}
	if m.Size == "smallest" {
		return ok[len(ok)-1], nil
	}
	return ok[0], nil
}

// PartDev returns the device of a partition. A disk whose name ends
// with a digit (nvme0n1, mmcblk0, loop0) has a "p" before the number.
//
//   - disk: the disk, for example "/dev/sda".
//   - n: the number of the partition, from 1.
func PartDev(disk string, n int) string {
	if r := disk[len(disk)-1]; unicode.IsDigit(rune(r)) {
		return disk + "p" + strconv.Itoa(n)
	}
	return disk + strconv.Itoa(n)
}

// SfdiskScript returns the input of sfdisk for the partitions of a
// plan: GPT for UEFI, MBR (with the root or /boot partition active) for
// BIOS. With LVM, the last partition is the physical volume and has the
// remaining space. The partitions start on 1 MiB boundaries.
//
//   - p: the plan; SortParts first.
func SfdiskScript(p *Plan) string {
	var b strings.Builder
	label := "gpt"
	if p.Boot == BootBIOS {
		label = "dos"
	}
	fmt.Fprintf(&b, "label: %s\n", label)
	// The partition that extlinux boots from.
	active := "/"
	if p.LVM {
		active = "/boot"
	}
	line := func(size int64, typ string, boot bool) {
		if size > 0 {
			fmt.Fprintf(&b, "size=%dMiB, ", size)
		}
		fmt.Fprintf(&b, "type=%s", typ)
		if boot && p.Boot == BootBIOS {
			b.WriteString(", bootable")
		}
		b.WriteString("\n")
	}
	for _, pt := range p.Parts {
		if !p.OnDisk(pt) {
			continue
		}
		// The sfdisk type aliases are the same for GPT and MBR.
		typ := "L"
		switch pt.Mount {
		case "/boot/efi":
			typ = "U"
		case "swap":
			typ = "S"
		}
		line(pt.Size, typ, pt.Mount == active)
	}
	if p.LVM {
		line(0, "V", false)
	}
	return b.String()
}

// LVName returns the name of the logical volume of a mount point:
// "root" for "/", else the path with "_" for "/", for example
// "var_spool_dpbx".
//
//   - mount: the mount point, or "swap".
func LVName(mount string) string {
	if mount == "/" {
		return "root"
	}
	return strings.ReplaceAll(strings.Trim(mount, "/"), "/", "_")
}

// Devices returns the device of each partition of the plan, by index,
// and the partition of the LVM physical volume (empty with no LVM).
func (p *Plan) Devices() (devs []string, pv string) {
	n := 0
	for _, pt := range p.Parts {
		if p.OnDisk(pt) {
			n++
			devs = append(devs, PartDev(p.Disk, n))
		} else {
			devs = append(devs, "/dev/"+VG+"/"+LVName(pt.Mount))
		}
	}
	if p.LVM {
		pv = PartDev(p.Disk, n+1)
	}
	return devs, pv
}

// overhead returns the MiB of the disk that no partition gets: the
// partition tables, and the headers of LVM and LUKS.
func (p *Plan) overhead() int64 {
	o := int64(2)
	if p.LVM {
		o += 8
	}
	if p.Passphrase != "" {
		o += 16
	}
	return o
}

// Fits reports whether the partitions with a fixed size fit on a disk,
// with 1 GiB or more for the partition of the remaining space.
//
//   - disk: the size of the disk in MiB.
func (p *Plan) Fits(disk int64) error {
	free := p.Free(disk)
	rest := slices.ContainsFunc(p.Parts, func(pt Part) bool { return pt.Size == 0 })
	switch {
	case free < 0:
		return fmt.Errorf("the partitions need %s more than the disk has", FormatSize(-free))
	case rest && free < 1024:
		return fmt.Errorf("the remaining space is %s; 1G or more is necessary", FormatSize(max(free, 1)))
	}
	return nil
}

// Free returns the remaining space in MiB for the partition of the
// remaining space.
//
//   - disk: the size of the disk in MiB.
func (p *Plan) Free(disk int64) int64 {
	free := disk - p.overhead()
	for _, pt := range p.Parts {
		free -= pt.Size
	}
	return free
}

// Resolve returns the disk of a match. A path that ListDisks does not
// return (for example a loop device for a test) is used if it is a
// block device.
//
//   - disks: the disks of ListDisks.
func (m DiskMatch) Resolve(disks []Disk) (string, error) {
	d, err := m.Select(disks)
	if err == nil {
		return d.Path, nil
	}
	if m.Path != "" {
		if st, serr := os.Stat(m.Path); serr == nil && st.Mode()&os.ModeDevice != 0 {
			return m.Path, nil
		}
	}
	return "", err
}
