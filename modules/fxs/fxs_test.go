package fxs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/callerid"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/service/guard"
)

// callerGuard returns a caller with a name.
func callerGuard(name string) guard.Caller { return guard.Caller{Name: name} }

// fakePort is an analog port with a phone that the test controls. It
// gives 20 ms of phone audio each 20 ms, and keeps the audio that the
// line plays.
type fakePort struct {
	events chan dahdi.Event
	closed chan struct{}

	mu      sync.Mutex
	hooks   []dahdi.HookOp
	cadence []time.Duration
	xfer    int
	vmwi    []int
	heard   []byte  // all the audio that the line played
	speak   []int16 // the audio that the phone sends next
}

// newFakePort makes a port with an idle phone.
func newFakePort() *fakePort {
	return &fakePort{events: make(chan dahdi.Event, 16), closed: make(chan struct{})}
}

func (p *fakePort) Format() media.Format       { return media.G711u20 }
func (p *fakePort) Events() <-chan dahdi.Event { return p.events }

// ReadFrame gives the next 20 ms of the phone: its audio, or silence.
func (p *fakePort) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case <-time.After(20 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.closed:
		return nil, media.ErrClosed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pcm := make([]int16, 160)
	n := copy(pcm, p.speak)
	p.speak = p.speak[n:]
	f := media.NewFrame(media.G711u20, 160)
	g711.EncodeTo(f.Payload, pcm, media.CodecPCMU)
	return f, nil
}

// WriteFrame keeps the audio.
func (p *fakePort) WriteFrame(_ context.Context, f *media.Frame) error {
	p.mu.Lock()
	p.heard = append(p.heard, f.Payload...)
	p.mu.Unlock()
	f.Release()
	return nil
}

func (p *fakePort) Hook(op dahdi.HookOp) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hooks = append(p.hooks, op)
	return nil
}

func (p *fakePort) SetCadence(c []time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cadence = c
	return nil
}

func (p *fakePort) OnHookTransfer(d time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.xfer++
	return nil
}

func (p *fakePort) SetVMWI(n int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.vmwi = append(p.vmwi, n)
	return nil
}

func (p *fakePort) Close() error { return nil }

// press makes the phone send DTMF keys: 80 ms each, 80 ms apart.
func (p *fakePort) press(keys string) {
	var pcm []int16
	for _, k := range []byte(keys) {
		rows, cols := []float64{697, 770, 852, 941}, []float64{1209, 1336, 1477, 1633}
		grid := "123A456B789C*0#D"
		i := bytes.IndexByte([]byte(grid), k)
		t := tone.Tone{Freqs: []float64{rows[i/4], cols[i%4]}, Level: -10, On: 80 * time.Millisecond,
			Off: 80 * time.Millisecond, Count: 1}
		buf := make([]int16, 1280)
		pcm = append(pcm, buf[:t.Source().Read(buf)]...)
	}
	p.mu.Lock()
	p.speak = append(p.speak, pcm...)
	p.mu.Unlock()
}

// heardBytes returns a copy of the audio that the phone got, and
// forgets it.
func (p *fakePort) heardBytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.heard
	p.heard = nil
	return b
}

// hookOps returns the hook operations until now.
func (p *fakePort) hookOps() []dahdi.HookOp {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.hooks)
}

// fakeRouter gives each call of a phone to the test.
type fakeRouter struct {
	calls chan routed
}

// routed is a call that the router got. The route ends when release
// closes or the call ends.
type routed struct {
	call    module.Call
	dest    string
	release chan error
}

