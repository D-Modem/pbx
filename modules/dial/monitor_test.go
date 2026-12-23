package dial

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// agentLeg is a leg of a phone of a user: duplex audio, and the user
// for the monitor.
type agentLeg struct {
	*fakeLeg
	xferPart
	m moduletest.Duplex
}

func newAgentLeg(id, user string) *agentLeg {
	return &agentLeg{fakeLeg: newLeg(id), xferPart: newXferPart(user),
		m: moduletest.Duplex{In: media.NewPipe(media.G711u20, 200), Out: media.NewPipe(media.G711u20, 30000)}}
}

func (l *agentLeg) Media() media.Endpoint { return l.m }

// Hangup ends the leg: the bridge reads no more.
func (l *agentLeg) Hangup(ctx context.Context, cause int) error {
	l.dropOnce.Do(l.m.In.Close)
	return l.fakeLeg.Hangup(ctx, cause)
}

// level is a sound source with a level that the test changes.
type level struct{ v chan int16 }

// feed writes one frame of a constant sample each 20 ms to p until ctx
// ends. A value on src.v changes the sample.
func feed(ctx context.Context, p *media.Pipe, src level) {
	var s int16
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for seq := uint16(0); ; seq++ {
		select {
		case <-ctx.Done():
			return
		case s = <-src.v:
			continue
		case <-t.C:
		}
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			f.Payload[i] = g711.EncodeULaw(s)
		}
		f.Seq, f.Timestamp = seq, uint32(seq)*160
		if p.WriteFrame(ctx, f) != nil {
			return
		}
	}
}

// near tells if a sample is in 15% of want.
func near(got, want int16) bool {
	d := int(got) - int(want)
	return d*20 <= int(want)*3 && -d*20 <= int(want)*3
}

// hears reads p until a frame has a sample near want, or fails after
// 2 s.
func hears(t *testing.T, who string, p *media.Pipe, want int16) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var last int16
	for {
		f, err := p.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("%s: no audio at level %d (last %d): %v", who, want, last, err)
		}
		last = g711.DecodeULaw(f.Payload[len(f.Payload)/2])
		f.Release()
		if near(last, want) {
			return
		}
	}
}

// never checks that p has no frame near a level for 300 ms.
func never(t *testing.T, who string, p *media.Pipe, bad int16) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for {
		f, err := p.ReadFrame(ctx)
		if err != nil {
			return
		}
		s := g711.DecodeULaw(f.Payload[len(f.Payload)/2])
		f.Release()
		if near(s, bad) {
			t.Fatalf("%s: heard level %d", who, s)
		}
	}
}

// key sends a DTMF key as the supervisor's phone does: end packets.
func key(p *media.Pipe, d byte, ts uint32) {
	code, _ := media.EventCode(d)
	for range 3 {
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp = true, ts
		f.Payload = media.Event{Code: code, End: true, Duration: 800}.Append(f.Payload[:0])
		p.WriteFrame(context.Background(), f)
	}
}

