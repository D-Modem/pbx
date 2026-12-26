package modempool

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	dmodem "github.com/D-Modem/dmodem-go"
	"github.com/D-Modem/dmodem-go/g711"
	"github.com/D-Modem/dmodem-go/pump"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// fakeSwitch answers each call with a Go modem that echoes the data,
// or with busy for the number "busy" ("5550000").
type fakeSwitch struct {
	mu      sync.Mutex
	targets []string
	callers []string
}

func (f *fakeSwitch) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	f.mu.Lock()
	f.targets = append(f.targets, target)
	f.callers = append(f.callers, opts.Caller.User)
	f.mu.Unlock()
	if strings.Contains(target, "5550000") {
		return nil, &module.DialError{Cause: 17, Text: "busy"}
	}
	if opts.Mode != media.ModeData {
		return nil, &module.DialError{Cause: 58, Text: "not data mode"}
	}
	leg := moduletest.NewMediaCall()
	// (ctx is only for the call setup: the call lasts longer)
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	go func() { defer cancel(); answerer(actx, leg) }()
	return leg, nil
}

// answerer is the far modem of a call: V.22bis, it echoes the data. It
// sends one frame, then reads the frame of the pool.
func answerer(ctx context.Context, leg *moduletest.MediaCall) {
	m := dmodem.New(dmodem.Config{Modulation: pump.V22bis})
	defer m.Close()
	m.Answer()
	go io.Copy(m, m)
	in, out := make([]int16, 160), make([]int16, 160)
	for {
		m.Process(in, out)
		fr := media.NewFrame(media.G711u20, 160)
		g711.Encode(g711.ULaw, fr.Payload, out)
		if leg.M.In.WriteFrame(ctx, fr) != nil {
			return
		}
		back, err := leg.M.Out.ReadFrame(ctx)
		if err != nil {
			return
		}
		g711.Decode(g711.ULaw, in, back.Payload)
		back.Release()
	}
}

