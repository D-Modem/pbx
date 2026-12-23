package updates

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// listOut is the output of "apk list -u" with a warning line.
const listOut = `WARNING: opening /var/cache/apk: No such file or directory
musl-1.2.5-r9 x86_64 {musl} (MIT) [upgradable from: musl-1.2.5-r8]
dpbx-1.4.0-r0 x86_64 {dpbx} (AGPL-3.0-only) [upgradable from: dpbx-1.3.2-r1]
linux-lts-6.12.13-r0 x86_64 {linux-lts} (GPL-2.0-only) [upgradable from: linux-lts-6.12.11-r0]
py3-foo-bar-2.0_rc1-r3 noarch {py3-foo-bar} (MIT)
`

// TestParseAPK reads the packages and their versions.
func TestParseAPK(t *testing.T) {
	p := parseAPK(listOut)
	want := []Package{
		{"musl", "1.2.5-r8", "1.2.5-r9"},
		{"dpbx", "1.3.2-r1", "1.4.0-r0"},
		{"linux-lts", "6.12.11-r0", "6.12.13-r0"},
		{"py3-foo-bar", "", "2.0_rc1-r3"},
	}
	if len(p) != len(want) {
		t.Fatalf("%+v", p)
	}
	for i := range want {
		if p[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, p[i], want[i])
		}
	}
}

// fakeAPK is a Runner that answers as apk, with the updates gone after
// an upgrade.
type fakeAPK struct {
	mu       sync.Mutex
	calls    []string
	upgraded bool
	fail     string // the subcommand that fails
	block    chan struct{}
}

func (f *fakeAPK) run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.mu.Unlock()
	if args[0] == f.fail {
		return "ERROR: unable to select packages\n", errors.New("exit status 1")
	}
	switch args[0] {
	case "list":
		if f.upgraded {
			return "", nil
		}
		return listOut, nil
	case "upgrade":
		if f.block != nil {
			<-f.block
		}
		f.upgraded = true
		return "(1/3) Upgrading musl\nOK: 120 MiB in 80 packages\n", nil
	}
	return "", nil
}

// TestCheckInstall checks, installs, and reads the state from the file.
func TestCheckInstall(t *testing.T) {
	state := filepath.Join(t.TempDir(), "updates.json")
	f := &fakeAPK{}
	c := New(Config{State: state}, apk(t), f.run, nil)
	if err := c.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := ReadState(state); len(st.Packages) != 4 || st.Checked.IsZero() {
		t.Fatalf("state file %+v", st)
	}
	if err := c.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	st := c.State()
	if len(st.Packages) != 0 || !st.Reboot || st.Installed.IsZero() || !strings.Contains(st.Output, "Upgrading musl") {
		t.Fatalf("after install %+v", st)
	}
	if got := strings.Join(f.calls, ";"); got != "apk update --quiet;apk list -u;apk upgrade --no-interactive;apk update --quiet;apk list -u" {
		t.Fatalf("calls %s", got)
	}
}

// TestErrors checks a failed check, a failed install, and a second
// install while one runs.
func TestErrors(t *testing.T) {
	f := &fakeAPK{fail: "update"}
	c := New(Config{State: filepath.Join(t.TempDir(), "u.json")}, apk(t), f.run, nil)
	if err := c.Check(t.Context()); err == nil || !strings.Contains(c.State().Err, "unable to select") {
		t.Fatalf("check: %v %+v", err, c.State())
	}
	f.fail = "upgrade"
	if err := c.Install(t.Context()); err == nil || c.State().Running {
		t.Fatalf("install: %v", err)
	}
	f.fail, f.block = "", make(chan struct{})
	done := make(chan error)
	go func() { done <- c.Install(t.Context()) }()
	for !c.State().Running {
	}
	if err := c.Install(t.Context()); err != ErrRunning {
		t.Fatalf("second install: %v", err)
	}
	close(f.block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// apk returns the apk manager.
func apk(t *testing.T) Manager {
	m, ok := Lookup("apk")
	if !ok {
		t.Fatal("no apk")
	}
	return m
}

// TestParsers reads the outputs of the other managers.
func TestParsers(t *testing.T) {
	cases := []struct {
		mgr, out string
		want     []Package
	}{
		{"apt", "WARNING: apt does not have a stable CLI interface.\nListing... Done\nlibc6/noble-updates 2.39-0ubuntu8.4 amd64 [upgradable from: 2.39-0ubuntu8.3]\nlinux-image-generic/noble-updates,noble-security 6.8.0-51.52 amd64 [upgradable from: 6.8.0-50.51]\n",
			[]Package{{"libc6", "2.39-0ubuntu8.3", "2.39-0ubuntu8.4"}, {"linux-image-generic", "6.8.0-50.51", "6.8.0-51.52"}}},
		{"dnf", "\nkernel-core.x86_64          6.12.5-200.fc41      updates\nvim-minimal.x86_64   2:9.1.919-1.fc41   updates\nObsoleting Packages\nfoo.noarch  1-1  updates\n",
			[]Package{{"kernel-core", "", "6.12.5-200.fc41"}, {"vim-minimal", "", "2:9.1.919-1.fc41"}}},
		{"zypper", "S | Repository | Name  | Current Version | Available Version | Arch\n--+------------+-------+-----------------+-------------------+-------\nv | repo-oss   | glibc | 2.40-1.1        | 2.40-2.1          | x86_64\n",
			[]Package{{"glibc", "2.40-1.1", "2.40-2.1"}}},
		{"pacman", "linux 6.12.4.arch1-1 -> 6.12.5.arch1-1\nsqlite 3.47.1-1 -> 3.47.2-1\n",
			[]Package{{"linux", "6.12.4.arch1-1", "6.12.5.arch1-1"}, {"sqlite", "3.47.1-1", "3.47.2-1"}}},
	}
	for _, c := range cases {
		m, ok := Lookup(c.mgr)
		if !ok {
			t.Fatal(c.mgr)
		}
		got := m.Parse(c.out)
		if len(got) != len(c.want) {
			t.Fatalf("%s: %+v", c.mgr, got)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s %d: %+v, want %+v", c.mgr, i, got[i], c.want[i])
			}
		}
		if !m.Reboot.MatchString(got[0].Name) {
			t.Errorf("%s: %s needs no restart", c.mgr, got[0].Name)
		}
	}
}

// TestListOK checks that the exit status 100 of dnf is a list.
func TestListOK(t *testing.T) {
	m, _ := Lookup("dnf")
	err := exec.Command("sh", "-c", "exit 100").Run()
	if !m.ListOK(err) || m.ListOK(errors.New("x")) {
		t.Fatal("exit 100")
	}
}

// BenchmarkParseAPK measures the parse of 200 updates.
func BenchmarkParseAPK(b *testing.B) {
	out := strings.Repeat(listOut, 50)
	for b.Loop() {
		parseAPK(out)
	}
}
