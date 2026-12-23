package provision

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/D-Modem/pbx/system/store"
)

// addVG204 adds a VG204 with two ports to a fixture. The sysop set its
// address, because IOS autoinstall does not send the MAC address.
func addVG204(t *testing.T, f *fixture, ip string) store.Device {
	t.Helper()
	ctx := context.Background()
	dev := store.Device{MAC: "0019aa112233", Profile: "cisco-vg204", Name: "Modem bank", AdminUser: "dpbx",
		AdminSecret: "Adm1nPass", Token: "VGTOKEN", IP: ip, Enabled: true}
	var err error
	if dev.ID, err = f.s.AddDevice(ctx, f.tenant, dev); err != nil {
		t.Fatal(err)
	}
	var lines []store.DeviceLine
	for i, n := range []string{"301", "302"} {
		e := store.Extension{Number: n, Name: "Modem " + n, SIPUser: n, SIPSecret: "vg-" + n, ModemSafe: i == 1, Enabled: true}
		if e.ID, err = f.s.AddExtension(ctx, f.tenant, e); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, store.DeviceLine{Port: i + 1, Extension: e})
	}
	if err := f.s.SetDeviceLines(ctx, f.tenant, dev.ID, lines); err != nil {
		t.Fatal(err)
	}
	dev.Tenant = f.tenant
	return dev
}

func TestVG204Files(t *testing.T) {
	f := newFixture(t)
	dev := addVG204(t, f, "10.20.0.90")
	lines, _ := f.s.DeviceLines(context.Background(), dev.ID)
	files, err := f.srv.Preview(dev, lines, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[0].Name != "network-confg" || files[2].Name != "running-config" {
		t.Fatalf("files: %v", files)
	}
	golden(t, "cisco-vg204/network-confg", string(files[0].Body))
	golden(t, "cisco-vg204/running-config", string(files[2].Body))
	if strings.Contains(string(files[0].Body), "vg-30") || strings.Contains(string(files[0].Body), "Adm1nPass") {
		t.Error("stage 1 has a password")
	}
}

// fakeIOS is an SSH server that acts as an IOS command line: it keeps
// the commands and answers "% Invalid input" for the command "bad".
type fakeIOS struct {
	addr string
	mu   sync.Mutex
	cmds []string
	done chan struct{}
}

// startFakeIOS starts a fakeIOS that accepts one password.
func startFakeIOS(t *testing.T, user, password string) *fakeIOS {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == user && string(p) == password {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ios := &fakeIOS{addr: l.Addr().String(), done: make(chan struct{}, 4)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go ios.serve(c, cfg)
		}
	}()
	return ios
}

// serve runs one SSH connection.
func (ios *fakeIOS) serve(c net.Conn, cfg *ssh.ServerConfig) {
	defer func() { ios.done <- struct{}{} }()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, creqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range creqs {
				_ = r.Reply(r.Type == "pty-req" || r.Type == "shell", nil)
			}
		}()
		sc := bufio.NewScanner(ch)
		for sc.Scan() {
			cmd := sc.Text()
			ios.mu.Lock()
			ios.cmds = append(ios.cmds, cmd)
			ios.mu.Unlock()
			_, _ = ch.Write([]byte("Router(config)#" + cmd + "\r\n"))
			if strings.TrimSpace(cmd) == "bad" {
				_, _ = ch.Write([]byte("                 ^\r\n% Invalid input detected at '^' marker.\r\n"))
			}
			if cmd == "exit" {
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				ch.Close()
				return
			}
		}
	}
}

func TestVG204SSHPush(t *testing.T) {
	f := newFixture(t)
	ios := startFakeIOS(t, "dpbx", "Adm1nPass")
	host, port, _ := net.SplitHostPort(ios.addr)
	dev := addVG204(t, f, host)
	f.srv.opt.SSH = &SSHPusher{Port: port, Timeout: 10 * time.Second}
	ctx := context.Background()

	if err := f.srv.Resync(ctx, dev); err != nil {
		t.Fatal(err)
	}
	ios.mu.Lock()
	got := strings.Join(ios.cmds, "\n")
	ios.mu.Unlock()
	for _, want := range []string{"terminal length 0\nconfigure terminal\nvoice service voip", "credentials number 302 username 302 password 0 vg-302 realm dpbx", "end\nwrite memory\nexit"} {
		if !strings.Contains(got, want) {
			t.Errorf("commands have no %q:\n%s", want, got)
		}
	}
	// The host key of the first connection is kept.
	saved, err := f.s.GetDevice(ctx, f.tenant, dev.ID)
	if err != nil || !strings.HasPrefix(saved.Settings[hostKeySetting], "SHA256:") {
		t.Fatalf("host key not kept: %v %v", saved.Settings, err)
	}
	// A device with another host key is refused.
	saved.Settings[hostKeySetting] = "SHA256:other"
	if err := f.srv.Resync(ctx, saved); err == nil || !strings.Contains(err.Error(), "not the known key") {
		t.Errorf("changed host key: %v", err)
	}
}

