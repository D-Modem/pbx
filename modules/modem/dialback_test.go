package modem

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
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

// backHost is a host with a switch and a client directory. Its calls
// go to a Go modem that answers and keeps what it gets.
type backHost struct {
	mu      sync.Mutex
	targets []string
	got     *buffer // the data of the answering modem of the last call
}

func (*backHost) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }
func (*backHost) Decode(any) error     { return nil }

// Login knows the client "bob" with the password "pw".
func (*backHost) Login(_ context.Context, user, password string) ([]string, error) {
	if user == "bob" && password == "pw" {
		return []string{"0044123", "15550100"}, nil
	}
	return nil, errors.New("incorrect log-in")
}

// Dial answers the call with a Go modem that sends "hello" when the
// modems connect.
func (h *backHost) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	if opts.Mode != media.ModeData {
		return nil, &module.DialError{Cause: 58, Text: "not data mode"}
	}
	leg := moduletest.NewMediaCall()
	got := &buffer{}
	h.mu.Lock()
	h.targets = append(h.targets, target)
	h.got = got
	h.mu.Unlock()
	var m *dmodem.Modem
	m = dmodem.New(dmodem.Config{Modulation: pump.V22bis, OnEvent: func(e dmodem.Event) {
		if e.Kind == dmodem.EvConnect {
			go func() {
				// (The far modem drops data while it looks for V.42.)
				time.Sleep(3 * time.Second)
				m.Write([]byte("hello"))
			}()
		}
	}})
	m.Answer()
	go got.fill(m)
	go func() { defer m.Close(); drive(context.WithoutCancel(ctx), m, leg) }()
	return leg, nil
}

// last returns the targets and the data of the last call.
func (h *backHost) last() ([]string, *buffer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.targets...), h.got
}

// buffer keeps the data of a modem.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// fill copies the data of a modem into the buffer until the call ends.
func (b *buffer) fill(m *dmodem.Modem) {
	c := make([]byte, 256)
	for {
		n, err := m.Read(c)
		b.mu.Lock()
		b.b.Write(c[:n])
		b.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// wait waits until the buffer has s.
func (b *buffer) wait(t *testing.T, s string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		ok := strings.Contains(b.b.String(), s)
		b.mu.Unlock()
		if ok {
			return
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t.Fatalf("no %q in %q", s, b.b.String())
}

// drive runs a modem on the far side of a call: it sends one frame,
// then reads the frame of the app. It ends when the app sends no frame
// for a second.
func drive(ctx context.Context, m *dmodem.Modem, leg *moduletest.MediaCall) {
	in, out := make([]int16, 160), make([]int16, 160)
	for {
		m.Process(in, out)
		fr := media.NewFrame(media.G711u20, 160)
		g711.Encode(g711.ULaw, fr.Payload, out)
		if leg.M.In.WriteFrame(ctx, fr) != nil {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, time.Second)
		back, err := leg.M.Out.ReadFrame(rctx)
		cancel()
		if err != nil {
			return
		}
		g711.Decode(g711.ULaw, in, back.Payload)
		back.Release()
	}
}

// TestDialBack logs in on the first call, then gets the data side on
// the callback.
func TestDialBack(t *testing.T) {
	for _, tc := range []struct {
		name, user, password, want string
	}{
		{"user", "alice", "secret", "5550199"},
		{"client", "bob", "pw", "15550100"}, // the first number that Numbers allows
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &backHost{}
			a := &App{}
			if err := a.Provision(h); err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			a.cfg = Config{Exec: "cat", DialBack: &DialBack{
				Users:   map[string]DialBackUser{"alice": {Password: "secret", Number: "5550199"}},
				Clients: true, Target: "sip:{number}@trunk", Numbers: []string{"1", "5"}, Delay: 1,
			}}

			call := moduletest.NewMediaCall()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			notes := &module.Notes{}
			done := make(chan error, 1)
			go func() { done <- a.Run(module.WithNotes(ctx, notes), call, nil) }()

			// The caller's modem logs in, with one wrong password first.
			m := dmodem.New(dmodem.Config{Modulation: pump.V22bis})
			defer m.Close()
			m.Dial()
			got := &buffer{}
			go got.fill(m)
			go drive(ctx, m, call)
			got.wait(t, "User: ")
			time.Sleep(3 * time.Second) // (the app drops data while it looks for V.42)
			m.Write([]byte(tc.user + "\r"))
			got.wait(t, "Password: ")
			m.Write([]byte("wrong\r"))
			got.wait(t, "Login incorrect")
			got.wait(t, "\r\nUser: ")
			m.Write([]byte(tc.user + "\r" + tc.password + "\r"))
			got.wait(t, "Hang up now. The PBX calls "+mask(tc.want))
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if call.Cause != causeNormal || notes.Modem().Reason != "dial-back" {
				t.Errorf("cause %d, note %+v", call.Cause, notes.Modem())
			}

			// The callback: the data side (cat) sends the data back.
			var far *buffer
			for end := time.Now().Add(10 * time.Second); far == nil && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				_, far = h.last()
			}
			if far == nil {
				t.Fatal("no callback")
			}
			far.wait(t, "hello") // the echo of cat
			if targets, _ := h.last(); len(targets) != 1 || targets[0] != "sip:"+tc.want+"@trunk" {
				t.Errorf("targets %q", targets)
			}
		})
	}
}

