package main

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ppp"
	"github.com/D-Modem/pbx/protocol/ppp/ppptest"
)

// TestPPPConfig checks the defaults and the errors of the "ppp"
// object.
func TestPPPConfig(t *testing.T) {
	s, err := (&pppConfig{Local: "10.77.0.1", Pool: "10.77.0.10-10.77.0.20", Users: map[string]string{"a": "b"}}).check()
	if err != nil {
		t.Fatal(err)
	}
	if s.auth != ppp.AuthCHAP || s.mtu != 1500 || s.iface != "dpbx%d" || s.lockDir != "/run/dpbx/ppp" {
		t.Errorf("defaults %+v", s)
	}
	if _, err := (&pppConfig{Local: "10.77.0.1", Pool: "10.77.0.10", Auth: "pap", Clients: true}).check(); err != nil {
		t.Errorf("clients with PAP and no users: %v", err)
	}
	for _, bad := range []pppConfig{
		{Local: "10.77.0.1", Pool: "10.77.0.10-10.77.0.20"},                                                    // no users
		{Local: "x", Pool: "10.77.0.10", Auth: "none"},                                                         // bad local
		{Local: "10.77.0.1", Pool: "10.77.0.20-10.77.0.10", Auth: "none"},                                      // reversed pool
		{Local: "10.77.0.1", Pool: "10.77.0.10", Auth: "mschap"},                                               // unknown auth
		{Local: "10.77.0.1", Pool: "10.77.0.10", Auth: "none", MTU: 100},                                       // MTU
		{Local: "10.77.0.1", Pool: "10.77.0.10", Auth: "none", DNS: []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"}}, // three DNS
		{Local: "10.77.0.1", Pool: "10.77.0.10", Clients: true},                                                // clients with CHAP
	} {
		if _, err := bad.check(); err == nil {
			t.Errorf("%+v is valid", bad)
		}
	}
}

// TestRunPPP runs "dpbx -ppp" on two pipes, connects the client of the
// ppp package and pings the server address. The kernel of this machine
// answers through the TUN interface. It needs root and /dev/net/tun.
func TestRunPPP(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("needs Linux and root")
	}
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		t.Skip("no /dev/net/tun")
	}
	toServer, fromClient, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fromServer, toClient, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &pppConfig{Local: "10.79.0.1", Pool: "10.79.0.10-10.79.0.11", Interface: "dpbxtest%d",
		LockDir: t.TempDir(), Users: map[string]string{"bbsuser": "letmein"}, DNS: []string{"192.0.2.53"}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srvCtx, hangup := context.WithCancel(ctx)
	srvErr := make(chan error, 1)
	go func() {
		srvErr <- runPPP(srvCtx, cfg, nil, toServer, toClient, slog.New(slog.NewTextHandler(io.Discard, nil)))
		toClient.Close()
	}()

	up := make(chan *ppp.Link, 1)
	cliErr := make(chan error, 1)
	go func() {
		cliErr <- ppp.Serve(ctx, struct {
			io.Reader
			io.Writer
		}{fromServer, fromClient}, ppp.Config{User: "bbsuser", Password: "letmein", OnUp: func(l *ppp.Link) { up <- l }})
		fromClient.Close()
	}()
	var l *ppp.Link
	select {
	case l = <-up:
	case err := <-srvErr:
		t.Fatalf("the server ended: %v", err)
	case <-ctx.Done():
		t.Fatal("IP did not come up")
	}
	if l.Local() != netip.MustParseAddr("10.79.0.10") {
		t.Errorf("caller address %v, want 10.79.0.10 (the first of the pool)", l.Local())
	}

	// Ping the server address. The interface comes up just after IPCP,
	// so send until a reply comes.
	replies := make(chan struct{})
	go func() {
		for {
			p, err := l.ReadPacket(ctx)
			if err != nil {
				return
			}
			if ppptest.IsEchoReply(p, 9) {
				close(replies)
				return
			}
		}
	}()
	for got := false; !got; {
		if err := l.WritePacket(ppptest.ICMPEcho(l.Local().As4(), l.Remote().As4(), 9)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-replies:
			got = true
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("no ping reply through the TUN interface")
		}
	}

	hangup()
	if err := <-srvErr; err != nil {
		t.Errorf("runPPP: %v", err)
	}
	<-cliErr
}
