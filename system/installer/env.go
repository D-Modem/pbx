package installer

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/console"
)

// LiveEnv is the Env of the install CD.
type LiveEnv struct {
	Live      Live
	Work      string                // the folder for the state, "/run/dpbx-setup"
	Assets    string                // "/usr/share/dpbx-setup"
	Password  func() string         // the password of the installer user for SSH
	NewEngine func(p *Plan) *Engine // the engine with the paths of the CD
	sys       console.Alpine
}

// Ifaces returns the network interfaces of the CD.
func (l *LiveEnv) Ifaces() []console.Iface { return l.sys.Ifaces() }

// ApplyNetwork writes the setting to the CD and restarts the interface.
func (l *LiveEnv) ApplyNetwork(c NetConfig) error { return l.sys.SetNetwork(c) }

// Keymaps returns the layouts and variants of KeymapDir.
func (l *LiveEnv) Keymaps() map[string][]string {
	out := map[string][]string{}
	dirs, _ := os.ReadDir(KeymapDir)
	for _, d := range dirs {
		files, _ := os.ReadDir(filepath.Join(KeymapDir, d.Name()))
		for _, f := range files {
			if v, ok := strings.CutSuffix(f.Name(), ".bmap.gz"); ok {
				out[d.Name()] = append(out[d.Name()], v)
			}
		}
	}
	return out
}

// ApplyKeymap loads a layout on the console of the CD. Over SSH there
// is no console: the error is not important, thus it is not returned.
func (l *LiveEnv) ApplyKeymap(k Keyboard) error {
	path := filepath.Join(KeymapDir, k.Layout, k.Variant+".bmap.gz")
	if _, err := os.Stat(path); err != nil {
		return err
	}
	exec.Command("sh", "-c", `gzip -dc "$1" | loadkmap`, "sh", path).Run()
	return nil
}

// apkArch returns the Alpine name of the architecture of the CD.
func apkArch() string {
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64", "386": "x86", "riscv64": "riscv64"}[runtime.GOARCH]
}

// get does a GET request and returns the body, at most 1 MiB.
//
//   - url: the address.
func get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// TestMirror gets the index of the main repository of the channel from
// a mirror.
func (l *LiveEnv) TestMirror(ctx context.Context, mirror string) error {
	branch := alpineBranch()
	if l.Live.Channel == "edge" {
		branch = "edge"
	}
	_, err := get(ctx, strings.TrimRight(mirror, "/")+"/"+branch+"/main/"+apkArch()+"/APKINDEX.tar.gz")
	return err
}

// zoneDir is the zoneinfo folder of the CD.
const zoneDir = "/usr/share/zoneinfo"

// Zones returns the time zones of the CD.
func (l *LiveEnv) Zones() []string { return ListZones(zoneDir) }

// ZoneTime returns the time now in a zone.
func (l *LiveEnv) ZoneTime(z string) string { return ZoneTime(zoneDir, z, time.Now()) }

// Disks returns the disks that the install can use.
func (l *LiveEnv) Disks() []Disk { return ListDisks("/sys/block", l.Live.Skip) }

// FindBackups looks for backups on all the drives.
func (l *LiveEnv) FindBackups(ctx context.Context) []Backup {
	return FindBackups(ctx, Exec{}, Partitions("/sys/class/block"), filepath.Join(l.Work, "media"))
}

// StageBackup copies a backup to the work folder.
func (l *LiveEnv) StageBackup(ctx context.Context, src string) (Backup, error) {
	return StageFromDevice(ctx, Exec{}, src, l.Work, filepath.Join(l.Work, "dpbx-restore.tar.gz"))
}

