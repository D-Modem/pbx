package console

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/system/updates"
)

// fakeSys is a System that records the actions.
type fakeSys struct {
	ssh      bool
	restarts int
	reboot   bool
	off      bool
	net      NetConfig
	set      []NetConfig
	fail     error
}

func (f *fakeSys) Hostname() string      { return "pbx1" }
func (f *fakeSys) Model() string         { return "Dell Inc. PowerEdge R250" }
func (f *fakeSys) FQDN() string          { return "pbx1.example.com" }
func (f *fakeSys) AssetTag() string      { return "SVC-0042" }
func (f *fakeSys) Uptime() time.Duration { return 26*time.Hour + 5*time.Minute }
func (f *fakeSys) Ifaces() []Iface {
	return []Iface{{Name: "eth0", Up: true, MAC: "02:00:00:00:00:01", Addrs: []string{"192.0.2.10/24"}}}
}
func (f *fakeSys) Running() bool                { return true }
func (f *fakeSys) Restart() error               { f.restarts++; return f.fail }
func (f *fakeSys) SSH() bool                    { return f.ssh }
func (f *fakeSys) SetSSH(on bool) error         { f.ssh = on; return nil }
func (f *fakeSys) Logs(n int) []string          { return []string{"line 1", "line 2"} }
func (f *fakeSys) Network(string) NetConfig     { return f.net }
func (f *fakeSys) SetNetwork(c NetConfig) error { f.set = append(f.set, c); return nil }
func (f *fakeSys) Reboot() error                { f.reboot = true; return nil }
func (f *fakeSys) PowerOff() error              { f.off = true; return nil }

// fakeStats gives one fixed sample.
type fakeStats struct{}

func (fakeStats) Sample() Sample {
	return Sample{CPU: 0.5, Load: [3]float64{0.5, 0.4, 0.3}, CPUs: 4, MemTotal: 4e9, MemAvail: 1e9,
		Disks: []Disk{{Mount: "/", Total: 30e9, Free: 12e9}},
		Temps: []Temp{{Name: "coretemp Package id 0", C: 47}, {Name: "acpitz", C: 85}},
		Net:   []NetRate{{Iface: "eth0", Rx: 1.2e6, Tx: 30e3, RxAll: 5e9, TxAll: 2e9}}}
}

// screen returns all rows of the current view as one text.
func screen(a *App) string {
	c := a.Draw()
	var rows []string
	for y := 0; y < c.H; y++ {
		rows = append(rows, c.Row(y))
	}
	return strings.Join(rows, "\n")
}

// typeKeys gives keys to the console as a terminal would send them.
func typeKeys(a *App, s string) {
	for _, e := range Decode([]byte(s)) {
		a.Key(e)
	}
}

// newTest returns a console with the password "secret" and a fake system.
func newTest(t *testing.T) (*App, *fakeSys) {
	h, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	sys := &fakeSys{net: NetConfig{Iface: "eth0", DHCP: true}}
	a := New(Config{Version: "v1.0.0", WebPort: "8080", PasswordHash: string(h)}, sys, fakeStats{})
	a.Resize(100, 30)
	a.ifaces = sys.Ifaces()
	a.sample = fakeStats{}.Sample()
	a.fqdn = sys.FQDN()
	return a, sys
}

// TestHome checks the status screen: version, host, web address and
// the key help.
func TestHome(t *testing.T) {
	a, _ := newTest(t)
	a.status = ParseMetrics(strings.NewReader("dpbx_active_calls 3\ndpbx_active_trunk_calls{trunk=\"t\"} 2\ndpbx_registrations 7\n"), "")
	s := screen(a)
	for _, want := range []string{"D-PBX v1.0.0", "SVC-0042", "pbx1.example.com", "Dell Inc. PowerEdge R250, 4 CPUs, 4.0 GB memory", "Up 1 day, 2 hours, 5 minutes",
		"3 calls, 2 on trunks, 7 phones registered", "http://192.0.2.10:8080/", "<F2> Customize System/View Logs"} {
		if !strings.Contains(s, want) {
			t.Errorf("home has no %q:\n%s", want, s)
		}
	}
}

