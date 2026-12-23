package installer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/console"
)

// fakeEnv is the Env of the tests: two disks, one interface, three
// zones, two layouts and one optional package.
type fakeEnv struct {
	t       *testing.T
	applied []NetConfig
	keymap  Keyboard
	power   string
	runner  *fakeRunner
	target  string
}

func (f *fakeEnv) Ifaces() []console.Iface {
	return []console.Iface{{Name: "eth0", MAC: "52:54:00:12:34:56", Up: true, Addrs: []string{"10.0.2.15/24"}}}
}
func (f *fakeEnv) ApplyNetwork(c NetConfig) error { f.applied = append(f.applied, c); return nil }
func (f *fakeEnv) Keymaps() map[string][]string {
	return map[string][]string{"us": {"us"}, "de": {"de", "de-nodeadkeys"}}
}
func (f *fakeEnv) ApplyKeymap(k Keyboard) error                     { f.keymap = k; return nil }
func (f *fakeEnv) TestMirror(ctx context.Context, url string) error { return nil }
func (f *fakeEnv) Zones() []string                                  { return []string{"UTC", "America/Chicago", "Europe/Berlin"} }
func (f *fakeEnv) ZoneTime(z string) string                         { return "12:00" }
func (f *fakeEnv) Disks() []Disk {
	return []Disk{{Path: "/dev/vda", Size: 20480, Model: "QEMU disk"}, {Path: "/dev/vdb", Size: 8192}}
}
func (f *fakeEnv) FindBackups(ctx context.Context) []Backup { return nil }
func (f *fakeEnv) StageBackup(ctx context.Context, src string) (Backup, error) {
	return Backup{Source: src, Local: src}, nil
}
func (f *fakeEnv) ImportKeys(ctx context.Context, site, user string) ([]string, error) {
	return []string{"ssh-ed25519 AAAAkey " + user + "@" + site}, nil
}
func (f *fakeEnv) Optional() []Optional {
	return []Optional{{Name: "dpbx-prompts-de", Description: "German voice prompts"}}
}
func (f *fakeEnv) SSHAccess() []string { return []string{"ssh installer@10.0.2.15"} }
func (f *fakeEnv) Power(reboot bool) error {
	f.power = map[bool]string{true: "reboot", false: "poweroff"}[reboot]
	return nil
}

// Engine returns an engine with a fake runner. The device nodes of the
// plan are files of the test.
func (f *fakeEnv) Engine(p *Plan) *Engine {
	dir := f.t.TempDir()
	f.target = filepath.Join(dir, "mnt")
	f.runner = &fakeRunner{target: f.target}
	keys := filepath.Join(dir, "keys")
	os.MkdirAll(keys, 0o755)
	return &Engine{Plan: p, Run: f.runner, Target: f.target, KeysDir: keys, Work: dir,
		Base: []string{"alpine-base"}}
}

// harness runs a wizard in a session with a lock, as the terminals do.
type harness struct {
	t   *testing.T
	s   *Session
	env *fakeEnv
}

// newHarness returns a wizard with the defaults, at its first step.
func newHarness(t *testing.T, p *Plan, auto, ask bool) *harness {
	env := &fakeEnv{t: t}
	// The fake devices exist as files, so that waitFor finds them.
	w := NewWizard(p, Live{Boot: BootUEFI, Channel: "stable", Version: "1.0"}, env, auto, ask)
	s := NewSession(w)
	s.Do(func(w *Wizard) { w.Begin() })
	return &harness{t: t, s: s, env: env}
}

// screen returns the text of the screen at 80x24.
func (h *harness) screen() string {
	var out []string
	h.s.Do(func(w *Wizard) {
		c := h.s.Screen(80, 24)
		for y := range c.H {
			out = append(out, strings.TrimRight(c.Row(y), " "))
		}
	})
	return strings.Join(out, "\n")
}

