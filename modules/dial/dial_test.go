package dial

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/features"
)

// fakeLeg is a leg that answered. Its audio is a pipe; Hangup closes
// the pipe.
type fakeLeg struct {
	id       string
	pipe     *media.Pipe
	dropOnce sync.Once
	hangOnce sync.Once
	hung     chan struct{}
}

func newLeg(id string) *fakeLeg {
	return &fakeLeg{id: id, pipe: media.NewPipe(media.G711u20, 4), hung: make(chan struct{})}
}

func (l *fakeLeg) ID() string            { return l.id }
func (l *fakeLeg) Media() media.Endpoint { return l.pipe }
func (l *fakeLeg) Hangup(context.Context, int) error {
	l.drop()
	l.hangOnce.Do(func() { close(l.hung) })
	return nil
}

// drop is the far end that hangs up: the audio stops.
func (l *fakeLeg) drop() { l.dropOnce.Do(l.pipe.Close) }

// behaviour is what a fake target does when it is dialled.
type behaviour func(ctx context.Context) (module.Leg, error)

// answerAfter answers after d, or fails when the ring step stops.
func answerAfter(d time.Duration, leg module.Leg) behaviour {
	return func(ctx context.Context) (module.Leg, error) {
		select {
		case <-time.After(d):
			return leg, nil
		case <-ctx.Done():
			return nil, &module.DialError{Cause: 16, Text: "cancelled"}
		}
	}
}

// fails fails at once with a cause.
func fails(cause int) behaviour {
	return func(context.Context) (module.Leg, error) { return nil, &module.DialError{Cause: cause, Text: "test"} }
}

// fakeChannel is a "sip" channel with a behaviour for each target.
type fakeChannel struct {
	mu      sync.Mutex
	targets map[string]behaviour
	dialled []string
	auto    []bool           // DialOptions.AutoAnswer of each Dial
	tariffs []*module.Tariff // DialOptions.Tariff of each Dial
	froms   []string         // DialOptions.From of each Dial, with "!" for KeepFrom
	inCall  map[string]bool  // the users in a call (module.LineState)
	hidden  []bool           // DialOptions.Hide of each Dial
	alerts  []string         // DialOptions.Alert of each Dial
	rtt     []bool           // DialOptions.RTT of each Dial
}

// InCall tells if a user is in a call (module.LineState).
func (c *fakeChannel) InCall(user string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inCall[user]
}

// setInCall sets the line state of a user.
func (c *fakeChannel) setInCall(user string, on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inCall == nil {
		c.inCall = map[string]bool{}
	}
	c.inCall[user] = on
}

var fakeInfo = module.Info{ID: "channel.fake", New: func() module.Module { return new(fakeChannel) }}

func (*fakeChannel) ModuleInfo() module.Info { return fakeInfo }
func (*fakeChannel) Scheme() string          { return "sip" }
func (c *fakeChannel) Dial(ctx context.Context, target string, o module.DialOptions) (module.Leg, error) {
	c.mu.Lock()
	c.dialled = append(c.dialled, target)
	c.auto = append(c.auto, o.AutoAnswer)
	c.tariffs = append(c.tariffs, o.Tariff)
	from := o.From
	if o.KeepFrom {
		from = "!" + from
	}
	c.froms = append(c.froms, from)
	c.hidden = append(c.hidden, o.Hide)
	c.alerts = append(c.alerts, o.Alert)
	c.rtt = append(c.rtt, o.RTT)
	b := c.targets[target]
	c.mu.Unlock()
	if b == nil {
		return nil, &module.DialError{Cause: 20, Text: "not registered"}
	}
	return b(ctx)
}

// testCall is an incoming call with a pipe for its audio. answered
// closes when the app answers it.
type testCall struct {
	moduletest.Call
	pipe     *media.Pipe
	once     sync.Once
	answered chan struct{}
}

func newCall() *testCall {
	return &testCall{pipe: media.NewPipe(media.G711u20, 4), answered: make(chan struct{})}
}

func (c *testCall) Media() media.Endpoint { return c.pipe }
func (c *testCall) Answer(ctx context.Context) error {
	c.once.Do(func() { c.Call.Answer(ctx); close(c.answered) })
	return nil
}