// TestDialBackLogin checks the log-in rules with no modem.
func TestDialBackLogin(t *testing.T) {
	a := &App{logins: &backHost{}, log: slog.New(slog.DiscardHandler)}
	d := &DialBack{
		Users:   map[string]DialBackUser{"alice": {Password: "secret", Number: "0099"}},
		Clients: true, Numbers: []string{"1"},
	}
	for _, tc := range []struct {
		user, password, want string
		ok                   bool
	}{
		{"alice", "secret", "", false}, // the number is not allowed
		{"alice", "pw", "", false},
		{"bob", "pw", "15550100", true},
		{"bob", "x", "", false},
	} {
		n, ok := a.checkLogin(context.Background(), d, tc.user, tc.password)
		if n != tc.want || ok != tc.ok {
			t.Errorf("%s/%s: %q %v", tc.user, tc.password, n, ok)
		}
	}
	if n, ok := (&App{}).checkLogin(context.Background(), d, "bob", "pw"); ok {
		t.Errorf("no directory: %q", n)
	}
}

// TestDialBackSettings checks the configuration and the route argument.
func TestDialBackSettings(t *testing.T) {
	a := &App{cfg: Config{Exec: "cat", DialBack: &DialBack{Clients: true}}}
	if _, _, err := a.settings(nil); err == nil {
		t.Error("dial-back with no switch must fail")
	}
	if cfg, _, err := a.settings([]string{"dialback=no"}); err != nil || cfg.DialBack != nil {
		t.Errorf("dialback=no: %+v %v", cfg.DialBack, err)
	}
	a.sw = &backHost{}
	if cfg, _, err := a.settings(nil); err != nil || cfg.DialBack == nil {
		t.Errorf("dial-back: %v", err)
	}
	a.cfg.DialBack.Target = "sip:trunk"
	if _, _, err := a.settings(nil); err == nil {
		t.Error("a target with no {number} must fail")
	}
	a.cfg.DialBack = &DialBack{}
	if _, _, err := a.settings(nil); err == nil {
		t.Error("no users and no clients must fail")
	}
	a.cfg.DialBack = nil
	if _, _, err := a.settings([]string{"dialback=yes"}); err == nil {
		t.Error("dialback=yes with no configuration must fail")
	}
}

// TestReadLine checks the line editing of the log-in.
func TestReadLine(t *testing.T) {
	echo := &bytes.Buffer{}
	rw := struct {
		io.Reader
		io.Writer
	}{strings.NewReader("ab\bc\x01\r\n"), echo}
	s, err := readLine(rw, true)
	if s != "ac" || err != nil {
		t.Errorf("%q %v", s, err)
	}
	if echo.String() != "ab\b \bc\r\n" {
		t.Errorf("echo %q", echo.String())
	}
	if mask("15550100") != "****0100" || mask("123") != "123" {
		t.Error(mask("15550100"))
	}
}