// keys sends keys: a string of runes, or the names in braces, for
// example "{Enter}".
func (h *harness) keys(s string) {
	names := map[string]console.Key{"{Enter}": console.KeyEnter, "{Tab}": console.KeyTab, "{Esc}": console.KeyEsc,
		"{Down}": console.KeyDown, "{Up}": console.KeyUp, "{Right}": console.KeyRight, "{Left}": console.KeyLeft,
		"{F1}": console.KeyF1, "{BS}": console.KeyBackspace}
	for s != "" {
		var e console.Event
		if strings.HasPrefix(s, "{") {
			end := strings.Index(s, "}") + 1
			e, s = console.Event{Key: names[s[:end]]}, s[end:]
		} else {
			r := []rune(s)[0]
			e, s = console.Event{Key: console.KeyRune, Rune: r}, s[len(string(r)):]
		}
		h.s.Do(func(w *Wizard) { w.Key(e) })
		h.idle()
	}
}

// idle waits until no wait box is on the screen.
func (h *harness) idle() {
	for range 500 {
		busy := false
		h.s.Do(func(w *Wizard) { _, busy = w.overlay.(*waitBox) })
		if !busy {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatal("the wait box stays")
}

// expect waits for a text on the screen.
func (h *harness) expect(text string) {
	h.t.Helper()
	for range 1000 {
		if strings.Contains(h.screen(), text) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("no %q on the screen:\n%s", text, h.screen())
}

// makeDevs makes the partition files of a plan in a folder, and points
// the disk of the plan there.
func makeDevs(t *testing.T, p *Plan) {
	dir := t.TempDir()
	p.Disk = filepath.Join(dir, "vda")
	devs, pv := p.Devices()
	for _, d := range append(devs, pv) {
		if d != "" && strings.HasPrefix(d, dir) {
			os.WriteFile(d, nil, 0o644)
		}
	}
}

// TestWizardFlow goes through all the screens with the keyboard, as a
// user does, and checks the plan and the install.
func TestWizardFlow(t *testing.T) {
	KeymapDir = t.TempDir()
	os.MkdirAll(filepath.Join(KeymapDir, "de"), 0o755)
	os.WriteFile(filepath.Join(KeymapDir, "de", "de-nodeadkeys.bmap.gz"), []byte("map"), 0o644)
	h := newHarness(t, NewPlan(BootUEFI, "stable"), false, false)
	h.expect("Keyboard configuration")
	h.keys("de{Tab}{Right}{Enter}") // the search finds "de"; the variant is de-nodeadkeys
	h.expect("Choose the type of installation")
	h.keys("{Enter}")
	h.expect("Network configuration")
	h.keys("{Tab}{Right}{Tab}192.0.2.10/24{Tab}192.0.2.1{Tab}192.0.2.53{Enter}")
	h.expect("Proxy configuration")
	h.keys("{Enter}")
	h.expect("Alpine archive mirror configuration")
	h.keys("{Enter}")
	h.expect("Time zone")
	h.keys("berlin{Enter}")
	h.expect("Guided storage configuration")
	h.keys("{Tab}{Right}{Tab}{Right}{Tab}secret-pass{Tab}secret-pass{Enter}")
	h.expect("Storage configuration")
	if s := h.screen(); !strings.Contains(s, "/dev/dpbx/root") || !strings.Contains(s, "/boot/efi") {
		t.Errorf("the layout of LVM:\n%s", s)
	}
	// Before the install starts, the plan of the disk is set: make the
	// device files of the fake disk.
	h.s.Do(func(w *Wizard) { makeDevs(t, w.Plan); w.disk.Size = 20480 })
	h.keys("{Enter}")
	h.expect("Confirm destructive action")
	h.keys("{Enter}")
	h.expect("Profile configuration")
	h.keys("{BS}{BS}{BS}{BS}pbx1{Tab}rootpass1{Tab}rootpass1{Enter}")
	h.expect("SSH configuration")
	h.keys("{Tab}{Tab}{Right}{Tab}octocat{Enter}")
	h.expect("Confirm SSH keys")
	h.keys("{Enter}")
	h.expect("Optional packages")
	h.keys(" {Enter}")
	h.expect("Install complete!")

	h.s.Do(func(w *Wizard) {
		p := w.Plan
		if p.Keyboard != (Keyboard{"de", "de-nodeadkeys"}) || p.Hostname != "pbx1" || p.Timezone != "Europe/Berlin" ||
			!p.LVM || p.Passphrase != "secret-pass" || !CheckPassword("rootpass1", p.RootHash) ||
			len(p.SSH.Keys) != 1 || p.Packages[0] != "dpbx-prompts-de" {
			t.Errorf("plan: %+v", p)
		}
		if p.Network.Address != "192.0.2.10/24" || p.Network.Gateway != "192.0.2.1" || len(h.env.applied) != 1 {
			t.Errorf("network: %+v, applied %v", p.Network, h.env.applied)
		}
		if w.inst.err != nil {
			t.Errorf("install: %v", w.inst.err)
		}
	})
	all := strings.Join(h.env.runner.cmds, "\n")
	for _, want := range []string{"cryptsetup luksFormat", "vgcreate dpbx /dev/mapper/dpbx-crypt",
		"lvcreate -y -W y -n root -l 100%FREE dpbx", "apk add --root " + h.env.target + " --no-progress"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in the commands:\n%s", want, all)
		}
	}
	h.keys("{Enter}")
	if h.env.power != "reboot" {
		t.Errorf("Reboot Now: %q", h.env.power)
	}
}

// TestWizardAutoinstall installs a plan of a cloud-init file with no
// question, and one with a question and an interactive step.
func TestWizardAutoinstall(t *testing.T) {
	p := NewPlan(BootUEFI, "stable")
	p.RootHash, _ = HashPassword("x")
	makeDevs(t, p)
	h := newHarness(t, p, true, false)
	h.expect("Install complete!")

	p = NewPlan(BootUEFI, "stable")
	p.RootHash, _ = HashPassword("x")
	p.Interactive = []string{"identity"}
	makeDevs(t, p)
	h = newHarness(t, p, true, true)
	h.expect("Confirm autoinstall")
	h.keys("{Enter}")
	h.expect("Profile configuration")
	// An empty password keeps the hash of the file.
	h.keys("{Enter}")
	h.expect("Install complete!")
}

// TestWizardHelp opens the help menu and the SSH help.
func TestWizardHelp(t *testing.T) {
	h := newHarness(t, NewPlan(BootUEFI, "stable"), false, false)
	h.keys("{F1}")
	h.expect("About this installer")
	h.keys("{Down}{Down}{Enter}")
	h.expect("ssh installer@10.0.2.15")
	h.keys("{Enter}")
	h.expect("Keyboard configuration")
}

// TestSessionTerminals attaches two terminals through pipes: a key of
// one moves the screen of both.
func TestSessionTerminals(t *testing.T) {
	h := newHarness(t, NewPlan(BootUEFI, "stable"), false, false)
	var conns []net2
	for range 2 {
		a, b := pipe()
		go h.s.Handle(a)
		WriteFrame(b, frameSize, SizeFrame(100, 30))
		conns = append(conns, net2{b})
	}
	var mu sync.Mutex
	seen := make([]string, 2)
	for i, c := range conns {
		go func() {
			for {
				typ, data, err := ReadFrame(c)
				if err != nil {
					return
				}
				if typ == frameScreen {
					mu.Lock()
					seen[i] = string(data)
					mu.Unlock()
				}
			}
		}()
	}
	WriteFrame(conns[0], frameKeys, []byte("\r")) // Done on the keyboard page
	for range 1000 {
		mu.Lock()
		ok := strings.Contains(seen[0], "Choose the type") && strings.Contains(seen[1], "Choose the type") &&
			strings.Contains(seen[1], "2 terminals")
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the terminals did not show the next page:\n%q", seen[1])
}

// BenchmarkScreen measures one draw of the storage layout page for one
// terminal at 80 x 24, the work of the session for each key.
func BenchmarkScreen(b *testing.B) {
	p := NewPlan(BootUEFI, "stable")
	w := NewWizard(p, Live{Boot: BootUEFI}, &fakeEnv{}, false, false)
	s := NewSession(w)
	s.Do(func(w *Wizard) { w.Begin(); w.disk = Disk{Size: 20480}; w.cur = 8; w.show() })
	var out bytesBuffer
	for b.Loop() {
		s.Do(func(w *Wizard) {
			out = out[:0]
			s.Screen(80, 24).Render(&out)
		})
	}
}

// TestCleanLine checks the cleanup of the log lines.
func TestCleanLine(t *testing.T) {
	for in, want := range map[string]string{"a\tb": "a    b", "10%\r50%": "50%", "x\x1b[0my": "x[0my", "ok\r": "ok"} {
		if got := cleanLine(in); got != want {
			t.Errorf("cleanLine(%q) = %q", in, got)
		}
	}
}