func (r *fakeRouter) Route(ctx context.Context, call module.Call, dest string) error {
	rel := make(chan error, 1)
	r.calls <- routed{call: call, dest: dest, release: rel}
	select {
	case err := <-rel:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// setup makes a channel with one line on a fake port and starts it.
func setup(t *testing.T, lc LineConfig) (*Channel, *fakePort, *fakeRouter) {
	t.Helper()
	p := newFakePort()
	c, err := newChannel(Config{Lines: []LineConfig{lc}}, slog.New(slog.DiscardHandler),
		func(LineConfig, bool, *slog.Logger) (port, error) { return p, nil })
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{calls: make(chan routed, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "receive", func() bool { x, _ := c.routerCtx(); return x != nil })
	return c, p, r
}

// waitFor waits until cond is true, for at most 5 seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

// encoded returns the µ-law bytes of samples, as the line plays them.
func encoded(pcm []int16) []byte {
	b := make([]byte, len(pcm))
	g711.EncodeTo(b, pcm, media.CodecPCMU)
	return b
}

// TestCallFromPhone dials a number with DTMF keys and checks the call,
// the disconnect and the reorder tone.
func TestCallFromPhone(t *testing.T) {
	c, p, r := setup(t, LineConfig{Name: "lobby", Channel: 1, User: "201", Context: "lobby-phones"})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	waitFor(t, "dial tone", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= 800 })
	if !c.InCall("201") {
		t.Error("the line must be in use")
	}
	p.press("600#")
	var rt routed
	select {
	case rt = <-r.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("no call")
	}
	if rt.dest != "600" {
		t.Errorf("dest %q", rt.dest)
	}
	if cl := rt.call.Caller(); cl.User != "201" || cl.Context != "lobby-phones" || !cl.Authenticated {
		t.Errorf("caller %+v", cl)
	}
	// The phone talks: its audio comes to the call.
	f, err := rt.call.Media().ReadFrame(context.Background())
	if err != nil || len(f.Payload) != 160 {
		t.Fatalf("read: %v", err)
	}
	f.Release()
	// The far end hangs up busy: disconnect, then the busy tone.
	rt.release <- &module.DialError{Cause: 17}
	waitFor(t, "disconnect", func() bool { return slices.Contains(p.hookOps(), dahdi.HookOnHook) })
	p.heardBytes()
	busy := make([]int16, 4000)
	tone.Busy.Source().Read(busy)
	waitFor(t, "busy tone", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= 400 })
	if !bytes.Contains(encoded(busy), p.heardBytes()[:160]) {
		t.Error("the phone must hear the busy tone")
	}
	p.events <- dahdi.Event{Kind: dahdi.EventOnHook}
	waitFor(t, "idle", func() bool { return !c.InCall("201") })
}

// TestRotaryDial dials with pulse digits and the digit timeout.
func TestRotaryDial(t *testing.T) {
	_, p, r := setup(t, LineConfig{Name: "rotary", Channel: 2, NextDigit: 1})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	p.events <- dahdi.Event{Kind: dahdi.EventPulse, Digit: '4'}
	p.events <- dahdi.Event{Kind: dahdi.EventPulse, Digit: '1'}
	select {
	case rt := <-r.calls:
		if rt.dest != "41" || rt.call.Caller().User != "rotary" || rt.call.Caller().Context != "" {
			t.Errorf("dest %q caller %+v", rt.dest, rt.call.Caller())
		}
		rt.release <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("no call")
	}
}

// TestDigitMapStartsAtOnce checks that a complete number starts with no
// timeout.
func TestDigitMapStartsAtOnce(t *testing.T) {
	_, p, r := setup(t, LineConfig{Name: "a", Channel: 1, DigitMap: []string{"_2XX"}, NextDigit: 30})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	p.press("202")
	select {
	case rt := <-r.calls:
		if rt.dest != "202" {
			t.Errorf("dest %q", rt.dest)
		}
		rt.release <- nil
	case <-time.After(3 * time.Second):
		t.Fatal("the digit map must start the call")
	}
}

// TestRingWithCallerID rings the phone with a distinctive ring, checks
// the Type I caller ID in the ring pause and answers.
func TestRingWithCallerID(t *testing.T) {
	c, p, _ := setup(t, LineConfig{Name: "lobby", Channel: 1, User: "201", Cadence: []int{100, 300}})
	type result struct {
		leg module.Leg
		err error
	}
	res := make(chan result, 1)
	go func() {
		leg, err := c.Dial(context.Background(), "fxs:201", module.DialOptions{From: "5550100",
			Caller: callerGuard("Ada Lovelace")})
		res <- result{leg, err}
	}()
	waitFor(t, "ring", func() bool { return slices.Contains(p.hookOps(), dahdi.HookRing) })
	p.mu.Lock()
	cad := p.cadence
	p.mu.Unlock()
	if !slices.Equal(cad, ms(100, 300)) {
		t.Errorf("cadence %v", cad)
	}
	// The caller ID plays 600 ms after the ring starts.
	msgLen := len(callerid.Info{Number: "5550100", Name: "Ada Lovelace"}.MDMF())
	n := callerid.Samples(callerid.SeizureBits, callerid.OnHookMarks, msgLen)
	waitFor(t, "caller ID", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= n })
	heard := p.heardBytes()
	p.mu.Lock()
	xfer := p.xfer
	p.mu.Unlock()
	if xfer != 1 {
		t.Errorf("%d on hook transfers", xfer)
	}
	// The date and time change: compare the number and the name.
	want := callerid.Bell202.Modulate(nil, callerid.SeizureBits, callerid.OnHookMarks,
		callerid.Info{Time: time.Now(), Number: "5550100", Name: "Ada Lovelace"}.MDMF())
	if !bytes.Equal(heard[:2000], encoded(want[:2000])) {
		t.Error("the phone must get the channel seizure")
	}
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	f, err := r.leg.Media().ReadFrame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
	r.leg.Hangup(context.Background(), 16)
	waitFor(t, "disconnect", func() bool { return slices.Contains(p.hookOps(), dahdi.HookOnHook) })
}