// TestLogin checks that F2 asks for the password, refuses a wrong one
// and opens the menu with the right one.
func TestLogin(t *testing.T) {
	a, _ := newTest(t)
	typeKeys(a, "\x1bOQ")
	if !strings.Contains(screen(a), "Authentication Required") {
		t.Fatal("F2 shows no log-in")
	}
	typeKeys(a, "wrong\r")
	if !strings.Contains(screen(a), "The log-in is not correct.") {
		t.Fatal("a wrong password is accepted")
	}
	typeKeys(a, "secret\r")
	if !strings.Contains(screen(a), "System Customization") {
		t.Fatal("the right password opens no menu")
	}
	typeKeys(a, "\x1b")
	if _, ok := a.view.(home); !ok {
		t.Fatal("Esc does not log out")
	}
}

// TestMenuActions checks restart, SSH and the logs, with the result
// boxes.
func TestMenuActions(t *testing.T) {
	a, sys := newTest(t)
	typeKeys(a, "\x1b[[Bsecret\r")
	typeKeys(a, "\x1b[B\x1b[B\x1b[B\r") // Restart D-PBX
	if !strings.Contains(screen(a), "Restart now?") {
		t.Fatal("no confirm box")
	}
	typeKeys(a, "n")
	if sys.restarts != 0 {
		t.Fatal("N restarts")
	}
	typeKeys(a, "\ry")
	if sys.restarts != 1 || !strings.Contains(screen(a), "D-PBX restarted.") {
		t.Fatalf("restarts %d:\n%s", sys.restarts, screen(a))
	}
	typeKeys(a, "\r\x1b[B\r") // SSH
	if !sys.ssh || !strings.Contains(screen(a), "SSH is on.") {
		t.Fatal("SSH is not on")
	}
	typeKeys(a, "\r\x1b[B\r") // logs
	if !strings.Contains(screen(a), "line 2") {
		t.Fatal("no logs")
	}
	typeKeys(a, "q")
	sys.fail = errors.New("rc-service: failed")
	typeKeys(a, "\x1b[A\x1b[A\ry")
	if !strings.Contains(screen(a), "rc-service: failed") {
		t.Fatalf("no error box:\n%s", screen(a))
	}
}

// TestNetwork checks the network form: a bad address, then a static
// setting.
func TestNetwork(t *testing.T) {
	a, sys := newTest(t)
	typeKeys(a, "\x1bOQsecret\r\r")
	if !strings.Contains(screen(a), "IPv4 configuration") {
		t.Fatal("no network form")
	}
	typeKeys(a, " \x1b[B10.0.0.5\r")
	if !strings.Contains(screen(a), "IPv4 with a prefix") {
		t.Fatalf("a bad address is accepted:\n%s", screen(a))
	}
	typeKeys(a, "/24\x1b[B192.0.2.1\x1b[B10.0.0.1, 9.9.9.9\r")
	if !strings.Contains(screen(a), "the gateway must be an address in 10.0.0.0/24") {
		t.Fatalf("a gateway outside the network is accepted:\n%s", screen(a))
	}
	typeKeys(a, "\x1b[A"+strings.Repeat("\x7f", 9)+"10.0.0.1\ry")
	want := NetConfig{Iface: "eth0", Address: "10.0.0.5/24", Gateway: "10.0.0.1", DNS: []string{"10.0.0.1", "9.9.9.9"}}
	if len(sys.set) != 1 || sys.set[0].Address != want.Address || sys.set[0].Gateway != want.Gateway ||
		strings.Join(sys.set[0].DNS, ",") != "10.0.0.1,9.9.9.9" || sys.set[0].DHCP {
		t.Fatalf("set %+v, want %+v", sys.set, want)
	}
}

// TestPower checks that F12 then F11 restarts after Y.
func TestPower(t *testing.T) {
	a, sys := newTest(t)
	typeKeys(a, "\x1b[24~secret\r\x1b[23~y")
	if !sys.reboot || sys.off {
		t.Fatalf("reboot %v off %v", sys.reboot, sys.off)
	}
}

