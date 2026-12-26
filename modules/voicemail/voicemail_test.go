package voicemail

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
	vm "github.com/D-Modem/pbx/service/voicemail"
)

// speaker is a speech engine that records the texts and makes 20 ms of
// sound for each one.
type speaker struct {
	mu    sync.Mutex
	texts []string
}

func (s *speaker) Speak(_ context.Context, text string) ([]int16, error) {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	return make([]int16, 160), nil
}

// waitSaid waits until the app says a text that has sub.
func (s *speaker) waitSaid(t *testing.T, sub string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, x := range s.texts {
			if strings.Contains(x, sub) {
				s.texts = nil
				s.mu.Unlock()
				return
			}
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the app did not say %q", sub)
}

// setup makes a switch with a spool (boxes 201 and 202) and a speech
// engine, and loads an app.
//
//   - opts: change the switch before the app loads.
func setup(t *testing.T, id string, opts ...func(*core.Switch)) (module.App, *vm.Spool, *speaker) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	for _, o := range opts {
		o(sw)
	}
	sp := new(speaker)
	sw.SetSpeaker(sp)
	spool, err := vm.New(vm.Config{Dir: t.TempDir(), Boxes: map[string]vm.Box{"201": {}, "202": {}}}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	sw.SetVoicemail(spool)
	m, err := module.Load(id, sw.Host(id, nil))
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App), spool, sp
}

// talk sends audio to the app every 2 ms until stop closes.
func talk(c *moduletest.MediaCall, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Millisecond):
		}
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			f.Payload[i] = 0x20
		}
		if c.M.In.WriteFrame(context.Background(), f) != nil {
			return
		}
	}
}

// press sends one key as RFC 4733 end packets.
func press(c *moduletest.MediaCall, key byte) {
	code, _ := media.EventCode(key)
	f := media.NewFrame(media.G711u20, 0)
	f.Event, f.Timestamp = true, uint32(time.Now().UnixNano())
	f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
	c.M.In.WriteFrame(context.Background(), f)
}

// drain reads the sound of the app, so that it never waits.
func drain(c *moduletest.MediaCall) {
	go func() {
		for {
			f, err := c.M.Out.ReadFrame(context.Background())
			if err != nil {
				return
			}
			f.Release()
		}
	}()
}

// run runs an app and returns its result channel.
func run(a module.App, c module.Call, args ...string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), c, args) }()
	return done
}

// wait waits for the result of an app.
func wait(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the app did not return")
	}
}

// TestLeave leaves a message with the caller ID of the caller.
// events keeps the events of the switch.
type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) Event(kind string, data any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m, ok := data.(MessageEvent); ok {
		kind += " " + m.Mailbox + " " + m.From + " " + m.FromName
	}
	e.list = append(e.list, kind)
}

func TestLeave(t *testing.T) {
	ev := new(events)
	a, spool, sp := setup(t, "app.voicemail", func(sw *core.Switch) { sw.SetEvents(ev) })
	c := moduletest.NewMediaCall()
	c.From = &guard.Caller{User: "202", Name: "Bob"}
	drain(c)
	done := run(a, c, "201")
	sp.waitSaid(t, "extension 2, 0, 1 is not available")
	stop := make(chan struct{})
	go talk(c, stop)
	time.Sleep(1200 * time.Millisecond)
	close(stop)
	press(c, '#')
	sp.waitSaid(t, "Your message is saved")
	wait(t, done)
	ms, err := spool.Messages("201")
	if err != nil || len(ms) != 1 || ms[0].From != "202" || ms[0].FromName != "Bob" || ms[0].Duration < time.Second {
		t.Fatalf("messages: %+v %v", ms, err)
	}
	if c.Cause != 16 {
		t.Fatalf("cause %d", c.Cause)
	}
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if len(ev.list) != 1 || ev.list[0] != "voicemail.message 201 202 Bob" {
		t.Errorf("events %q", ev.list)
	}
}