// waitAnswer waits until the app answers a call.
func waitAnswer(t *testing.T, c *testCall) {
	t.Helper()
	select {
	case <-c.answered:
	case <-time.After(2 * time.Second):
		t.Fatal("the call was not answered")
	}
}

// setup loads an app with a core switch, the fake channel and memory
// user settings.
func setup(t testing.TB, id string, targets map[string]behaviour) (*App, *core.Switch, *fakeChannel, *features.Memory) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: targets}
	sw.AddChannel(ch)
	f := new(features.Memory)
	sw.SetFeatures(f)
	m, err := module.Load(id, sw.Host(id, nil))
	if err != nil {
		t.Fatal(err)
	}
	return m.(*App), sw, ch, f
}

// run runs the app in a goroutine and returns its result channel.
func run(a *App, call module.Call, args ...string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), call, args) }()
	return done
}

// wait returns the result of run, or fails after 2 s.
func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("the app did not return")
		return nil
	}
}

// TestRingGroup checks that the first target to answer gets the call,
// that the others stop ringing, and that a late answer is hung up.
func TestRingGroup(t *testing.T) {
	slow, fast, late := newLeg("slow"), newLeg("fast"), newLeg("late")
	a, _, _, _ := setup(t, "app.dial", map[string]behaviour{
		"sip:201": answerAfter(time.Hour, slow),
		"sip:202": answerAfter(10*time.Millisecond, fast),
		// 203 answers after the call went to 202, and does not see the
		// end of the ring step.
		"sip:203": func(context.Context) (module.Leg, error) { time.Sleep(50 * time.Millisecond); return late, nil },
	})
	call := newCall()
	done := run(a, call, "sip:201&sip:202&sip:203", "nocn")
	select {
	case <-late.hung:
	case <-time.After(2 * time.Second):
		t.Fatal("the late leg was not hung up")
	}
	waitAnswer(t, call)
	fast.drop() // the far end hangs up
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if call.Format.Codec != media.CodecPCMU {
		t.Fatalf("the call was not answered with the codec of the leg: %+v", call.Format)
	}
}

// TestBusyAndForward checks do not disturb, the three forwards, and
// that a group with all targets busy is busy.
func TestBusyAndForward(t *testing.T) {
	a, _, ch, f := setup(t, "app.dial", map[string]behaviour{"sip:202": fails(17)})
	ctx := context.Background()
	gotoOf := func(err error) *module.Goto {
		t.Helper()
		g, ok := errors.AsType[*module.Goto](err)
		if !ok {
			t.Fatalf("no forward: %v", err)
		}
		if g.Context != core.ContextLocal || g.Caller == nil || !g.Caller.Authenticated {
			t.Fatalf("the forward is not a local call of the user: %+v", g)
		}
		return g
	}

	f.SetUserFeatures(ctx, "201", module.UserFeatures{DND: true})
	call := newCall()
	if err := wait(t, run(a, call, "sip:201&sip:202")); err != nil || call.Cause != causeBusy {
		t.Fatalf("all busy: cause %d, %v", call.Cause, err)
	}
	if slices.Contains(ch.dialled, "sip:201") {
		t.Fatal("a user with do not disturb rang")
	}

	f.SetUserFeatures(ctx, "201", module.UserFeatures{DND: true, ForwardBusy: "300"})
	if g := gotoOf(wait(t, run(a, newCall(), "sip:201"))); g.Exten != "300" || g.Caller.User != "201" {
		t.Fatalf("forward when busy: %+v", g)
	}
	// 201 is not registered: the cause is 20, which is no answer.
	f.SetUserFeatures(ctx, "201", module.UserFeatures{ForwardNoAnswer: "301"})
	if g := gotoOf(wait(t, run(a, newCall(), "sip:201"))); g.Exten != "301" {
		t.Fatalf("forward on no answer: %+v", g)
	}
	f.SetUserFeatures(ctx, "201", module.UserFeatures{ForwardAll: "302"})
	n := len(ch.dialled)
	if g := gotoOf(wait(t, run(a, newCall(), "sip:201"))); g.Exten != "302" || len(ch.dialled) != n {
		t.Fatalf("forward all: %+v, dialled %v", g, ch.dialled[n:])
	}
}