// TestDecode checks the key sequences of the Linux console and xterm.
func TestDecode(t *testing.T) {
	got := Decode([]byte("\x1b[[B\x1bOQ\x1b[24~\x1b[Aa\r\x7f\x1b[99~\x1b"))
	want := []Key{KeyF2, KeyF2, KeyF12, KeyUp, KeyRune, KeyEnter, KeyBackspace, KeyEsc}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].Key != want[i] {
			t.Errorf("%d: %v, want %v", i, got[i].Key, want[i])
		}
	}
}

// TestStanza checks the edit of an ifupdown file.
func TestStanza(t *testing.T) {
	file := "auto lo\niface lo inet loopback\n\nauto eth0\niface eth0 inet dhcp\n\thostname pbx\n\niface eth0 inet6 auto\n"
	got := SetStanza(file, NetConfig{Iface: "eth0", Address: "192.0.2.10/24", Gateway: "192.0.2.1"})
	want := "auto lo\niface lo inet loopback\n\nauto eth0\niface eth0 inet6 auto\n\niface eth0 inet static\n\taddress 192.0.2.10/24\n\tgateway 192.0.2.1\n"
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	c := ReadStanza(got, "eth0")
	if c.DHCP || c.Address != "192.0.2.10/24" || c.Gateway != "192.0.2.1" {
		t.Fatalf("read %+v", c)
	}
	if c := ReadStanza("iface eth1 inet static\n address 10.0.0.2\n netmask 255.255.255.0\n", "eth1"); c.Address != "10.0.0.2/24" {
		t.Fatalf("netmask: %+v", c)
	}
	if got := SetStanza("", NetConfig{Iface: "eth0", DHCP: true}); got != "auto eth0\niface eth0 inet dhcp\n" {
		t.Fatalf("empty file: %q", got)
	}
}

// TestParseMetrics checks the cluster role of this node.
func TestParseMetrics(t *testing.T) {
	s := ParseMetrics(strings.NewReader(`# HELP x
dpbx_cluster_node_active{node="a"} 0
dpbx_cluster_node_active{node="b"} 1
dpbx_start_time_seconds 1700000000
`), "a")
	if !s.OK || !s.Cluster || s.Active || s.Started.Unix() != 1700000000 {
		t.Fatalf("%+v", s)
	}
}

// TestRender checks that the render writes each style change once.
func TestRender(t *testing.T) {
	c := NewCanvas(10, 2)
	c.Text(0, 0, "ab", stTopB)
	var b bytes.Buffer
	if err := c.Render(&b); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(b.String(), "\x1b[1;37;45m"); n != 1 {
		t.Fatalf("%d style changes for the bold text: %q", n, b.String())
	}
}

// BenchmarkRender measures one full draw and render of the status
// screen at 80 x 25, the work of each refresh.
func BenchmarkRender(b *testing.B) {
	a := New(Config{Version: "v1", WebPort: "8080"}, &fakeSys{}, fakeStats{})
	a.Resize(80, 25)
	a.ifaces = (&fakeSys{}).Ifaces()
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		a.Draw().Render(&buf)
	}
}

// TestMonitor checks that F3 opens the monitor with no log-in, with the
// graphs and the values, and that a hot sensor shows as a warning.
func TestMonitor(t *testing.T) {
	a, _ := newTest(t)
	for range 10 {
		a.refresh(context.Background())
	}
	typeKeys(a, "\x1bOR")
	s := screen(a)
	for _, want := range []string{"System Monitor", "CPU  50%   Load 0.50 0.40 0.30", "Memory  3.0 GB of 4.0 GB used",
		"Disk /  12.0 GB free of 30.0 GB", "acpitz", "85.0 °C", "eth0   rx 1.2 MB/s  tx 30.0 kB/s", "█"} {
		if !strings.Contains(s, want) {
			t.Errorf("monitor has no %q:\n%s", want, s)
		}
	}
	typeKeys(a, "\x1b")
	if _, ok := a.view.(home); !ok {
		t.Fatal("Esc does not go back")
	}
}