// TestRingDistinctiveAndCancel checks the cadence of Alert-Info and a
// caller that gives up.
func TestRingDistinctiveAndCancel(t *testing.T) {
	c, p, _ := setup(t, LineConfig{Name: "fax", Channel: 3, CallerID: "off"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := c.Dial(ctx, "fxs:fax", module.DialOptions{Alert: "<http://127.0.0.1/Bellcore-dr3>;info=Bellcore-dr3"})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 19 {
		t.Errorf("err %v", err)
	}
	waitFor(t, "ring off", func() bool { return slices.Contains(p.hookOps(), dahdi.HookRingOff) })
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.cadence, cadences["dr3"]) {
		t.Errorf("cadence %v", p.cadence)
	}
	if p.xfer != 0 {
		t.Error("no caller ID with callerid off")
	}
}

// TestCallWaiting rings a phone that has a call: the phone hears the
// beep and the CAS, answers with 'D', gets the Type II caller ID, and
// changes between the calls with the hook flash.
func TestCallWaiting(t *testing.T) {
	c, p, r := setup(t, LineConfig{Name: "lobby", Channel: 1, User: "201", DigitMap: []string{"_6XX"}})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	p.press("600")
	first := <-r.calls
	first.call.Answer(context.Background())
	p.heardBytes()

	second := make(chan module.Leg, 1)
	go func() {
		leg, err := c.Dial(context.Background(), "fxs:201", module.DialOptions{From: "5550123"})
		if err != nil {
			t.Error(err)
		}
		second <- leg
	}()
	sound := append(append(callerid.SAS(), make([]int16, 80)...), callerid.CAS()...)
	waitFor(t, "SAS and CAS", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= len(sound) })
	if got := p.heardBytes(); !bytes.Equal(got[:len(sound)], encoded(sound)) {
		t.Error("the phone must hear SAS and CAS")
	}
	p.press("D")
	n := callerid.Samples(0, callerid.OffHookMarks, len(callerid.Info{Number: "5550123"}.MDMF()))
	waitFor(t, "Type II caller ID", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= n })

	// The flash takes the second call.
	p.events <- dahdi.Event{Kind: dahdi.EventFlash}
	var leg module.Leg
	select {
	case leg = <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("the flash must answer the waiting call")
	}
	l := c.lines[0]
	waitFor(t, "second call active", func() bool { return l.active.Load() == leg.(*session) })
	// The second flash goes back to the first call.
	p.events <- dahdi.Event{Kind: dahdi.EventFlash}
	waitFor(t, "first call active", func() bool { return l.active.Load() == first.call.(*inCall).session })
	// On hook ends the first call, and the held call rings the phone.
	p.events <- dahdi.Event{Kind: dahdi.EventOnHook}
	waitFor(t, "recall", func() bool {
		ops := p.hookOps()
		return len(ops) > 0 && ops[len(ops)-1] == dahdi.HookRing
	})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	waitFor(t, "recall answered", func() bool { return l.active.Load() == leg.(*session) })
}

// TestFlashEvent checks that a flash in a call with no waiting call
// goes to the far end as RFC 4733 event 16.
func TestFlashEvent(t *testing.T) {
	_, p, r := setup(t, LineConfig{Name: "a", Channel: 1, DigitMap: []string{"_1"}})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	p.press("1")
	rt := <-r.calls
	p.events <- dahdi.Event{Kind: dahdi.EventFlash}
	for {
		f, err := rt.call.Media().ReadFrame(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if f.Event {
			if e, _ := media.ParseEvent(f.Payload); e.Code != eventFlash {
				t.Errorf("event %d", e.Code)
			}
			f.Release()
			return
		}
		f.Release()
	}
}

// TestBusyWithoutCallWaiting checks cause 17 for a busy line.
func TestBusyWithoutCallWaiting(t *testing.T) {
	no := false
	c, p, _ := setup(t, LineConfig{Name: "a", Channel: 1, CallWaiting: &no})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	waitFor(t, "in use", func() bool { return c.InCall("a") })
	_, err := c.Dial(context.Background(), "fxs:a", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 17 {
		t.Errorf("err %v", err)
	}
}

// TestMessageWaiting checks the lamp and the data message.
func TestMessageWaiting(t *testing.T) {
	c, p, _ := setup(t, LineConfig{Name: "a", Channel: 1, User: "201", MWI: "both"})
	// The first state goes at start: the lamp off and, after the
	// delay, the data "off".
	c.SetMessageWaiting("201", 2, 1)
	waitFor(t, "lamp", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return slices.Contains(p.vmwi, 2) })
	want := callerid.Bell202.Modulate(nil, callerid.SeizureBits, callerid.OnHookMarks, callerid.MWI(true))
	waitFor(t, "MWI data", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return bytes.Contains(p.heard, encoded(want))
	})
	waitFor(t, "idle", func() bool { return !c.InCall("201") })
}

