package installer

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/backup"
)

// Backup is a D-PBX backup that the wizard found or got.
type Backup struct {
	Source   string // the path or URL that the user gave, or the path on a drive
	Local    string // the local copy of StageBackup
	Manifest backup.Manifest
}

// String writes the backup for a list: the date, the counts and the
// source.
func (b Backup) String() string {
	return fmt.Sprintf("%s  %d rows, %d files  %s", b.Manifest.Created.Local().Format("2006-01-02 15:04"),
		b.Manifest.Rows, b.Manifest.Files, b.Source)
}

// StageBackup copies a backup from a file or a URL to a local file (in
// RAM on the install CD) and reads its manifest. The copy is necessary
// because the backup can be on the disk that the install erases.
//
//   - src: the path or the http(s) URL.
//   - dst: the local file.
func StageBackup(ctx context.Context, src, dst string) (Backup, error) {
	b := Backup{Source: src, Local: dst}
	if err := fetchBackup(ctx, src, dst); err != nil {
		return b, err
	}
	f, err := os.Open(dst)
	if err != nil {
		return b, err
	}
	defer f.Close()
	b.Manifest, err = backup.ReadManifest(f)
	return b, err
}

// Partitions returns the block devices that can have a file system
// with backups: each partition, and each disk with no partitions. It
// does not return RAM disks, loop devices and zram.
//
//   - sys: "/sys/class/block".
func Partitions(sys string) []string {
	ents, _ := os.ReadDir(sys)
	parent := map[string]bool{}
	var parts, disks []string
	for _, e := range ents {
		n := e.Name()
		if skipDisk(n) && !strings.HasPrefix(n, "sr") {
			continue
		}
		if _, err := os.Stat(filepath.Join(sys, n, "partition")); err == nil {
			parts = append(parts, "/dev/"+n)
			// The parent of a partition is the folder above it in
			// /sys/devices.
			if real, err := filepath.EvalSymlinks(filepath.Join(sys, n)); err == nil {
				parent[filepath.Base(filepath.Dir(real))] = true
			}
			continue
		}
		disks = append(disks, n)
	}
	for _, d := range disks {
		if !parent[d] {
			parts = append(parts, "/dev/"+d)
		}
	}
	return parts
}

// FindBackups mounts each device read-only, finds the D-PBX backups
// in its top three folder levels, and unmounts it again. A device with
// no file system that mount knows is skipped.
//
//   - run: the commands.
//   - devs: the devices, from Partitions.
//   - dir: a folder for the mount points.
func FindBackups(ctx context.Context, run Runner, devs []string, dir string) []Backup {
	var out []Backup
	nolog := func(string) {}
	for _, dev := range devs {
		mnt := filepath.Join(dir, filepath.Base(dev))
		os.MkdirAll(mnt, 0o700)
		if run.Run(ctx, nolog, "", "mount", "-o", "ro", dev, mnt) != nil {
			os.Remove(mnt)
			continue
		}
		for _, p := range findTarGz(mnt, 3) {
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			m, err := backup.ReadManifest(f)
			f.Close()
			if err == nil {
				rel, _ := filepath.Rel(mnt, p)
				out = append(out, Backup{Source: dev + ":/" + filepath.ToSlash(rel), Manifest: m})
			}
		}
		run.Run(ctx, nolog, "", "umount", mnt)
		os.Remove(mnt)
	}
	return out
}

// findTarGz returns the .tar.gz files in a folder, down to a depth.
//
//   - root: the folder.
//   - depth: the folder levels to look in; 1 is the folder only.
func findTarGz(root string, depth int) []string {
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() && rel != "." && strings.Count(rel, string(filepath.Separator)) >= depth-1 {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() && strings.HasSuffix(p, ".tar.gz") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// StageFromDevice copies a backup that FindBackups found ("DEV:/path")
// to a local file. It mounts the device read-only for the copy.
//
//   - run: the commands.
//   - src: "DEV:/path".
//   - dir: a folder for the mount point.
//   - dst: the local file.
func StageFromDevice(ctx context.Context, run Runner, src, dir, dst string) (Backup, error) {
	dev, rel, ok := strings.Cut(src, ":")
	if !ok || !strings.HasPrefix(dev, "/dev/") {
		return StageBackup(ctx, src, dst)
	}
	mnt := filepath.Join(dir, "stage-"+time.Now().Format("150405"))
	if err := os.MkdirAll(mnt, 0o700); err != nil {
		return Backup{}, err
	}
	defer os.Remove(mnt)
	if err := run.Run(ctx, func(string) {}, "", "mount", "-o", "ro", dev, mnt); err != nil {
		return Backup{}, err
	}
	defer run.Run(context.Background(), func(string) {}, "", "umount", mnt)
	b, err := StageBackup(ctx, filepath.Join(mnt, rel), dst)
	b.Source = src
	return b, err
}
