package pad

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/x25"
)

// terminal is the dial-up side of a session: it types lines and waits
// for text.
type terminal struct {
	t  *testing.T
	nc net.Conn
	r  *bufio.Reader
	// seen is all the text that the PAD sent.
	seen bytes.Buffer
}

// typeLine sends a line with a CR.
func (tm *terminal) typeLine(s string) { tm.nc.Write([]byte(s + "\r")) }

// waitFor reads until the text comes, and fails after 5 seconds.
func (tm *terminal) waitFor(text string) {
	tm.t.Helper()
	tm.nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	for !strings.Contains(tm.seen.String(), text) {
		b, err := tm.r.ReadByte()
		if err != nil {
			tm.t.Fatalf("waiting for %q: %v; got %q", text, err, tm.seen.String())
		}
		tm.seen.WriteByte(b)
	}
	// The next wait starts after this text.
	rest := tm.seen.String()[strings.Index(tm.seen.String(), text)+len(text):]
	tm.seen.Reset()
	tm.seen.WriteString(rest)
}

// host is a fake X.25 host on XOT. Each call gets the welcome text and
// echoes the data back in upper case. It records the calls.
type host struct {
	addr  string
	calls chan x25.CallRequest
	conns chan *x25.Conn
}

// newHost starts a host that accepts all calls except to 999.
func newHost(t *testing.T) *host {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	h := &host{addr: ln.Addr().String(), calls: make(chan x25.CallRequest, 4), conns: make(chan *x25.Conn, 4)}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				c, req, err := x25.Answer(nc, func(r x25.CallRequest) byte {
					if r.Called == "31109990" {
						return 0x01 // number busy
					}
					return 0
				})
				if err != nil {
					return
				}
				h.calls <- req
				h.conns <- c
				c.Write([]byte("WELCOME TO THE HOST\r\n"))
				for {
					m, err := c.ReadMessage()
					if err != nil {
						return
					}
					if !m.Q {
						c.Write(bytes.ToUpper(m.Data))
					}
				}
			}()
		}
	}()
	return h
}

// startSession runs a PAD session on one end of a pipe.
func startSession(t *testing.T, cfg Config) (*terminal, chan error) {
	t.Helper()
	p, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); a.Close(); b.Close() })
	go func() { done <- p.Session(ctx, a) }()
	return &terminal{t: t, nc: b, r: bufio.NewReader(b)}, done
}

// TestSession checks a session: the banner, HELP, a call by name with
// user data, data in the two directions, the escape to command mode,
// STAT, CLR, a refused address, a busy host and BYE.
func TestSession(t *testing.T) {
	h := newHost(t)
	tm, done := startSession(t, Config{
		XOT: h.addr, Calling: "2342", Banner: "D-PBX PAD",
		Directory: map[string]Entry{
			"bbs":  {Address: "31106170005", UserData: "pw", Text: "The BBS"},
			"busy": {Address: "31109990"},
		},
	})
	tm.waitFor("D-PBX PAD")
	tm.waitFor("*")
	tm.typeLine("help")
	tm.waitFor("31106170005")

	tm.typeLine("CALL bbs")
	tm.waitFor("COM")
	req := <-h.calls
	if req.Called != "31106170005" || req.Calling != "2342" || string(req.UserData) != "\x01\x00\x00\x00pw" {
		t.Errorf("call request %+v", req)
	}
	tm.waitFor("WELCOME TO THE HOST")
	tm.typeLine("hello")
	tm.waitFor("HELLO") // echoed by the PAD, then by the host in upper case

	// X.29: the host reads parameter 2 (echo).
	hc := <-h.conns
	hc.WriteQ([]byte{0x02, 2, 0}) // set: no echo
	time.Sleep(50 * time.Millisecond)

	tm.nc.Write([]byte{dle})
	tm.waitFor("*")
	tm.typeLine("STAT")
	tm.waitFor("ENGAGED")
	tm.typeLine("PAR? 2")
	tm.waitFor("PAR 2:0")
	tm.typeLine("CLR")
	tm.waitFor("CLR CONF")
	tm.typeLine("STAT")
	tm.waitFor("FREE")

	tm.typeLine("31109999")
	tm.waitFor("CLR NA")
	tm.typeLine("busy")
	tm.waitFor("CLR OCC C:1")

	tm.typeLine("BYE")
	tm.waitFor("CLR CONF")
	if err := <-done; err != nil {
		t.Errorf("Session: %v", err)
	}
}

// TestAllow checks that an address that is not in the directory can be
// called only with an allowed prefix.
func TestAllow(t *testing.T) {
	h := newHost(t)
	tm, _ := startSession(t, Config{XOT: h.addr, Allow: []string{"3110617"}})
	tm.waitFor("*")
	tm.typeLine("3110617999*hi")
	tm.waitFor("COM")
	if req := <-h.calls; req.Called != "3110617999" || string(req.UserData) != "\x01\x00\x00\x00hi" {
		t.Errorf("call request %+v", req)
	}
	tm.nc.Write([]byte{dle})
	tm.waitFor("*")
	tm.typeLine("CLR")
	tm.waitFor("CLR CONF")
	tm.typeLine("2342")
	tm.waitFor("CLR NA")
}

// TestNew checks the refused configurations.
func TestNew(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, cfg := range []Config{
		{Calling: "12a"},
		{Directory: map[string]Entry{"x": {Address: "123"}}},
		{XOT: "h", Directory: map[string]Entry{"x": {Address: "12-3"}}},
		{Allow: []string{"311"}},
	} {
		if _, err := New(cfg, log); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
}

// TestParams checks SET pairs, PAR text and the X.29 messages.
func TestParams(t *testing.T) {
	p := params(defaultParams)
	if _, err := parsePairs("2:0,99:1"); err == nil {
		t.Error("parameter 99 accepted")
	}
	pairs, err := parsePairs("2:0, 4:20")
	if err != nil || len(pairs) != 2 || pairs[1] != [2]int{4, 20} {
		t.Errorf("pairs %v, %v", pairs, err)
	}
	if got := p.text([]int{3, 1}); got != "PAR 1:1,3:126" {
		t.Errorf("text %q", got)
	}
	ans, clr := p.x29([]byte{x29SetRead, 2, 0, 4, 5})
	if clr || !bytes.Equal(ans, []byte{x29ParamInd, 2, 0, 4, 5}) || p[parEcho] != 0 {
		t.Errorf("set and read: % x, %v", ans, clr)
	}
	if _, clr := p.x29([]byte{x29InviteClr}); !clr {
		t.Error("invitation to clear")
	}
	if !p.isForward('\r') || p.isForward('a') {
		t.Error("forward on control characters")
	}
	p[parForward] = 0
	if p.isForward('\r') {
		t.Error("forward 0")
	}
}