// TestConfig checks the errors of the configuration.
func TestConfig(t *testing.T) {
	for _, lc := range []LineConfig{
		{Name: "", Channel: 1},
		{Name: "a@b", Channel: 1},
		{Name: "a"},
		{Name: "a", Channel: 1, Law: "x"},
		{Name: "a", Channel: 1, CallerID: "dtmf"},
		{Name: "a", Channel: 1, MWI: "neon"},
		{Name: "a", Channel: 1, Cadence: []int{1000}},
		{Name: "a", Channel: 1, Cadence: []int{10, 100}},
		{Name: "a", Channel: 1, DigitMap: []string{"_"}},
	} {
		if _, err := New(Config{Lines: []LineConfig{lc}}, nil); err == nil {
			t.Errorf("%+v must fail", lc)
		}
	}
	if _, err := New(Config{Lines: []LineConfig{{Name: "a", Channel: 1}, {Name: "a", Channel: 2}}}, nil); err == nil {
		t.Error("a name twice must fail")
	}
	c, err := New(Config{Lines: []LineConfig{{Name: "a", Channel: 1, Law: "alaw"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.lines[0].fsk != &callerid.V23 {
		t.Error("alaw lines use V.23 by default")
	}
	if u, ok := c.LocalUser("fxs:a"); !ok || u != "a" {
		t.Errorf("LocalUser %q %v", u, ok)
	}
	if _, ok := c.LocalUser("fxs:zz"); ok {
		t.Error("no such line")
	}
}

// TestCallerIDDelay checks the start of the caller ID in each cadence.
func TestCallerIDDelay(t *testing.T) {
	for name, want := range map[string]time.Duration{
		"":    2500 * time.Millisecond,
		"dr2": 2500 * time.Millisecond,
		"dr3": 2500 * time.Millisecond,
		"dr4": 2500 * time.Millisecond,
		"dr5": 1000 * time.Millisecond,
	} {
		if got := callerIDDelay(cadences[name]); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}

// screenCall starts a call from the phone and returns it.
func screenCall(t *testing.T) (*Channel, *fakePort, routed) {
	t.Helper()
	c, p, r := setup(t, LineConfig{Name: "a", Channel: 1, DigitMap: []string{"_1"}})
	p.events <- dahdi.Event{Kind: dahdi.EventOffHook}
	p.press("1")
	rt := <-r.calls
	rt.call.Answer(context.Background())
	return c, p, rt
}

// TestADSIScreen shows text on an ADSI phone: CAS, the 'A' answer, the
// message, and the acknowledgement 'D', '1', 'B'.
func TestADSIScreen(t *testing.T) {
	_, p, rt := screenCall(t)
	sc, ok := module.As[module.Screen](rt.call)
	if !ok {
		t.Fatal("an FXS call must have a screen")
	}
	p.heardBytes()
	done := make(chan error, 1)
	go func() { done <- sc.ShowText(context.Background(), []string{"Voicemail 201", "2 new, 1 old"}) }()
	cas := callerid.CAS()
	waitFor(t, "CAS", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= len(cas) })
	if got := p.heardBytes(); !bytes.Equal(got[:len(cas)], encoded(cas)) {
		t.Error("the phone must hear the CAS")
	}
	p.press("A")
	msg := callerid.ADSI(callerid.TypeADSIDisplay, 1, callerid.ADSIScreen([]string{"Voicemail 201", "2 new, 1 old"}, callerid.AlignLeft))
	want := encoded(callerid.Bell202.Modulate(nil, 0, 180, msg))
	waitFor(t, "ADSI message", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return bytes.Contains(p.heard, want) })
	p.press("D1B")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
}

// TestNoADSI checks a phone that answers the CAS with 'D', and that
// the next screen gets no CAS.
func TestNoADSI(t *testing.T) {
	_, p, rt := screenCall(t)
	sc, _ := module.As[module.Screen](rt.call)
	done := make(chan error, 1)
	go func() { done <- sc.ShowText(context.Background(), []string{"Hi"}) }()
	waitFor(t, "CAS", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) >= 640 })
	p.press("D")
	if err := <-done; !errors.Is(err, module.ErrNoScreen) {
		t.Fatalf("err %v", err)
	}
	if err := sc.ShowText(context.Background(), []string{"Hi"}); !errors.Is(err, module.ErrNoScreen) {
		t.Errorf("second: %v", err)
	}
}