// TestLeaveHangUp keeps a message when the caller hangs up, and refuses
// a box that does not exist.
func TestLeaveHangUp(t *testing.T) {
	a, spool, sp := setup(t, "app.voicemail")
	c := moduletest.NewMediaCall()
	drain(c)
	done := run(a, c, "202")
	sp.waitSaid(t, "not available")
	stop := make(chan struct{})
	go talk(c, stop)
	time.Sleep(1200 * time.Millisecond)
	close(stop)
	c.M.In.Close() // the caller hangs up
	wait(t, done)
	if n, _ := spool.Counts("202"); n != 1 {
		t.Fatalf("%d new messages", n)
	}

	c2 := moduletest.NewMediaCall()
	wait(t, run(a, c2, "999"))
	if c2.Cause != causeUnallocated {
		t.Fatalf("cause %d for a box that does not exist", c2.Cause)
	}
}

// TestListen listens to a message, deletes it, and checks that only
// the owner can open the box.
func TestListen(t *testing.T) {
	a, spool, sp := setup(t, "app.vmmain")
	ctx := context.Background()
	if err := spool.Save(ctx, "201", module.VoicemailMessage{From: "202", Time: time.Now()}, make([]int16, 800)); err != nil {
		t.Fatal(err)
	}

	other := moduletest.NewMediaCall()
	other.From = &guard.Caller{Authenticated: true, User: "202"}
	wait(t, run(a, other, "201"))
	if other.Cause != causeRejected {
		t.Fatalf("user 202 opened box 201: cause %d", other.Cause)
	}

	c := moduletest.NewMediaCall()
	c.From = &guard.Caller{Authenticated: true, User: "201"}
	drain(c)
	done := run(a, c)
	sp.waitSaid(t, "You have 1 new message and 0 old messages")
	sp.waitSaid(t, "Press 5 to repeat")
	if n, o := spool.Counts("201"); n != 0 || o != 1 {
		t.Fatalf("after play: %d new, %d old", n, o)
	}
	press(c, '7')
	sp.waitSaid(t, "Message deleted")
	sp.waitSaid(t, "No more messages")
	press(c, '#')
	sp.waitSaid(t, "Goodbye")
	wait(t, done)
	if n, o := spool.Counts("201"); n+o != 0 {
		t.Fatal("the message was not deleted")
	}
}

// TestGreeting records a greeting from app.vmmain and checks that
// app.voicemail plays it in place of the spoken greeting.
func TestGreeting(t *testing.T) {
	a, spool, sp := setup(t, "app.vmmain")
	c := moduletest.NewMediaCall()
	c.From = &guard.Caller{Authenticated: true, User: "202"}
	drain(c)
	done := run(a, c)
	sp.waitSaid(t, "No more messages")
	press(c, '0')
	sp.waitSaid(t, "Record your greeting")
	stop := make(chan struct{})
	go talk(c, stop)
	time.Sleep(time.Second)
	close(stop)
	press(c, '#')
	sp.waitSaid(t, "Press 1 to keep")
	press(c, '1')
	sp.waitSaid(t, "Your greeting is saved")
	sp.waitSaid(t, "No more messages")
	press(c, '#')
	wait(t, done)
	if g := spool.Greeting("202"); len(g) < 4000 {
		t.Fatalf("greeting: %d samples", len(g))
	}
}

// faxCall is a call that can ask for T.38.
type faxCall struct {
	*moduletest.MediaCall
	t38 chan module.T38Switch
}

func (c *faxCall) T38Switches() <-chan module.T38Switch { return c.t38 }
func (c *faxCall) SwitchT38(context.Context, module.T38Params) (module.T38Params, error) {
	return module.T38Params{}, errors.New("no T.38")
}
func (c *faxCall) FaxMedia() media.PacketEndpoint { return nil }

// setupFax loads app.voicemail with fax detection to the context "fax".
func setupFax(t *testing.T) (module.App, *vm.Spool, *speaker) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sp := new(speaker)
	sw.SetSpeaker(sp)
	spool, err := vm.New(vm.Config{Dir: t.TempDir(), Boxes: map[string]vm.Box{"201": {}}}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	sw.SetVoicemail(spool)
	m, err := module.Load("app.voicemail", sw.Host("app.voicemail", func(v any) error { return json.Unmarshal([]byte(`{"fax": "fax"}`), v) }))
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App), spool, sp
}

