package addon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fake records the commands and answers them.
type fake struct {
	calls   []string
	running bool
	refuse  string // the check fails when the file has this text
}

// run is the Runner of the tests.
func (f *fake) run(_ context.Context, name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "rc-service" && args[1] == "status":
		if f.running {
			return " * status: started\n", nil
		}
		return " * status: stopped\n", errors.New("exit status 3")
	case name == "rc-update":
		return "  dmodem-bbs | default\n  sshd | default\n", nil
	case strings.HasSuffix(name, "prog"):
		b, _ := os.ReadFile(args[1])
		if f.refuse != "" && strings.Contains(string(b), f.refuse) {
			return "error: line 3: bad value\n", errors.New("exit status 1")
		}
		return "ok\n", nil
	}
	return "", nil
}

// testAddon returns an add-on with files in a temporary folder.
func testAddon(t *testing.T) (*Addon, *fake, *Manager) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "prog")
	os.WriteFile(prog, nil, 0o755)
	conf := filepath.Join(dir, "x.conf")
	os.WriteFile(conf, []byte("; comment\n[general]\nname = Old\n;location = here\n"), 0o640)
	a := &Addon{
		Name: "x", Title: "X", Program: prog, Service: "dmodem-bbs", Apply: "reload",
		Files:     []File{{Name: "settings", Path: conf, Mode: 0o640, Check: true}},
		CheckArgs: func(p string) []string { return []string{"-config", p, "check"} },
		Fields: []Field{
			{Section: "general", Key: "name", Label: "Name", Kind: Text},
			{Section: "general", Key: "location", Label: "Location", Kind: Text},
			{Section: "general", Key: "open", Label: "Open", Kind: Bool, Default: "no"},
		},
	}
	f := &fake{}
	return a, f, New([]*Addon{a, {Name: "gone", Program: filepath.Join(dir, "none")}}, f.run)
}

// TestSetValues changes two fields, checks the file and reloads the
// running service.
func TestSetValues(t *testing.T) {
	a, f, m := testAddon(t)
	if got := m.Installed(); len(got) != 1 || got[0] != a {
		t.Fatalf("installed %v", got)
	}
	v, _ := m.Values(a)
	if v["general.name"] != "Old" || v["general.open"] != "no" {
		t.Fatalf("values %v", v)
	}
	f.running = true
	if _, err := m.SetValues(context.Background(), a, map[string]string{"general.name": "New", "general.location": "Paris", "general.open": "no"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(a.Files[0].Path)
	if string(b) != "; comment\n[general]\nname = New\nlocation = Paris\n" {
		t.Errorf("file %q", b)
	}
	if st, _ := os.Stat(a.Files[0].Path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode())
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, "prog -config ") || !strings.Contains(joined, "rc-service dmodem-bbs reload") {
		t.Errorf("calls %v", f.calls)
	}
}

// TestRefused keeps the old file when the check fails, and refuses a
// bad value before the check.
func TestRefused(t *testing.T) {
	a, f, m := testAddon(t)
	f.refuse = "Broken"
	_, err := m.SetValues(context.Background(), a, map[string]string{"general.name": "Broken"})
	if !errors.Is(err, ErrCheck) || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(a.Files[0].Path); !strings.Contains(string(b), "name = Old") {
		t.Errorf("the old file changed: %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(a.Files[0].Path), ".*")); len(left) != 0 {
		t.Errorf("temporary files stay: %v", left)
	}
	if _, err := m.SetValues(context.Background(), a, map[string]string{"general.open": "maybe"}); err == nil {
		t.Error("a bad yes/no value was taken")
	}
	if _, err := m.SetValues(context.Background(), a, map[string]string{"general.name": "a\nb"}); err == nil {
		t.Error("a line end was taken")
	}
}

// TestService checks the commands of the actions and the status.
func TestService(t *testing.T) {
	a, f, m := testAddon(t)
	if st := m.Status(context.Background(), a); st.Running || !st.Boot {
		t.Errorf("status %+v", st)
	}
	for _, act := range []string{"start", "enable", "reload"} {
		if _, err := m.Service(context.Background(), a, act); err != nil {
			t.Fatal(act, err)
		}
	}
	want := "rc-service dmodem-bbs start|rc-update add dmodem-bbs default|rc-service dmodem-bbs reload"
	if got := strings.Join(f.calls[len(f.calls)-3:], "|"); got != want {
		t.Errorf("calls %q", got)
	}
	if _, err := m.Service(context.Background(), a, "rm"); err == nil {
		t.Error("an unknown action ran")
	}
	if _, err := m.Service(context.Background(), Login, "reload"); err == nil {
		t.Error("dmodem-login has no reload")
	}
}