// TestShell checks that the shell item runs the shell, and that the
// menu shows its error.
func TestShell(t *testing.T) {
	a, _ := newTest(t)
	runs := 0
	a.cfg.Shell = func() error { runs++; return nil }
	typeKeys(a, "\x1bOQsecret\r\x1b[A\r")
	if runs != 1 {
		t.Fatalf("shell runs %d", runs)
	}
	a.cfg.Shell = func() error { return errors.New("no shell") }
	typeKeys(a, "\r")
	if !strings.Contains(screen(a), "no shell") {
		t.Fatal("no error box")
	}
}

// TestGraph checks the steps of a graph of two rows.
func TestGraph(t *testing.T) {
	c := NewCanvas(4, 2)
	c.Graph(0, 0, 4, 2, []float64{0, 1, 2, 4}, 4, stGraph)
	if c.Row(0) != "   █" || c.Row(1) != " ▄██" {
		t.Fatalf("%q %q", c.Row(0), c.Row(1))
	}
}

// TestProc reads a fake /proc and /sys.
func TestProc(t *testing.T) {
	root := t.TempDir()
	put := func(p, text string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(text), 0o644)
	}
	put("proc/stat", "cpu  100 0 100 800 0 0 0 0\ncpu0 50 0 50 400 0\ncpu1 50 0 50 400 0\n")
	put("proc/loadavg", "0.25 0.50 0.75 1/100 42\n")
	put("proc/meminfo", "MemTotal: 1000 kB\nMemAvailable: 250 kB\n")
	put("proc/net/dev", "Inter-|\n face |\n    lo: 1 0 0 0 0 0 0 0 1 0\n  eth0: 1000 0 0 0 0 0 0 0 500 0\n")
	put("sys/class/thermal/thermal_zone0/temp", "45000\n")
	put("sys/class/thermal/thermal_zone0/type", "x86_pkg_temp\n")
	put("sys/class/hwmon/hwmon0/name", "nvme\n")
	put("sys/class/hwmon/hwmon0/temp1_input", "38500\n")
	put("sys/class/hwmon/hwmon0/temp1_label", "Composite\n")
	p := &Proc{Root: root, Mounts: []string{"/"}}
	p.Sample()
	put("proc/stat", "cpu  200 0 200 900 0 0 0 0\ncpu0 1\ncpu1 1\n")
	s := p.Sample()
	if math.Abs(s.CPU-2.0/3) > 1e-9 || s.CPUs != 2 || s.Load[2] != 0.75 || s.MemTotal != 1024000 || s.MemAvail != 256000 {
		t.Fatalf("%+v", s)
	}
	if len(s.Temps) != 2 || s.Temps[0].C != 45 || s.Temps[1].Name != "nvme Composite" || s.Temps[1].C != 38.5 {
		t.Fatalf("temps %+v", s.Temps)
	}
	if len(s.Net) != 1 || s.Net[0].Iface != "eth0" || s.Net[0].RxAll != 1000 || s.Net[0].TxAll != 500 {
		t.Fatalf("net %+v", s.Net)
	}
	if len(s.Disks) != 1 || s.Disks[0].Total == 0 {
		t.Fatalf("disks %+v", s.Disks)
	}
}

// BenchmarkProc measures one sample of a real /proc and /sys.
func BenchmarkProc(b *testing.B) {
	p := &Proc{}
	b.ReportAllocs()
	for b.Loop() {
		p.Sample()
	}
}

// TestFit checks that a full history fills each column with the mean of
// its samples, and that a short history fills only the right columns.
func TestFit(t *testing.T) {
	got := fit([]float64{1, 3, 5, 7, 9, 11}, 6, 3, mean)
	if len(got) != 3 || got[0] != 2 || got[1] != 6 || got[2] != 10 {
		t.Fatalf("full: %v", got)
	}
	if got := fit([]float64{4, 8}, 6, 3, highest); len(got) != 1 || got[0] != 8 {
		t.Fatalf("short: %v", got)
	}
}

