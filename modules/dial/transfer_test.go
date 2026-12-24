package dial

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// xferPart is the transfer part of a fake leg or call: the test sends
// a transfer as the phone does with a REFER.
type xferPart struct {
	xfers chan module.Transfer
	by    guard.Caller
	ended chan struct{}
}

func newXferPart(user string) xferPart {
	return xferPart{xfers: make(chan module.Transfer, 1), by: guard.Caller{Authenticated: true, User: user}, ended: make(chan struct{})}
}

func (x xferPart) Transfers() <-chan module.Transfer { return x.xfers }
func (x xferPart) Transferrer() guard.Caller         { return x.by }
func (x xferPart) Ended() <-chan struct{}            { return x.ended }

// send sends a transfer and returns the result that the bridge gives.
func (x xferPart) send(target, replaces string) <-chan bool {
	r := make(chan bool, 1)
	x.xfers <- module.Transfer{Target: target, Replaces: replaces, Done: func(ok bool) { r <- ok }}
	return r
}

// xferLeg is a leg of a phone that can transfer.
type xferLeg struct {
	*fakeLeg
	xferPart
}

func newXferLeg(id, user string) *xferLeg { return &xferLeg{newLeg(id), newXferPart(user)} }

// xferCall is an incoming call from a phone that can transfer.
type xferCall struct {
	*testCall
	xferPart
}

// fakeRouter records the routes of blind transfers of legs.
type fakeRouter struct {
	mu     sync.Mutex
	dest   string
	caller guard.Caller
	id     string
	routed chan struct{}
}

func (r *fakeRouter) Route(_ context.Context, call module.Call, dest string) error {
	r.mu.Lock()
	r.dest, r.caller, r.id = dest, call.Caller(), call.ID()
	r.mu.Unlock()
	close(r.routed)
	return nil
}

// result waits for a value on a channel, or fails after 2 s.
func result[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("no %s", what)
		var zero T
		return zero
	}
}

// TestBlindTransferNear checks that a blind transfer from the phone
// that answered sends the incoming call to the new number, as a local
// call of the user that transferred.
func TestBlindTransferNear(t *testing.T) {
	l := newXferLeg("x1", "201")
	a, _, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, l)})
	call := newCall()
	done := run(a, call, "sip:201", "nocn")
	waitAnswer(t, call)
	if !result(t, l.send("300", ""), "transfer result") {
		t.Fatal("the transfer failed")
	}
	g, ok := errors.AsType[*module.Goto](wait(t, done))
	if !ok || g.Exten != "300" || g.Context != core.ContextLocal || g.Caller == nil || g.Caller.User != "201" {
		t.Fatalf("no goto to 300 as user 201: %+v", g)
	}
	result(t, l.hung, "hangup of the leg that transferred")
}

// TestBlindTransferFar checks that a blind transfer from the incoming
// call routes the far leg to the new number through the dialplan.
func TestBlindTransferFar(t *testing.T) {
	l := newLeg("far")
	a, sw, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, l)})
	r := &fakeRouter{routed: make(chan struct{})}
	sw.SetRouter(r)
	call := &xferCall{newCall(), newXferPart("100")}
	done := run(a, call, "sip:201", "nocn")
	waitAnswer(t, call.testCall)
	if !result(t, call.send("300", ""), "transfer result") {
		t.Fatal("the transfer failed")
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	result(t, r.routed, "route")
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dest != "300" || r.id != "far" || r.caller.User != "100" || r.caller.Context != core.ContextLocal {
		t.Fatalf("wrong route: %q %q %+v", r.dest, r.id, r.caller)
	}
	result(t, l.hung, "hangup of the leg at the end of its route")
	if call.Cause != core.CauseNormal {
		t.Fatalf("the call that transferred was not hung up: cause %d", call.Cause)
	}
}