// TestHunt checks that the steps ring in order until one answers.
func TestHunt(t *testing.T) {
	leg := newLeg("204")
	a, _, ch, _ := setup(t, "app.hunt", map[string]behaviour{
		"sip:201": fails(17),
		"sip:204": answerAfter(0, leg),
	})
	call := newCall()
	done := run(a, call, "sip:201", "sip:202&sip:203", "sip:204", "ring=1", "nocn")
	waitAnswer(t, call)
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	want := []string{"sip:201", "sip:202", "sip:203", "sip:204"}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	slices.Sort(ch.dialled)
	if !slices.Equal(ch.dialled, want) {
		t.Fatalf("dialled %v; want %v", ch.dialled, want)
	}
	if _, err := setupRun(t, "app.hunt", "ring=5"); err == nil {
		t.Fatal("no error for a hunt with no target")
	}
}

// setupRun runs an app with no targets in the channel.
func setupRun(t *testing.T, id string, args ...string) (*testCall, error) {
	a, _, _, _ := setup(t, id, nil)
	call := newCall()
	return call, a.Run(context.Background(), call, args)
}

// TestPickup checks that another phone picks up a ringing call: the
// caller and the phone that picks up are bridged, the target stops
// ringing, and the handoff is released at the end.
func TestPickup(t *testing.T) {
	ringing := newLeg("201")
	a, sw, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(time.Hour, ringing)})
	call := newCall()
	done := run(a, call, "sip:201", "nocn")

	picker := newCall()
	released := make(chan error, 1)
	h := module.Handoff{Call: picker, Release: func(err error) { released <- err }}
	for !sw.Pick("201", h) {
		time.Sleep(time.Millisecond)
	}
	waitAnswer(t, call)
	waitAnswer(t, picker)
	picker.pipe.Close() // the phone that picked up hangs up
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if err := <-released; err != nil {
		t.Fatalf("release: %v", err)
	}
	if sw.Pick("201", h) {
		t.Fatal("picked up a call that ended")
	}
}

// BenchmarkRingGroup measures the work of one ring step with 10 phones
// that answer at once: the settings check, the pickup entry, the dials
// and the hang-up of the 9 late legs. The channel does no SIP.
func BenchmarkRingGroup(b *testing.B) {
	targets := map[string]behaviour{}
	var group []string
	for i := range 10 {
		t := "sip:" + strconv.Itoa(200+i)
		targets[t] = func(context.Context) (module.Leg, error) { return newLeg(t), nil }
		group = append(group, t)
	}
	a, _, _, _ := setup(b, "app.dial", targets)
	call := newCall()
	opts, _ := parseOptions(nil, time.Minute)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		p, _ := a.ring(ctx, call, group, opts)
		p.side().end(ctx)
	}
}

// TestVoicemailOption checks that "vm" sends a busy or unanswered call
// to the voicemail context, after the forwards of the user.
func TestVoicemailOption(t *testing.T) {
	a, _, _, f := setup(t, "app.dial", map[string]behaviour{
		"sip:202": fails(17),
		"sip:203": answerAfter(time.Hour, newLeg("203")),
	})
	gotoOf := func(err error) *module.Goto {
		t.Helper()
		g, ok := errors.AsType[*module.Goto](err)
		if !ok {
			t.Fatalf("no goto: %v", err)
		}
		return g
	}
	if g := gotoOf(wait(t, run(a, newCall(), "sip:202", "vm"))); g.Context != ContextVoicemail || g.Exten != "202" {
		t.Fatalf("busy: %+v", g)
	}
	if g := gotoOf(wait(t, run(a, newCall(), "sip:203", "1", "vm=600"))); g.Exten != "600" {
		t.Fatalf("no answer: %+v", g)
	}
	f.SetUserFeatures(context.Background(), "202", module.UserFeatures{ForwardBusy: "300"})
	if g := gotoOf(wait(t, run(a, newCall(), "sip:202", "vm"))); g.Context != core.ContextLocal || g.Exten != "300" {
		t.Fatalf("the busy forward did not come first: %+v", g)
	}
	// A group has no box of its own.
	call := newCall()
	if err := wait(t, run(a, call, "sip:202&sip:204", "vm")); err != nil || call.Cause == 0 {
		t.Fatalf("group: %v, cause %d", err, call.Cause)
	}
}
