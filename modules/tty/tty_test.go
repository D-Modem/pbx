package tty

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// phones is a "sip" channel that records the text messages to phones.
type phones struct {
	got  chan module.Text
	fail bool // SendText fails: the phone is not registered
}

func (*phones) ModuleInfo() module.Info { return module.Info{ID: "channel.fake"} }
func (*phones) Scheme() string          { return "sip" }
func (*phones) Dial(context.Context, string, module.DialOptions) (module.Leg, error) {
	return nil, &module.DialError{Cause: 34}
}
func (p *phones) SendText(_ context.Context, target string, t module.Text) error {
	if p.fail {
		return module.ErrNoText
	}
	t.To = target + " " + t.To
	p.got <- t
	return nil
}

// setup loads app.tty on a switch with the fake phones.
func setup(t *testing.T, ph *phones) (*App, *core.Switch) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sw.AddChannel(ph)
	raw, _ := json.Marshal(Config{Idle: 1})
	m, err := module.Load("app.tty", sw.Host("app.tty", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		t.Fatal(err)
	}
	return m.(*App), sw
}

// typeText writes the TTY sound of text to the pipe, as mu-law frames.
func typeText(p *media.Pipe, text string) {
	sound := baudot.NewEncoder().Encode(text)
	for len(sound) > 0 {
		n := min(160, len(sound))
		f := media.NewFrame(media.G711u20, 160)
		for i := range 160 {
			var s int16
			if i < n {
				s = sound[i]
			}
			f.Payload[i] = g711.EncodeULaw(s)
		}
		p.WriteFrame(context.Background(), f)
		sound = sound[n:]
	}
}

// hear decodes what the TTY gets until it has want, or fails after 10 s.
func hear(t *testing.T, p *media.Pipe, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := baudot.NewDecoder()
	var got []byte
	pcm := make([]int16, 160)
	for !strings.Contains(string(got), want) {
		f, err := p.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("the TTY got %q, want %q", got, want)
		}
		for i, b := range f.Payload {
			pcm[i] = g711.DecodeULaw(b)
		}
		got = d.Write(pcm[:len(f.Payload)], got)
		f.Release()
	}
}

// next returns the next message to the phone, or fails after 5 s.
func next(t *testing.T, ph *phones) module.Text {
	t.Helper()
	select {
	case m := <-ph.got:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message to the phone")
		return module.Text{}
	}
}

// TestRelay types on the TTY, replies from the phone, and hangs up.
func TestRelay(t *testing.T) {
	ph := &phones{got: make(chan module.Text, 8)}
	a, sw := setup(t, ph)
	call := moduletest.NewMediaCall()
	call.From = &guard.Caller{User: "+15551234567", Trunk: "pstn"}
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), call, []string{"sip:201"}) }()

	hello := next(t, ph)
	if !strings.HasPrefix(hello.From, "tty-") || hello.To != "sip:201 201" || hello.Name != "TTY +15551234567" || !strings.Contains(hello.Body, "+15551234567") {
		t.Fatalf("hello %+v", hello)
	}
	hear(t, call.M.Out, "CONNECTED TO 201. GA")
	time.Sleep(2 * echoGuard) // the decoder skips the echo of the greeting

	// The caller types a line, then a text with no line end.
	typeText(call.M.In, "HELLO, I NEED HELP\n")
	if m := next(t, ph); m.Body != "HELLO, I NEED HELP" {
		t.Errorf("line: %+v", m)
	}
	typeText(call.M.In, "MY NUMBER IS 555-1234 GA")
	if m := next(t, ph); m.Body != "MY NUMBER IS 555-1234 GA" {
		t.Errorf("after idle: %+v", m)
	}

	// The user replies; another user cannot type to the caller.
	if !sw.TakeText(hello.From, module.Text{From: "202", Body: "not me"}) || !sw.TakeText(hello.From, module.Text{From: "201", Body: "Sure, one moment GA"}) {
		t.Fatal("no inbox")
	}
	hear(t, call.M.Out, "SURE, ONE MOMENT GA")

	call.M.In.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not end")
	}
	if m := next(t, ph); m.Body != textBye {
		t.Errorf("bye: %+v", m)
	}
	if sw.TakeText(hello.From, module.Text{From: "201"}) {
		t.Error("the inbox stays after the call")
	}
}

// TestNoPhone checks a phone that does not take text: the caller reads
// why, and the call ends.
func TestNoPhone(t *testing.T) {
	a, _ := setup(t, &phones{fail: true})
	call := moduletest.NewMediaCall()
	if err := a.Run(context.Background(), call, []string{"sip:201"}); err != nil || call.Cause != causeNormal {
		t.Fatalf("err %v, cause %d", err, call.Cause)
	}
	hear(t, call.M.Out, "CANNOT TAKE TEXT NOW")
	if err := a.Run(context.Background(), moduletest.NewMediaCall(), []string{"201"}); err == nil {
		t.Error("no error for a bad argument")
	}
}

// rttCall is a call with real-time text: in gives the text that the
// caller types, and out gets the text to the caller.
type rttCall struct {
	*moduletest.MediaCall
	in, out  chan string
	accepted bool
}

func (c *rttCall) RTTOffered() bool { return true }
func (c *rttCall) AcceptRTT() error { c.accepted = true; return nil }

// RTTMedia returns the text after AcceptRTT.
func (c *rttCall) RTTMedia() media.TextEndpoint {
	if !c.accepted {
		return nil
	}
	return c
}

// ReadText gives the next text of in, and ErrClosed when in closes.
func (c *rttCall) ReadText(ctx context.Context) (string, error) {
	select {
	case s, ok := <-c.in:
		if !ok {
			return "", media.ErrClosed
		}
		return s, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// WriteText keeps the text in out.
func (c *rttCall) WriteText(_ context.Context, s string) error {
	c.out <- s
	return nil
}

// TestRelayRTT relays a caller with real-time text: the erase
// characters change the line, and the replies go as text.
func TestRelayRTT(t *testing.T) {
	ph := &phones{got: make(chan module.Text, 8)}
	a, sw := setup(t, ph)
	call := &rttCall{MediaCall: moduletest.NewMediaCall(), in: make(chan string, 8), out: make(chan string, 8)}
	call.From = &guard.Caller{User: "+15551234567", Trunk: "pstn"}
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), call, []string{"sip:201"}) }()

	hello := next(t, ph)
	if got := <-call.out; got != "CONNECTED TO 201. GA\u2028" {
		t.Fatalf("greeting %q", got)
	}
	call.in <- "Helo"
	call.in <- "\blo there\u2028"
	if m := next(t, ph); m.Body != "Hello there" {
		t.Errorf("line: %+v", m)
	}
	if !sw.TakeText(hello.From, module.Text{From: "201", Body: "Hi, how can I help?"}) {
		t.Fatal("no inbox")
	}
	if got := <-call.out; got != "Hi, how can I help?\u2028" {
		t.Errorf("reply %q", got)
	}
	close(call.in)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not end")
	}
	if m := next(t, ph); m.Body != textBye {
		t.Errorf("bye: %+v", m)
	}
}

// TestAppendTyped checks the erase character on the line of a caller.
func TestAppendTyped(t *testing.T) {
	got := appendTyped([]byte("ab"), []byte("é\b\bxy\b"))
	if string(got) != "ax" {
		t.Errorf("got %q", got)
	}
}
