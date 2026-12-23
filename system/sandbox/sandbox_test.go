package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestOff checks that Apply changes nothing before Setup and with Off.
func TestOff(t *testing.T) {
	Setup(Config{Off: true}, nil)
	cmd := exec.Command("true")
	Apply(cmd, Media)()
	if cmd.SysProcAttr != nil || cmd.Env != nil {
		t.Fatal("Apply changed the command")
	}
	if on, _, _ := Status(); on {
		t.Fatal("on")
	}
}

// TestProfiles checks that a setting changes one profile and keeps the
// defaults of the others.
func TestProfiles(t *testing.T) {
	p := Config{Profiles: map[string]Limits{ASR: {MemoryMB: 4096}}}.profiles()
	if p[ASR].MemoryMB != 4096 || p[Media] != Defaults[Media] || len(p) != len(Defaults) {
		t.Fatalf("%+v", p)
	}
}

// TestRun runs a helper in the sandbox: it has a private TMPDIR, and
// without the network it sees only the loopback interface.
func TestRun(t *testing.T) {
	Setup(Config{}, nil)
	defer Setup(Config{Off: true}, nil)
	_, cg, netns := Status()
	t.Logf("cgroups %v, network namespaces %v", cg, netns)
	cmd := exec.Command("sh", "-c", `echo "$TMPDIR"; cat /proc/net/dev; echo ---; cat /proc/self/cgroup`)
	done := Apply(cmd, Media)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	netdev, cgroup, _ := strings.Cut(string(out), "---")
	lines := strings.Split(netdev, "\n")
	tmp := lines[0]
	if !strings.Contains(tmp, "dpbx-media-") {
		t.Fatalf("TMPDIR %q", tmp)
	}
	done()
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("the temporary folder stays")
	}
	if runtime.GOOS != "linux" {
		return
	}
	if netns {
		for _, l := range lines[3:] {
			if name, _, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && name != "lo" {
				t.Errorf("the helper sees the interface %q", name)
			}
		}
	}
	if cg && !strings.Contains(cgroup, filepath.Join("helpers", Media)) {
		t.Errorf("the helper is not in the cgroup of its profile:\n%s", out)
	}
	// Script keeps the network.
	cmd = exec.Command("cat", "/proc/net/dev")
	done = Apply(cmd, Script)
	out, _ = cmd.Output()
	done()
	if netns && strings.Count(string(out), ":") < 2 && hostInterfaces() > 1 {
		t.Errorf("a script has no network:\n%s", out)
	}
}

// hostInterfaces counts the network interfaces of this process.
func hostInterfaces() int {
	b, _ := os.ReadFile("/proc/net/dev")
	return strings.Count(string(b), ":")
}

// TestWriteLimits writes the limits to a fake cgroup folder.
func TestWriteLimits(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("cgroups are Linux only")
	}
	dir := t.TempDir()
	for _, f := range []string{"memory.max", "cpu.max", "pids.max"} {
		os.WriteFile(filepath.Join(dir, f), nil, 0o644)
	}
	if err := writeLimitsFor(dir, Limits{MemoryMB: 512, CPUPercent: 150, Pids: 64}); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"memory.max": "536870912", "cpu.max": "150000 100000", "pids.max": "64"} {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != want {
			t.Errorf("%s: %q, want %q", f, b, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.swap.max")); err == nil {
		t.Error("a limit for a missing controller")
	}
}

// TestMakeCgroups makes the tree under a fake service cgroup: D-PBX
// moves to "main", and each profile gets its limits.
func TestMakeCgroups(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("cgroups are Linux only")
	}
	root := fakeCgroups(t, "/dpbx")
	// The kernel makes these files; the fake tree has them up front.
	ctl := "cpuset cpu io memory pids"
	for _, d := range []string{"", "dpbx", "dpbx/helpers"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
		os.WriteFile(filepath.Join(root, d, "cgroup.controllers"), []byte(ctl), 0o644)
	}
	for name := range Defaults {
		d := filepath.Join(root, "dpbx/helpers", name)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "memory.max"), nil, 0o644)
	}
	dirs, err := makeCgroups(Defaults)
	if err != nil {
		t.Fatal(err)
	}
	if dirs[ASR] != filepath.Join(root, "dpbx/helpers/asr") {
		t.Fatalf("%v", dirs)
	}
	for f, want := range map[string]string{
		"dpbx/main/cgroup.procs":              strconv.Itoa(os.Getpid()),
		"dpbx/cgroup.subtree_control":         "+cpu +memory +pids",
		"dpbx/helpers/cgroup.subtree_control": "+cpu +memory +pids",
		"dpbx/helpers/asr/memory.max":         "2147483648",
	} {
		if b, _ := os.ReadFile(filepath.Join(root, f)); string(b) != want {
			t.Errorf("%s: %q, want %q", f, b, want)
		}
	}
}