// TestSpy checks listen, whisper and barge on a bridge of a caller and
// the phone of user 201, and that the bridge stays when the supervisor
// hangs up.
func TestSpy(t *testing.T) {
	agent := newAgentLeg("a1", "201")
	a, sw, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, agent)})
	m, err := module.Load("app.spy", sw.Host("app.spy", nil))
	if err != nil {
		t.Fatal(err)
	}
	spyApp := m.(*App)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	caller := moduletest.NewMediaCall()
	callerSrc, agentSrc, supSrc := level{make(chan int16)}, level{make(chan int16)}, level{make(chan int16)}
	go feed(ctx, caller.M.In, callerSrc)
	go feed(ctx, agent.m.In, agentSrc)
	done := run(a, caller, "sip:201", "nocn")
	callerSrc.v <- 1000

	// Listen: the supervisor hears the caller and the agent.
	sup := moduletest.NewMediaCall()
	sup.From = &guard.Caller{Authenticated: true, User: "300"}
	var spyDone <-chan error
	waitFor(t, "the bridge", func() bool {
		if spyDone == nil {
			spyDone = run(spyApp, sup, "201", "switch")
		}
		select {
		case err := <-spyDone:
			spyDone = nil // no bridge yet: try again
			if err != nil {
				t.Fatal(err)
			}
			return false
		case <-time.After(50 * time.Millisecond):
			return true
		}
	})
	go feed(ctx, sup.M.In, supSrc)
	hears(t, "supervisor", sup.M.Out, 1000)
	agentSrc.v <- 2000
	hears(t, "supervisor", sup.M.Out, 3000)
	supSrc.v <- 4000
	never(t, "agent in listen mode", agent.m.Out, 5000)

	// Whisper: the agent hears the caller and the supervisor; the
	// caller does not hear the supervisor.
	key(sup.M.In, '5', 1)
	hears(t, "agent in whisper mode", agent.m.Out, 5000)
	never(t, "caller in whisper mode", caller.M.Out, 6000)

	// Barge: the caller hears the agent and the supervisor.
	key(sup.M.In, '6', 2)
	hears(t, "caller in barge mode", caller.M.Out, 6000)

	// The supervisor hangs up; the call goes on with no supervisor.
	sup.M.In.Close()
	if err := wait(t, spyDone); err != nil || sup.Cause != causeNormal {
		t.Fatalf("supervisor end: %v cause %d", err, sup.Cause)
	}
	hears(t, "caller after the supervisor", caller.M.Out, 2000)
	agent.Hangup(ctx, 16)
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}

// TestSpyRefused checks a user with no call, a caller that did not log
// in, and a data call.
func TestSpyRefused(t *testing.T) {
	agent := newAgentLeg("a1", "201")
	a, sw, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, agent)})
	m, err := module.Load("app.spy", sw.Host("app.spy", nil))
	if err != nil {
		t.Fatal(err)
	}
	spyApp := m.(*App)
	try := func(from guard.Caller, target string) int {
		t.Helper()
		sup := moduletest.NewMediaCall()
		sup.From = &from
		if err := wait(t, run(spyApp, sup, target)); err != nil {
			t.Fatal(err)
		}
		if sup.Answered {
			t.Error("the monitor answered a refused supervisor")
		}
		return sup.Cause
	}
	user := guard.Caller{Authenticated: true, User: "300"}
	if c := try(user, "201"); c != causeAbsent {
		t.Errorf("no call: cause %d", c)
	}
	if c := try(guard.Caller{User: "300"}, "201"); c != causeRejected {
		t.Errorf("no log-in: cause %d", c)
	}
	// A data call: a supervisor stops a modem.
	caller := moduletest.NewMediaCall()
	done := run(a, caller, "sip:201", "data")
	sendFrames(&testCall{pipe: agent.m.In}, 1, 0x55) // the bridge runs when the caller gets it
	if f, err := caller.M.Out.ReadFrame(context.Background()); err != nil {
		t.Fatal(err)
	} else {
		f.Release()
	}
	if c := try(user, "201"); c != causeAbsent {
		t.Errorf("data call: cause %d", c)
	}
	agent.Hangup(context.Background(), 16)
	wait(t, done)
}

// BenchmarkSpyTap measures one 20 ms frame through the two taps of a
// bridge: with no supervisor, and with one in barge mode.
func BenchmarkSpyTap(b *testing.B) {
	for _, n := range []int{0, 1} {
		b.Run([]string{"none", "barge"}[n], func(b *testing.B) {
			var m monitor
			if n == 1 {
				sp := newSpier(module.Spy{Mode: module.SpyBarge}, 0, func(string, ...any) {})
				m.add(sp)
			}
			in, out := media.NewPipe(media.G711u20, 2), media.NewPipe(media.G711u20, 2)
			src, dst := m.tap(in, 0), m.tap(out, 1)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				in.WriteFrame(ctx, media.NewFrame(media.G711u20, 160))
				f, _ := src.ReadFrame(ctx)
				dst.WriteFrame(ctx, f)
				g, _ := out.ReadFrame(ctx)
				g.Release()
			}
		})
	}
}