// sendCNG sends the calling tone of a fax: 0.5 s of 1100 Hz, then 3 s
// of silence, until stop closes.
func sendCNG(c *moduletest.MediaCall, stop <-chan struct{}) {
	amp := tone.Amplitude(-15)
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Millisecond):
		}
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			v := 0.0
			if n%175 < 25 {
				v = amp * math.Sin(2*math.Pi*tone.FaxCNG*float64(n*160+i)/8000)
			}
			f.Payload[i] = g711.EncodeULaw(int16(v))
		}
		if c.M.In.WriteFrame(context.Background(), f) != nil {
			return
		}
	}
}

// TestLeaveFax sends a fax caller to the fax context during the
// greeting, with no message, and a T.38 request too.
func TestLeaveFax(t *testing.T) {
	a, spool, sp := setupFax(t)
	c := moduletest.NewMediaCall()
	drain(c)
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), c, []string{"201"}) }()
	sp.waitSaid(t, "is not available")
	stop := make(chan struct{})
	defer close(stop)
	go sendCNG(c, stop)
	select {
	case err := <-done:
		var g *module.Goto
		if !errors.As(err, &g) || g.Context != "fax" || g.Exten != "201" {
			t.Fatalf("result %v, want goto fax,201", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no fax detection")
	}
	if ms, _ := spool.Messages("201"); len(ms) != 0 {
		t.Errorf("a fax left %d messages", len(ms))
	}

	fc := &faxCall{MediaCall: moduletest.NewMediaCall(), t38: make(chan module.T38Switch, 1)}
	drain(fc.MediaCall)
	go func() { done <- a.Run(context.Background(), fc, []string{"201"}) }()
	refused := make(chan bool, 1)
	fc.t38 <- module.T38Switch{Reply: func(_ module.T38Params, ok bool) { refused <- !ok }}
	select {
	case err := <-done:
		var g *module.Goto
		if !errors.As(err, &g) || g.Context != "fax" {
			t.Fatalf("T.38: result %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("T.38: no fax detection")
	}
	if !<-refused {
		t.Error("the T.38 request was accepted")
	}
}

// sendSilence sends silent frames every 2 ms until stop closes.
func sendSilence(c *moduletest.MediaCall, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Millisecond):
		}
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			f.Payload[i] = 0xFF // mu-law zero
		}
		if c.M.In.WriteFrame(context.Background(), f) != nil {
			return
		}
	}
}

// TestLeaveFaxSilence sends a silent caller after the beep to the fax
// context: a fax that a person started by hand.
func TestLeaveFaxSilence(t *testing.T) {
	a, spool, _ := setupFax(t)
	c := moduletest.NewMediaCall()
	drain(c)
	stop := make(chan struct{})
	defer close(stop)
	go sendSilence(c, stop)
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), c, []string{"201"}) }()
	select {
	case err := <-done:
		var g *module.Goto
		if !errors.As(err, &g) || g.Context != "fax" || g.Exten != "201" {
			t.Fatalf("result %v, want goto fax,201", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no fax after the silence")
	}
	if ms, _ := spool.Messages("201"); len(ms) != 0 {
		t.Errorf("%d messages", len(ms))
	}
}

// screenCall is a test call with a display, as an ADSI phone.
type screenCall struct {
	*moduletest.MediaCall
	shown chan []string
}

func (c *screenCall) ShowText(_ context.Context, lines []string) error {
	c.shown <- lines
	return nil
}

// TestListenScreen checks that a phone with a display gets the counts.
func TestListenScreen(t *testing.T) {
	a, spool, sp := setup(t, "app.vmmain")
	if err := spool.Save(context.Background(), "201", module.VoicemailMessage{From: "202", Time: time.Now()}, make([]int16, 800)); err != nil {
		t.Fatal(err)
	}
	c := &screenCall{MediaCall: moduletest.NewMediaCall(), shown: make(chan []string, 1)}
	c.From = &guard.Caller{Authenticated: true, User: "201"}
	drain(c.MediaCall)
	done := run(a, c)
	select {
	case lines := <-c.shown:
		if !slices.Equal(lines, []string{"Voicemail 201", "1 new, 0 old"}) {
			t.Errorf("lines %q", lines)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no text")
	}
	sp.waitSaid(t, "You have 1 new message")
	sp.waitSaid(t, "Press 5 to repeat")
	press(c.MediaCall, '#')
	wait(t, done)
}
