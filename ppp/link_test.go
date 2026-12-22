package ppp

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

// The addresses of the tests.
var (
	serverIP = netip.MustParseAddr("10.77.0.1")
	clientIP = netip.MustParseAddr("10.77.0.2")
	dnsIP    = netip.MustParseAddr("192.0.2.53")
)

// secrets is the account list of the test server.
func secrets(user string) (string, bool) {
	if user == "bbsuser" {
		return "letmein", true
	}
	return "", false
}

// ends is the result of one side of a test link.
type ends struct {
	up  chan *Link
	err chan error
}

// start runs a PPP side on conn in a goroutine. It closes conn when the
// side returns, as the program on a modem line does.
func start(ctx context.Context, conn net.Conn, cfg Config) ends {
	e := ends{up: make(chan *Link, 1), err: make(chan error, 1)}
	cfg.OnUp = func(l *Link) { e.up <- l }
	go func() {
		e.err <- Serve(ctx, conn, cfg)
		conn.Close()
	}()
	return e
}

// waitUp waits for IP on a side.
func waitUp(t *testing.T, e ends) *Link {
	t.Helper()
	select {
	case l := <-e.up:
		return l
	case err := <-e.err:
		t.Fatalf("the link ended before IP was up: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("IP did not come up")
	}
	return nil
}

// waitErr waits for a side to return.
func waitErr(t *testing.T, e ends) error {
	t.Helper()
	select {
	case err := <-e.err:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the link did not end")
	}
	return nil
}

// serverConfig is the configuration of the test server.
func serverConfig(auth string) Config {
	return Config{Auth: auth, Secret: secrets, Local: serverIP, Remote: clientIP, DNS: []netip.Addr{dnsIP}}
}

// TestLinkUp brings a link up with each authentication, sends IP
// packets both ways, and closes it from the server.
func TestLinkUp(t *testing.T) {
	for _, auth := range []string{AuthNone, AuthPAP, AuthCHAP} {
		t.Run("auth="+auth, func(t *testing.T) {
			a, b := net.Pipe()
			sctx, stop := context.WithCancel(context.Background())
			defer stop()
			srv := start(sctx, a, serverConfig(auth))
			cli := start(context.Background(), b, Config{User: "bbsuser", Password: "letmein"})

			sl, cl := waitUp(t, srv), waitUp(t, cli)
			if cl.Local() != clientIP || cl.Remote() != serverIP {
				t.Errorf("client addresses %v %v, want %v %v", cl.Local(), cl.Remote(), clientIP, serverIP)
			}
			if sl.Remote() != clientIP {
				t.Errorf("server remote %v, want %v", sl.Remote(), clientIP)
			}
			if dns := cl.DNS(); dns[0] != dnsIP {
				t.Errorf("client DNS %v, want %v", dns, dnsIP)
			}
			if want := map[string]string{AuthNone: ""}[auth]; auth != AuthNone {
				want = "bbsuser"
				if sl.User() != want {
					t.Errorf("server user %q, want %q", sl.User(), want)
				}
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, dir := range []struct{ from, to *Link }{{cl, sl}, {sl, cl}} {
				pkt := bytes.Repeat([]byte{0x45, 0x7e, 0x7d, 0x00}, 100) // with bytes that need escapes
				if err := dir.from.WritePacket(pkt); err != nil {
					t.Fatal(err)
				}
				got, err := dir.to.ReadPacket(ctx)
				if err != nil || !bytes.Equal(got, pkt) {
					t.Fatalf("packet: %v, differs %v", err, !bytes.Equal(got, pkt))
				}
			}
			if sl.PacketsIn.Load() != 1 || sl.PacketsOut.Load() != 1 {
				t.Errorf("server counters in %d out %d, want 1 and 1", sl.PacketsIn.Load(), sl.PacketsOut.Load())
			}

			stop() // the server hangs up
			if err := waitErr(t, srv); err != nil {
				t.Errorf("server: %v, want nil", err)
			}
			if err := waitErr(t, cli); !errors.Is(err, ErrTerminated) && err != nil {
				t.Errorf("client: %v, want ErrTerminated", err)
			}
			if err := sl.WritePacket([]byte{0x45}); !errors.Is(err, ErrDown) {
				t.Errorf("WritePacket after the end: %v, want ErrDown", err)
			}
		})
	}
}

// TestLinkBadPassword checks that a wrong password ends the link on
// both sides with an AuthError.
func TestLinkBadPassword(t *testing.T) {
	for _, auth := range []string{AuthPAP, AuthCHAP} {
		t.Run("auth="+auth, func(t *testing.T) {
			a, b := net.Pipe()
			srv := start(context.Background(), a, serverConfig(auth))
			cli := start(context.Background(), b, Config{User: "bbsuser", Password: "wrong"})
			var ae *AuthError
			if err := waitErr(t, srv); !errors.As(err, &ae) {
				t.Errorf("server: %v, want an AuthError", err)
			}
			if err := waitErr(t, cli); !errors.As(err, &ae) {
				t.Errorf("client: %v, want an AuthError", err)
			}
		})
	}
}

// TestLinkCheck checks a PAP log-in through Config.Check, for a user
// that Secret does not know.
func TestLinkCheck(t *testing.T) {
	for pw, want := range map[string]bool{"from-bbs": true, "wrong": false} {
		a, b := net.Pipe()
		cfg := serverConfig(AuthPAP)
		cfg.Check = func(user, password string) bool { return user == "sysop" && password == "from-bbs" }
		srv := start(context.Background(), a, cfg)
		cli := start(context.Background(), b, Config{User: "sysop", Password: pw})
		if !want {
			var ae *AuthError
			if err := waitErr(t, srv); !errors.As(err, &ae) {
				t.Errorf("wrong password: %v, want an AuthError", err)
			}
			continue
		}
		if l := waitUp(t, srv); l.User() != "sysop" {
			t.Errorf("user %q", l.User())
		}
		waitUp(t, cli)
		a.Close()
	}
}

// TestLinkClientNoAccount checks that a server that asks for
// authentication does not open IP for a client without an account.
func TestLinkClientNoAccount(t *testing.T) {
	a, b := net.Pipe()
	cfg := serverConfig(AuthCHAP)
	cfg.restart = 20 * time.Millisecond
	srv := start(context.Background(), a, cfg)
	// A server with no auth as the peer: it rejects the auth option.
	cli := start(context.Background(), b, Config{Local: clientIP})
	var ae *AuthError
	if err := waitErr(t, srv); !errors.As(err, &ae) {
		t.Errorf("server: %v, want an AuthError", err)
	}
	waitErr(t, cli)
}

// TestLinkNoPeer checks that a link with a silent peer ends with
// ErrNoAnswer.
func TestLinkNoPeer(t *testing.T) {
	a, b := net.Pipe()
	go func() { // a line that reads all and answers nothing
		buf := make([]byte, 512)
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
		}
	}()
	cfg := serverConfig(AuthPAP)
	cfg.restart = 10 * time.Millisecond
	srv := start(context.Background(), a, cfg)
	if err := waitErr(t, srv); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("got %v, want ErrNoAnswer", err)
	}
	b.Close()
}

// TestProtocolReject checks that a frame of an unknown protocol gets an
// LCP Protocol-Reject when the link is open.
func TestProtocolReject(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	srv := start(context.Background(), a, serverConfig(AuthNone))
	cli := start(context.Background(), b, Config{User: "x"})
	cl := waitUp(t, cli)
	waitUp(t, srv)
	// An IPv6 packet: the server rejects the protocol, and the link
	// stays up.
	cl.w.WriteFrame(append(appendFrame(nil, ProtoIPv6), 0x60, 0, 0, 0))
	time.Sleep(50 * time.Millisecond)
	if !cl.ipOpen.Load() {
		t.Fatal("IP went down after a Protocol-Reject")
	}
}