// TestDirectoryLogin checks the user field of the log-in box: a
// directory user, the administrator with the web password, and a
// directory user with the web password.
func TestDirectoryLogin(t *testing.T) {
	a, _ := newTest(t)
	a.cfg.AdminUser = "admin"
	a.cfg.Login = func(user, pw string) bool { return user == "ann" && pw == "annpw" }
	typeKeys(a, "\x1bOQ")
	if !strings.Contains(screen(a), "User:") {
		t.Fatal("no user field")
	}
	typeKeys(a, "ann\rsecret\r")
	if _, ok := a.view.(*menu); ok {
		t.Fatal("a directory user logs in with the web password")
	}
	typeKeys(a, "annpw\r")
	if _, ok := a.view.(*menu); !ok {
		t.Fatalf("ann cannot log in:\n%s", screen(a))
	}
	typeKeys(a, "\x1b\x1bOQadmin\tsecret\r")
	if _, ok := a.view.(*menu); !ok {
		t.Fatal("admin cannot log in")
	}
}

// fakeDir is a DirectorySetting in memory.
type fakeDir struct {
	c     ldapdir.Config
	on    bool
	saves int
}

func (d *fakeDir) Load() (ldapdir.Config, bool, error) { return d.c, d.on, nil }
func (d *fakeDir) Test(_ context.Context, c ldapdir.Config) (string, error) {
	if c.URL == "ldap://bad" {
		return "", errors.New("connection refused")
	}
	return "The connection is good. 3 users.", nil
}
func (d *fakeDir) Save(c ldapdir.Config, on bool) error {
	d.c, d.on = c, on
	d.saves++
	return nil
}

// TestDirectoryForm edits the directory setting, tests it, saves it and
// checks the restart.
func TestDirectoryForm(t *testing.T) {
	a, sys := newTest(t)
	dir := &fakeDir{c: ldapdir.Config{URL: "ldap://bad", BaseDN: "dc=example,dc=com", BindDN: "cn=pbx", BindPassword: "pw", Refresh: 5}}
	a.cfg.Directory = dir
	typeKeys(a, "\x1bOQsecret\r\x1b[B\r")
	s := screen(a)
	if !strings.Contains(s, "Configure Directory (LDAP)") || !strings.Contains(s, "ldap://bad") || strings.Contains(s, "pw ") {
		t.Fatalf("form:\n%s", s)
	}
	if !strings.Contains(s, "**") {
		t.Fatal("the password is not masked")
	}
	typeKeys(a, "\x1bOS") // F4
	if !strings.Contains(screen(a), "connection refused") {
		t.Fatalf("no test error:\n%s", screen(a))
	}
	// Fix the URL: down to the URL field, erase "bad", type "dc1".
	typeKeys(a, "\r\x1b[B\x7f\x7f\x7fdc1\x1bOS")
	if !strings.Contains(screen(a), "3 users") {
		t.Fatalf("no test result:\n%s", screen(a))
	}
	// Turn the directory on; then the digits must be a number.
	typeKeys(a, "\r\x1b[A \x1b[A\x1b[A\x1b[Ax\r") // Use a directory, then Extension digits
	if !strings.Contains(screen(a), "extension digits") {
		t.Fatalf("no error:\n%s", screen(a))
	}
	typeKeys(a, "\x7f")
	typeKeys(a, "\ry")
	if dir.saves != 1 || !dir.on || dir.c.URL != "ldap://dc1" || dir.c.Refresh != 5 || sys.restarts != 1 {
		t.Fatalf("save %d %+v, restarts %d:\n%s", dir.saves, dir, sys.restarts, screen(a))
	}
	if !strings.Contains(screen(a), "The directory setting is saved.") {
		t.Fatal("no done box")
	}
}

