package sandbox

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// cgroupRoot is the mount point of cgroup v2, and procCgroup the
// cgroup file of this process; a test changes them.
var (
	cgroupRoot = "/sys/fs/cgroup"
	procCgroup = "/proc/self/cgroup"
)

// setup makes the cgroups of the profiles and checks the namespaces.
func setup(limits map[string]Limits, log *slog.Logger) *box {
	b := &box{limits: limits}
	if dirs, err := makeCgroups(limits); err != nil {
		log.Warn("sandbox: no cgroup limits for the helpers", "err", err)
	} else {
		b.cgroups = dirs
		if err := b.try(Media); err != nil {
			log.Warn("sandbox: no cgroup limits for the helpers: the kernel cannot start a program in a cgroup", "err", err)
			b.cgroups = nil
		}
	}
	b.netns, b.userns = true, os.Geteuid() != 0
	if err := b.try(""); err != nil {
		log.Warn("sandbox: the helpers keep the network: no network namespaces", "err", err)
		b.netns = false
	}
	log.Info("sandbox: on", "cgroups", len(b.cgroups) > 0, "no_network", b.netns)
	return b
}

// try runs /bin/true with the cgroup of a profile (empty: none) and a
// network namespace if the box has them.
func (b *box) try(profile string) error {
	cmd := exec.Command("/bin/true")
	l := Limits{Network: profile != ""}
	if profile == "" {
		profile = "-" // no cgroup
	}
	done := b.apply(cmd, profile, l)
	defer done()
	return cmd.Run()
}

// apply sets the cgroup, the namespaces and the process group of a
// command. It returns a function that closes the cgroup folder.
func (b *box) apply(cmd *exec.Cmd, profile string, l Limits) func() {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	a := cmd.SysProcAttr
	a.Setpgid = true
	a.Pdeathsig = syscall.SIGKILL
	if !l.Network && b.netns {
		a.Cloneflags |= syscall.CLONE_NEWNET
		if b.userns {
			// Not root: a user namespace gives the right to make the
			// network namespace. The program keeps its user.
			a.Cloneflags |= syscall.CLONE_NEWUSER
			a.UidMappings = []syscall.SysProcIDMap{{ContainerID: os.Geteuid(), HostID: os.Geteuid(), Size: 1}}
			a.GidMappings = []syscall.SysProcIDMap{{ContainerID: os.Getegid(), HostID: os.Getegid(), Size: 1}}
		}
	}
	dir, ok := b.cgroups[profile]
	if !ok {
		return func() {}
	}
	f, err := os.Open(dir)
	if err != nil {
		return func() {}
	}
	a.UseCgroupFD, a.CgroupFD = true, int(f.Fd())
	return func() { f.Close() }
}

// ownCgroup returns the cgroup v2 path of this process, from
// /proc/self/cgroup ("0::/path").
func ownCgroup() (string, error) {
	b, err := os.ReadFile(procCgroup)
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if p, ok := strings.CutPrefix(sc.Text(), "0::"); ok {
			return p, nil
		}
	}
	return "", errors.New("no cgroup v2 (the system uses cgroup v1)")
}

// makeCgroups makes a cgroup for each profile, under the cgroup of
// D-PBX, and returns their folders. The rule of cgroup v2 that a cgroup
// with child cgroups has no processes needs D-PBX itself in a child:
//
//	<own>/main          D-PBX
//	<own>/helpers/media a profile
//
// In the root cgroup (a container, or no service manager), the profiles
// go to /dpbx-helpers.
func makeCgroups(limits map[string]Limits) (map[string]string, error) {
	if _, err := os.Stat(filepath.Join(cgroupRoot, "cgroup.controllers")); err != nil {
		return nil, errors.New("no cgroup v2 at " + cgroupRoot)
	}
	own, err := ownCgroup()
	if err != nil {
		return nil, err
	}
	var helpers string
	if own == "/" {
		helpers = filepath.Join(cgroupRoot, "dpbx-helpers")
		if err := mkdir(helpers); err != nil {
			return nil, err
		}
	} else {
		base := filepath.Join(cgroupRoot, own)
		if filepath.Base(base) == "main" { // a restart in the same process tree
			base = filepath.Dir(base)
		}
		main := filepath.Join(base, "main")
		if err := mkdir(main); err != nil {
			return nil, err
		}
		// All the processes of the cgroup move: D-PBX, and the
		// supervisor of the service if it shares the cgroup.
		if err := moveAll(base, main); err != nil {
			return nil, err
		}
		if err := enable(base); err != nil {
			return nil, err
		}
		helpers = filepath.Join(base, "helpers")
		if err := mkdir(helpers); err != nil {
			return nil, err
		}
	}
	if err := enable(helpers); err != nil {
		return nil, err
	}
	dirs := make(map[string]string, len(limits))
	for name, l := range limits {
		dir := filepath.Join(helpers, name)
		if err := mkdir(dir); err != nil {
			return nil, err
		}
		if err := writeLimits(dir, l); err != nil {
			return nil, err
		}
		dirs[name] = dir
	}
	return dirs, nil
}

// moveAll moves this process and the other processes of a cgroup to a
// child cgroup.
func moveAll(from, to string) error {
	pids := []string{strconv.Itoa(os.Getpid())}
	if b, err := os.ReadFile(filepath.Join(from, "cgroup.procs")); err == nil {
		pids = append(pids, strings.Fields(string(b))...)
	}
	procs := filepath.Join(to, "cgroup.procs")
	for i, pid := range pids {
		if err := os.WriteFile(procs, []byte(pid), 0o644); err != nil && i == 0 {
			return fmt.Errorf("move D-PBX to %s: %w", to, err)
		}
		// Another process can have ended; that is not an error.
	}
	return nil
}

// mkdir makes a cgroup folder; an existing folder is good.
func mkdir(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// enable gives the cpu, memory and pids controllers of a cgroup to its
// children, those that the cgroup has.
func enable(dir string) error {
	have, err := os.ReadFile(filepath.Join(dir, "cgroup.controllers"))
	if err != nil {
		return err
	}
	var want []string
	for _, c := range strings.Fields(string(have)) {
		if c == "cpu" || c == "memory" || c == "pids" {
			want = append(want, "+"+c)
		}
	}
	if len(want) == 0 {
		return errors.New(dir + ": no cpu, memory or pids controller")
	}
	return os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte(strings.Join(want, " ")), 0o644)
}

// writeLimits writes the limits of a profile to its cgroup. A limit of
// a controller that the cgroup does not have is left out.
func writeLimits(dir string, l Limits) error {
	set := func(file, v string) error {
		p := filepath.Join(dir, file)
		if _, err := os.Stat(p); err != nil {
			return nil // no such controller
		}
		return os.WriteFile(p, []byte(v), 0o644)
	}
	mem, cpu, pids := "max", "max 100000", "max"
	if l.MemoryMB > 0 {
		mem = strconv.Itoa(l.MemoryMB << 20)
	}
	if l.CPUPercent > 0 {
		cpu = strconv.Itoa(l.CPUPercent*1000) + " 100000"
	}
	if l.Pids > 0 {
		pids = strconv.Itoa(l.Pids)
	}
	return errors.Join(set("memory.max", mem), set("memory.swap.max", "0"), set("cpu.max", cpu), set("pids.max", pids))
}
