package dial

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// TestRecordOption records a bridge, and checks that the call record
// gets the file and the target that answered.
func TestRecordOption(t *testing.T) {
	dir := t.TempDir()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	leg := newLeg("b-leg")
	sw.AddChannel(&fakeChannel{targets: map[string]behaviour{"sip:202": answerAfter(0, leg)}})
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error {
		v.(*Config).RecordDir = dir
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)

	notes := &module.Notes{}
	ctx := module.WithDialled(module.WithNotes(context.Background(), notes), "202")
	call := newCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"sip:202", "nocn", "record"}) }()
	waitAnswer(t, call)
	for range 10 {
		f := media.NewFrame(media.G711u20, 160)
		call.pipe.WriteFrame(ctx, f)
		time.Sleep(20 * time.Millisecond)
	}
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	peer, path := notes.Get()
	if peer != "sip:202" {
		t.Errorf("peer %q", peer)
	}
	if !strings.HasPrefix(path, dir+"/") || !strings.HasSuffix(path, "-test-202-test.wav") {
		t.Fatalf("recording %q", path)
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() <= 44 {
		t.Fatalf("recording file: %v %v", st, err)
	}
}

// TestSafeName checks that a file name part keeps only safe characters.
func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"201": "201", "../../etc/passwd": "etcpasswd", "": "x", "+1555 123": "+1555123",
		strings.Repeat("9", 40): strings.Repeat("9", 32),
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestKeyTap checks the key sequence: in order, with a short gap, and
// not twice for the repeated end packets of one key.
func TestKeyTap(t *testing.T) {
	got := make(chan struct{}, 4)
	p := media.NewPipe(media.G711u20, 16)
	tap := newKeyTap(p, "*1", got)
	read := func(n int) {
		for range n {
			f, err := tap.ReadFrame(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			f.Release()
		}
	}
	key(p, '*', 100)
	key(p, '1', 200)
	read(6)
	key(p, '1', 300) // "1" alone is not the sequence
	read(3)
	if len(got) != 1 {
		t.Fatalf("%d signals, want 1", len(got))
	}
	tap.key('*', time.Now().Add(-time.Minute))
	tap.key('1', time.Now()) // too late after "*"
	if len(got) != 1 {
		t.Fatalf("%d signals after a long gap, want 1", len(got))
	}
}

// TestParseRecKeys checks the values of the option "reckeys".
func TestParseRecKeys(t *testing.T) {
	for v, want := range map[string]int{"": recKeysBoth, "both": recKeysBoth, "caller": recKeysCaller, "called": recKeysCalled, "x": recKeysNone} {
		if got := parseRecKeys(v); got != want {
			t.Errorf("parseRecKeys(%q) = %d, want %d", v, got, want)
		}
	}
}

// TestRecordKeys checks that the record keys start a recording during a
// call.
func TestRecordKeys(t *testing.T) {
	dir := t.TempDir()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	leg := newLeg("b-leg")
	sw.AddChannel(&fakeChannel{targets: map[string]behaviour{"sip:202": answerAfter(0, leg)}})
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error {
		v.(*Config).RecordDir = dir
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	notes := &module.Notes{}
	ctx := module.WithDialled(module.WithNotes(context.Background(), notes), "202")
	call := newCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"sip:202", "nocn", "reckeys=caller"}) }()
	waitAnswer(t, call)
	time.Sleep(50 * time.Millisecond)
	if _, path := notes.Get(); path != "" {
		t.Fatalf("a recording before the keys: %q", path)
	}
	// One end packet for each key: the test pipes send the frames
	// round, and three packets for each key would fill them.
	for i, d := range []byte("*1") {
		code, _ := media.EventCode(d)
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp = true, uint32(1000*(i+1))
		f.Payload = media.Event{Code: code, End: true, Duration: 800}.Append(f.Payload[:0])
		call.pipe.WriteFrame(ctx, f)
	}
	waitFor(t, "recording", func() bool { _, path := notes.Get(); return path != "" })
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if _, path := notes.Get(); !strings.HasPrefix(path, dir+"/") {
		t.Fatalf("recording %q", path)
	}
}

// srsChannel is a fake channel with a recording server.
type srsChannel struct {
	*fakeChannel
	meta chan module.RecordingMeta
	sess *fakeSRSSession
}

func (c *srsChannel) RecordSession(_ context.Context, m module.RecordingMeta) (module.RecordingSession, error) {
	c.meta <- m
	return c.sess, nil
}

// fakeSRSSession counts the frames of each side.
type fakeSRSSession struct {
	mu     sync.Mutex
	frames [2]int
	closed bool
}

func (s *fakeSRSSession) Tap(ep media.Endpoint, side int) media.Endpoint {
	return &countTap{Endpoint: ep, s: s, side: side}
}

func (s *fakeSRSSession) Close() { s.mu.Lock(); s.closed = true; s.mu.Unlock() }

type countTap struct {
	media.Endpoint
	s    *fakeSRSSession
	side int
}

func (t *countTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err == nil {
		t.s.mu.Lock()
		t.s.frames[t.side]++
		t.s.mu.Unlock()
	}
	return f, err
}

// TestSIPRECOption checks that the option "siprec" sends the bridge to
// the recording server, and ends the session with the call.
func TestSIPRECOption(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	leg := newLeg("b-leg")
	ch := &srsChannel{fakeChannel: &fakeChannel{targets: map[string]behaviour{"sip:202": answerAfter(0, leg)}},
		meta: make(chan module.RecordingMeta, 1), sess: &fakeSRSSession{}}
	sw.AddChannel(ch)
	m, err := module.Load("app.dial", sw.Host("app.dial", nil))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	ctx := module.WithDialled(context.Background(), "202")
	call := newCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"sip:202", "nocn", "siprec"}) }()
	waitAnswer(t, call)
	for range 10 {
		call.pipe.WriteFrame(ctx, media.NewFrame(media.G711u20, 160))
		time.Sleep(20 * time.Millisecond)
	}
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if got := <-ch.meta; got.To != "202" || got.From != "test" {
		t.Errorf("meta %+v", got)
	}
	s := ch.sess
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frames[0] == 0 || !s.closed {
		t.Errorf("session %+v", s)
	}
}