// startPool starts a pool on a loopback port.
func startPool(t *testing.T, cfg Config) (*Pool, *fakeSwitch, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Listen = ln.Addr().String()
	sw := &fakeSwitch{}
	p, err := New(cfg, sw, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go p.Serve(ctx, ln)
	t.Cleanup(func() { cancel(); ln.Close() })
	return p, sw, ln.Addr().String()
}

// client is a connection to the pool with what it read so far.
type client struct {
	c   net.Conn
	mu  sync.Mutex
	got bytes.Buffer
}

// connect connects to the pool and reads in the background.
func connect(t *testing.T, addr string) *client {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	cl := &client{c: c}
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := c.Read(buf)
			cl.mu.Lock()
			cl.got.Write(buf[:n])
			cl.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return cl
}

// wait waits until the client read a text.
func (cl *client) wait(t *testing.T, text string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		cl.mu.Lock()
		got := cl.got.String()
		cl.mu.Unlock()
		if strings.Contains(got, text) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q in %q", text, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDialOut dials a number: the pool makes the call, the modems
// connect, and the data comes back. Then the escape and ATH, and a busy
// number.
func TestDialOut(t *testing.T) {
	p, sw, addr := startPool(t, Config{Mode: "raw", Target: "sip:{number}@pstn", Caller: "modems", Clients: []string{"127.0.0.1"}, Init: "ATS7=30"})
	cl := connect(t, addr)
	cl.c.Write([]byte("ATDT 1-555-123-4567\r"))
	cl.wait(t, "CONNECT", 30*time.Second)
	if st := p.Modems(); len(st) != 1 || st[0].State != "online" || st[0].Number != "15551234567" {
		t.Errorf("modems %+v", st)
	}
	// The answerer looks for V.42 for a short time after the connect.
	time.Sleep(3 * time.Second)
	cl.c.Write([]byte("hello through the pool"))
	cl.wait(t, "hello through the pool", 20*time.Second)
	time.Sleep(1200 * time.Millisecond)
	cl.c.Write([]byte("+++"))
	cl.wait(t, "OK", 5*time.Second)
	cl.c.Write([]byte("ATH\r"))
	time.Sleep(500 * time.Millisecond)
	cl.c.Write([]byte("ATX4DT5550000\r"))
	cl.wait(t, "BUSY", 10*time.Second)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if len(sw.targets) != 2 || sw.targets[0] != "sip:15551234567@pstn" || sw.callers[0] != "modems" {
		t.Errorf("targets %q callers %q", sw.targets, sw.callers)
	}
}

// TestLogin checks the log in of a client that is not in "clients",
// the numbers that the modems can dial, and the end of the free
// modems.
func TestLogin(t *testing.T) {
	_, sw, addr := startPool(t, Config{Mode: "raw", Target: "sip:{number}@pstn", Caller: "modems", UserCaller: true,
		Users: map[string]string{"ann": "secret"}, Numbers: []string{"1"}, Modems: 1})
	cl := connect(t, addr)
	cl.wait(t, "login: ", 5*time.Second)
	cl.c.Write([]byte("ann\rbad\r"))
	cl.wait(t, "Login incorrect", 5*time.Second)
	cl.c.Write([]byte("ann\rsecret\r"))
	cl.c.Write([]byte("ATE0\rATD9005550000\r"))
	cl.wait(t, "NO CARRIER", 10*time.Second)
	sw.mu.Lock()
	n := len(sw.targets)
	sw.mu.Unlock()
	if n != 0 {
		t.Error("a number with no allowed prefix was dialled")
	}
	// The only modem is in use.
	other := connect(t, addr)
	other.c.Write([]byte("ann\rsecret\r"))
	other.wait(t, "NO MODEM IS FREE", 5*time.Second)
}

// TestConfig checks the settings that must be there.
func TestConfig(t *testing.T) {
	ok := Config{Listen: ":2323", Target: "sip:{number}@pstn", Caller: "m", Clients: []string{"10.0.0.0/8"}}
	if _, err := New(ok, nil, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no listen":   func(c *Config) { c.Listen = "" },
		"no number":   func(c *Config) { c.Target = "sip:1@pstn" },
		"no caller":   func(c *Config) { c.Caller = "" },
		"open to all": func(c *Config) { c.Clients = nil },
		"bad mode":    func(c *Config) { c.Mode = "ssh" },
		"bad client":  func(c *Config) { c.Clients = []string{"x"} },
	} {
		c := ok
		change(&c)
		if _, err := New(c, nil, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

// TestTelnet checks the removal of the Telnet commands, the answers to
// the options, CR NUL, and the doubled 255 of the data.
func TestTelnet(t *testing.T) {
	var answers bytes.Buffer
	in := []byte{'A', iac, do, 24, 'T', iac, will, optSGA, '\r', 0, iac, iac, iac, sb, 24, 1, iac, se, '\r', '\n'}
	r := &telnetReader{r: bytes.NewReader(in), w: &answers}
	got, _ := io.ReadAll(bufio.NewReader(r))
	if want := []byte{'A', 'T', '\r', iac, '\r', '\n'}; !bytes.Equal(got, want) {
		t.Errorf("data %v, want %v", got, want)
	}
	if want := []byte{iac, wont, 24}; !bytes.Equal(answers.Bytes(), want) {
		t.Errorf("answers %v, want %v", answers.Bytes(), want)
	}
	var out bytes.Buffer
	(&telnetWriter{w: &out}).Write([]byte{1, iac, 2})
	if want := []byte{1, iac, iac, 2}; !bytes.Equal(out.Bytes(), want) {
		t.Errorf("written %v, want %v", out.Bytes(), want)
	}
}

// BenchmarkIdleTick is the cost of one 20 ms tick of a modem with no
// call: 50 a second for each client.
func BenchmarkIdleTick(b *testing.B) {
	s := newSession(&Pool{log: slog.New(slog.DiscardHandler)}, "x", "", "m")
	defer s.term.Close()
	in, out := make([]int16, 160), make([]int16, 160)
	for b.Loop() {
		s.term.M.Process(in, out)
		s.term.Tick()
	}
}