// userRe is a user name of GitHub or Launchpad.
var userRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,38}$`)

// ImportKeys gets the public SSH keys of a GitHub or Launchpad user.
func (l *LiveEnv) ImportKeys(ctx context.Context, site, user string) ([]string, error) {
	if !userRe.MatchString(user) {
		return nil, fmt.Errorf("%q is not a user name", user)
	}
	url := "https://github.com/" + user + ".keys"
	if site == "launchpad" {
		url = "https://launchpad.net/~" + user + "/+sshkeys"
	}
	b, err := get(ctx, url)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, k := range strings.Split(string(b), "\n") {
		if k = strings.TrimSpace(k); strings.HasPrefix(k, "ssh-") || strings.HasPrefix(k, "ecdsa-") || strings.HasPrefix(k, "sk-") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s has no SSH keys on %s", user, site)
	}
	return keys, nil
}

// Optional returns the optional packages of the CD, from the file
// "optional" of Assets: one package on each line, its name and then its
// description.
func (l *LiveEnv) Optional() []Optional {
	f, err := os.Open(filepath.Join(l.Assets, "optional"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Optional
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, desc, _ := strings.Cut(line, " ")
		out = append(out, Optional{Name: name, Description: strings.TrimSpace(desc)})
	}
	return out
}

// SSHAccess returns the SSH help: the addresses, the user and its
// password, and the fingerprints of the host keys.
func (l *LiveEnv) SSHAccess() []string {
	var addrs []string
	for _, i := range l.Ifaces() {
		for _, a := range i.Addrs {
			ip, _, _ := strings.Cut(a, "/")
			addrs = append(addrs, "    ssh installer@"+ip)
		}
	}
	if len(addrs) == 0 {
		return []string{"This system has no network address. Configure the", "network first, then open this help again."}
	}
	out := append([]string{"To connect, SSH to any of these addresses:", ""}, addrs...)
	out = append(out, "", "The password you should use is \""+l.Password()+"\".", "",
		"You should confirm the fingerprints of the host keys:")
	keys, _ := filepath.Glob("/etc/ssh/ssh_host_*_key.pub")
	for _, k := range keys {
		if fp, err := Fingerprint(k); err == nil {
			out = append(out, "    "+fp)
		}
	}
	return out
}

// Fingerprint returns the type and the SHA256 fingerprint of a public
// key file, as "ssh-keygen -l" writes it.
//
//   - path: the .pub file.
func Fingerprint(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return "", errors.New("not a public key")
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(blob)
	return fmt.Sprintf("%-20s SHA256:%s", f[0], base64.RawStdEncoding.EncodeToString(sum[:])), nil
}

// Power restarts or stops the machine.
func (l *LiveEnv) Power(reboot bool) error {
	if reboot {
		return exec.Command("reboot").Run()
	}
	return exec.Command("poweroff").Run()
}

// Engine returns the engine of a plan.
func (l *LiveEnv) Engine(p *Plan) *Engine { return l.NewEngine(p) }

// Autoinstall is a cloud-init file that the installer found.
type Autoinstall struct {
	Data []byte
	From string // where it came from, for the log
	Ask  bool   // ask before the install: "autoinstall" is not on the kernel command line
}

// FindAutoinstall looks for a cloud-init file with an "autoinstall" key,
// as the Ubuntu installer does, in this order:
//
//  1. The NoCloud data source on the kernel command line:
//     "ds=nocloud;s=URL/" (the file URL/user-data).
//  2. A file system with the label CIDATA or cidata, with a user-data
//     file.
//  3. autoinstall.yaml at the top of the install medium (/media/*).
//
// The file of 2 and 3 runs only after a question, unless the kernel
// command line has the word "autoinstall".
//
//   - run: the commands, for the mount.
//   - work: a folder for the mount point.
func FindAutoinstall(ctx context.Context, run Runner, cmdline []byte, work string) (*Autoinstall, error) {
	words := strings.Fields(string(cmdline))
	ask := !slices.Contains(words, "autoinstall")
	for _, w := range words {
		w = strings.Trim(w, `"'`)
		ds, ok := strings.CutPrefix(w, "ds=nocloud")
		if !ok {
			continue
		}
		ds = strings.TrimPrefix(ds, "-net")
		for _, part := range strings.Split(ds, ";") {
			if s, ok := strings.CutPrefix(part, "s="); ok {
				b, err := get(ctx, strings.TrimSuffix(s, "/")+"/user-data")
				if err != nil {
					return nil, err
				}
				return &Autoinstall{Data: b, From: s, Ask: false}, nil
			}
		}
	}
	nolog := func(string) {}
	for _, label := range []string{"CIDATA", "cidata"} {
		var dev []string
		if run.Run(ctx, func(l string) { dev = append(dev, l) }, "", "blkid", "-L", label) != nil || len(dev) == 0 {
			continue
		}
		mnt := filepath.Join(work, "cidata")
		os.MkdirAll(mnt, 0o700)
		if err := run.Run(ctx, nolog, "", "mount", "-o", "ro", strings.TrimSpace(dev[0]), mnt); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(filepath.Join(mnt, "user-data"))
		run.Run(ctx, nolog, "", "umount", mnt)
		if err == nil && strings.Contains(string(b), "autoinstall:") {
			return &Autoinstall{Data: b, From: "the " + label + " volume", Ask: ask}, nil
		}
	}
	files, _ := filepath.Glob("/media/*/autoinstall.yaml")
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			return &Autoinstall{Data: b, From: f, Ask: ask}, nil
		}
	}
	return nil, nil
}
