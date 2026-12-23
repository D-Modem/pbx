package installer

import (
	"bufio"
	"os"
	"strings"
	"unicode"
)

// Live is what the installer knows about the install CD and the
// machine that it runs on.
type Live struct {
	Boot    string // BootUEFI if the machine booted with UEFI, else BootBIOS
	Channel string // "stable" or "edge", from /etc/dpbx-release
	Version string // the D-PBX version of the CD, from /etc/dpbx-release
	Skip    []string
	// CD is true on the live system of the install CD: the root file
	// system is in memory (tmpfs) and /etc/dpbx-release exists.
	CD bool
}

// ReadLive reads the boot firmware, the release file of the CD and the
// disks of the install medium.
func ReadLive() Live {
	l := Live{Boot: BootBIOS, Channel: "stable"}
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		l.Boot = BootUEFI
	}
	release := false
	if f, err := os.Open("/etc/dpbx-release"); err == nil {
		release = true
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), "=")
			v = strings.Trim(v, `"`)
			switch k {
			case "CHANNEL":
				l.Channel = v
			case "VERSION":
				l.Version = v
			}
		}
		f.Close()
	}
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		l.Skip = MediaDisks(string(b))
		l.CD = release && RootInMemory(string(b))
	}
	return l
}

// RootInMemory reports whether the root file system is tmpfs or ramfs,
// as on a live system of Alpine. An installed system has its root on a
// disk.
//
//   - mounts: the text of /proc/mounts.
func RootInMemory(mounts string) bool {
	fs := ""
	for _, line := range strings.Split(mounts, "\n") {
		// The last mount of "/" is the one that is in use.
		if f := strings.Fields(line); len(f) >= 3 && f[1] == "/" {
			fs = f[2]
		}
	}
	return fs == "tmpfs" || fs == "ramfs"
}

// MediaDisks returns the disks of the file systems under /media, which
// Alpine uses for the install medium (for example /media/sdb1 or
// /media/cdrom). The installer must not erase them.
//
//   - mounts: the text of /proc/mounts.
func MediaDisks(mounts string) []string {
	var out []string
	for _, line := range strings.Split(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.HasPrefix(f[1], "/media/") || !strings.HasPrefix(f[0], "/dev/") {
			continue
		}
		out = append(out, diskOf(f[0]))
	}
	return out
}

// diskOf returns the disk of a partition: "/dev/sdb1" is on "/dev/sdb",
// "/dev/nvme0n1p2" is on "/dev/nvme0n1".
//
//   - dev: the partition.
func diskOf(dev string) string {
	d := strings.TrimRightFunc(dev, unicode.IsDigit)
	if strings.HasSuffix(d, "p") && len(d) > 1 && unicode.IsDigit(rune(d[len(d)-2])) {
		return d[:len(d)-1]
	}
	if d == "/dev/sr" || d == "/dev/nvme" || d == "/dev/mmcblk" || d == "/dev/loop" {
		return dev // a whole device
	}
	return d
}