// TestAttendedTransfer checks that a phone with two calls joins the far
// ends of the calls, and that only the same user can do it.
func TestAttendedTransfer(t *testing.T) {
	// Session 1: A calls 201 (leg x1). Session 2: C calls 201 (leg x2).
	x1, x2 := newXferLeg("x1", "201"), newXferLeg("x2", "201")
	other := newXferLeg("x3", "202")
	a, _, _, _ := setup(t, "app.dial", map[string]behaviour{
		"sip:1": answerAfter(0, x1), "sip:2": answerAfter(0, x2), "sip:3": answerAfter(0, other),
	})
	callA, callC, callD := newCall(), newCall(), newCall()
	done1 := run(a, callA, "sip:1", "nocn")
	done2 := run(a, callC, "sip:2", "nocn")
	done3 := run(a, callD, "sip:3", "nocn")
	waitAnswer(t, callA)
	waitAnswer(t, callC)
	waitAnswer(t, callD)

	// User 201 cannot take the call of user 202.
	if result(t, x1.send("", "x3"), "transfer result") {
		t.Fatal("a user took the call of another user")
	}
	// The real transfer: A talks to C.
	if !result(t, x1.send("", "x2"), "transfer result") {
		t.Fatal("the attended transfer failed")
	}
	result(t, x1.hung, "hangup of the first call of the phone")
	result(t, x2.hung, "hangup of the second call of the phone")
	select {
	case err := <-done2:
		t.Fatalf("session 2 ended before the lent leg came back: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	callA.pipe.Close() // A hangs up: session 1 ends and gives C back
	if err := wait(t, done1); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done2); err != nil {
		t.Fatal(err)
	}
	other.drop()
	if err := wait(t, done3); err != nil {
		t.Fatal(err)
	}
}

// TestPark checks that a call parks, hears audio, and connects to the
// call that dials the same space.
func TestPark(t *testing.T) {
	a, _, _, _ := setup(t, "app.park", nil)
	parked := newCall()
	ctx := module.WithDialled(context.Background(), "701")
	done1 := make(chan error, 1)
	go func() { done1 <- a.Run(ctx, parked, nil) }()
	waitAnswer(t, parked)
	if f := result(t, readFrame(parked), "music or noise for the parked call"); f == nil {
		t.Fatal("no frame")
	}

	picker := newCall()
	done2 := make(chan error, 1)
	go func() { done2 <- a.Run(context.Background(), picker, []string{"701", "nocn"}) }()
	waitAnswer(t, picker)
	picker.pipe.Close() // the picker hangs up: the parked call comes back and ends
	if err := wait(t, done2); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done1); err != nil {
		t.Fatal(err)
	}
}

// TestParkTime checks that a parked call ends when its time is over.
func TestParkTime(t *testing.T) {
	a, _, _, _ := setup(t, "app.park", nil)
	call := newCall()
	start := time.Now()
	done := run(a, call, "702", "time=1")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the parked call did not end")
	}
	if d := time.Since(start); d < time.Second || call.Cause != core.CauseNormal {
		t.Fatalf("ended after %v with cause %d", d, call.Cause)
	}
}

// readFrame reads one frame that the app sent to a call.
func readFrame(c *testCall) <-chan any {
	r := make(chan any, 1)
	go func() {
		f, err := c.pipe.ReadFrame(context.Background())
		if err != nil {
			r <- nil
			return
		}
		f.Release()
		r <- f
	}()
	return r
}

// TestParkReturn checks park reversion: when the time is over, the
// call goes to the user that parked it, or to the number of
// "return=". A call from a trunk ends.
func TestParkReturn(t *testing.T) {
	a, _, _, _ := setup(t, "app.park", nil)
	for _, tc := range []struct {
		caller guard.Caller
		args   []string
		want   string // the number of the Goto; "" for the end of the call
	}{
		{guard.Caller{Authenticated: true, User: "201"}, []string{"703", "time=1", "return"}, "201"},
		{guard.Caller{Authenticated: true, User: "201"}, []string{"704", "time=1", "return=0"}, "0"},
		{guard.Caller{User: "15550001111", Trunk: "pstn"}, []string{"705", "time=1", "return"}, ""},
	} {
		call := newCall()
		call.From = &tc.caller
		err := wait(t, run(a, call, tc.args...))
		g, isGoto := errors.AsType[*module.Goto](err)
		switch {
		case tc.want == "" && (err != nil || call.Cause != core.CauseNormal):
			t.Errorf("%v: %v, cause %d", tc.args, err, call.Cause)
		case tc.want != "" && (!isGoto || g.Exten != tc.want):
			t.Errorf("%v: %v, want a Goto to %s", tc.args, err, tc.want)
		}
	}
}