func TestIOSError(t *testing.T) {
	out := "Router(config)#voice-port 0/0\r\nRouter(config)#bad\r\n   ^\r\n% Invalid input detected at '^' marker.\r\n"
	if got := iosError(out); !strings.Contains(got, "% Invalid input") || !strings.Contains(got, "^") && !strings.Contains(got, "bad") {
		t.Errorf("iosError = %q", got)
	}
	if iosError("Router#write memory\r\n[OK]\r\n") != "" {
		t.Error("no error expected")
	}
	if got := configLines([]byte("! c\n\nhostname a  \n !x\n port 0/0\n")); strings.Join(got, "|") != "hostname a| port 0/0" {
		t.Errorf("configLines = %q", got)
	}
}

// TestVG204Autoinstall gets stage 1 over TFTP from the address that the
// sysop set, and checks that the SSH push follows.
func TestVG204Autoinstall(t *testing.T) {
	f := newFixture(t)
	ios := startFakeIOS(t, "dpbx", "Adm1nPass")
	_, port, _ := net.SplitHostPort(ios.addr)
	addVG204(t, f, "127.0.0.1")
	f.srv.opt.SSH = &SSHPusher{Port: port, Timeout: 10 * time.Second}
	f.srv.opt.ResyncDelay = time.Millisecond

	file, err := f.srv.Fetch(context.Background(), Request{Transport: "tftp", File: "network-confg", Remote: netip.MustParseAddr("127.0.0.1")})
	if err != nil || !strings.Contains(string(file.Body), "secret 5 $1$") {
		t.Fatalf("stage 1: %v\n%s", err, file.Body)
	}
	select {
	case <-ios.done:
	case <-time.After(10 * time.Second):
		t.Fatal("no SSH push after stage 1")
	}
	// The stage 2 file is never served over TFTP.
	if _, err := f.srv.Fetch(context.Background(), Request{Transport: "tftp", File: "running-config", Remote: netip.MustParseAddr("127.0.0.1")}); err == nil {
		t.Error("stage 2 went over TFTP")
	}
}

// TestVG204Once checks the "once" first_secret mode: stage 1 has the
// one-time password as plain text and no hash, and the SSH push logs in
// with it while the device does not know the admin password.
func TestVG204Once(t *testing.T) {
	f := newFixture(t)
	ios := startFakeIOS(t, "dpbx", ciscoOnce("VGTOKEN"))
	host, port, _ := net.SplitHostPort(ios.addr)
	dev := addVG204(t, f, host)
	dev.Settings = map[string]string{"first_secret": "once"}
	ctx := context.Background()
	if err := f.s.UpdateDevice(ctx, f.tenant, dev); err != nil {
		t.Fatal(err)
	}
	lines, _ := f.s.DeviceLines(ctx, dev.ID)
	files, err := f.srv.Preview(dev, lines, true)
	if err != nil {
		t.Fatal(err)
	}
	stage1, stage2 := string(files[0].Body), string(files[2].Body)
	if !strings.Contains(stage1, "secret 0 "+ciscoOnce("VGTOKEN")) || strings.Contains(stage1, "$1$") || strings.Contains(stage1, "Adm1nPass") {
		t.Errorf("stage 1:\n%s", stage1)
	}
	if !strings.Contains(stage2, "username dpbx privilege 15 secret 0 Adm1nPass") {
		t.Errorf("stage 2 does not set the admin password:\n%s", stage2)
	}
	f.srv.opt.SSH = &SSHPusher{Port: port, Timeout: 10 * time.Second}
	if err := f.srv.Resync(ctx, dev); err != nil {
		t.Fatal(err)
	}
	// In a preview, the one-time password is masked with the token.
	masked, _ := f.srv.Preview(dev, lines, false)
	if strings.Contains(string(masked[0].Body), ciscoOnce("VGTOKEN")) {
		t.Error("the preview shows the one-time password")
	}
}