// TestSetupCode checks that the status screen shows the setup code
// while the setup wizard waits.
func TestSetupCode(t *testing.T) {
	a, _ := newTest(t)
	code := "ABCD-EF23"
	a.cfg.SetupCode = func() string { return code }
	if !strings.Contains(screen(a), "with the setup code ABCD-EF23") {
		t.Fatalf("no code:\n%s", screen(a))
	}
	code = ""
	if !strings.Contains(screen(a), "Manage this system") {
		t.Fatal("the code stays")
	}
}

// fakeUpdates is an Updater with one update until an install.
type fakeUpdates struct{ st updates.State }

func (f *fakeUpdates) State() updates.State { return f.st }
func (f *fakeUpdates) Check(context.Context) error {
	f.st.Checked = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	if f.st.Installed.IsZero() {
		f.st.Packages = []updates.Package{{Name: "linux-lts", Installed: "6.12.11-r0", Available: "6.12.13-r0"}}
	}
	return nil
}
func (f *fakeUpdates) Install(context.Context) error {
	f.st.Installed, f.st.Packages, f.st.Reboot = time.Now(), nil, true
	return nil
}

// TestUpdates checks, installs and shows the restart note.
func TestUpdates(t *testing.T) {
	a, _ := newTest(t)
	a.cfg.Updates = &fakeUpdates{}
	typeKeys(a, "\x1bOQsecret\r\x1b[A\x1b[A") // System Updates
	if !strings.Contains(screen(a), "Never checked.") {
		t.Fatalf("info:\n%s", screen(a))
	}
	typeKeys(a, "\r")
	if !strings.Contains(screen(a), "1 updates are available") {
		t.Fatalf("check:\n%s", screen(a))
	}
	typeKeys(a, "\r")
	if !strings.Contains(screen(a), "linux-lts 6.12.13-r0") {
		t.Fatalf("list:\n%s", screen(a))
	}
	typeKeys(a, "\ry")
	if s := screen(a); !strings.Contains(s, "The updates are installed.") || !strings.Contains(s, "Restart the machine") {
		t.Fatalf("install:\n%s", s)
	}
}

// TestHostsFQDN finds the canonical name in a hosts file.
func TestHostsFQDN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts")
	os.WriteFile(path, []byte("127.0.0.1 localhost\n# 10.0.0.9 pbx1.old.example pbx1\n10.0.0.5\tpbx1.example.com pbx1 # the PBX\n10.0.0.6 pbx2\n"), 0o644)
	if got := hostsFQDN(path, "pbx1"); got != "pbx1.example.com" {
		t.Errorf("pbx1: %q", got)
	}
	if got := hostsFQDN(path, "pbx2"); got != "" {
		t.Errorf("pbx2: %q", got)
	}
}

// TestAssetTag sets the asset tag from the menu. The new tag replaces the
// tag of the firmware on the status screen, and D-PBX does not restart.
func TestAssetTag(t *testing.T) {
	a, sys := newTest(t)
	var saved []string
	a.cfg.SaveAssetTag = func(tag string) error { saved = append(saved, tag); return nil }
	typeKeys(a, "\x1bOQsecret\r\x1b[B\x1b[B\r")
	if s := screen(a); !strings.Contains(s, "Configure Asset Tag") {
		t.Fatalf("form:\n%s", s)
	}
	typeKeys(a, "  Rack 4, U12  \r")
	if len(saved) != 1 || saved[0] != "Rack 4, U12" || a.cfg.AssetTag != "Rack 4, U12" || sys.restarts != 0 {
		t.Fatalf("saved %q, tag %q, restarts %d:\n%s", saved, a.cfg.AssetTag, sys.restarts, screen(a))
	}
	a.view = home{}
	if s := screen(a); !strings.Contains(s, "Rack 4, U12") || strings.Contains(s, "SVC-0042") {
		t.Fatalf("home:\n%s", s)
	}
}

// TestDuration checks that duration leaves out the leading zero parts.
func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		17 * time.Minute:           "17 minutes",
		2 * time.Hour:              "2 hours, 0 minutes",
		25*time.Hour + time.Minute: "1 day, 1 hour, 1 minute",
	} {
		if got := duration(d); got != want {
			t.Errorf("duration(%v) = %q, want %q", d, got, want)
		}
	}
}
