package console

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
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
	a := New(Config{Version: "v1.0.0", WebPort: "8080", PasswordHash: string(h)}, sys)
	a.Resize(100, 30)
	a.ifaces = sys.Ifaces()
	return a, sys
}

// TestHome checks the status screen: version, host, web address and
// the key help.
func TestHome(t *testing.T) {
	a, _ := newTest(t)
	a.status = ParseMetrics(strings.NewReader("dpbx_active_calls 3\ndpbx_active_trunk_calls{trunk=\"t\"} 2\ndpbx_registrations 7\n"), "")
	s := screen(a)
	for _, want := range []string{"D-PBX v1.0.0", "pbx1", "Up 1 day, 2 hours, 5 minutes",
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
	if !strings.Contains(screen(a), "The password is not correct.") {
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
	typeKeys(a, "\x1b[B\r") // Restart D-PBX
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
	a := New(Config{Version: "v1", WebPort: "8080"}, &fakeSys{})
	a.Resize(80, 25)
	a.ifaces = (&fakeSys{}).Ifaces()
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		a.Draw().Render(&buf)
	}
}
