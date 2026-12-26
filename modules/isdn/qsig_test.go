package isdn

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/isdn/rose"
	"github.com/D-Modem/pbx/service/guard"
)

// dialUp dials until the data link of the line is up.
func dialUp(t *testing.T, c *Channel, target string, opts module.DialOptions) module.Leg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		l, err := c.Dial(ctx, target, opts)
		if err == nil {
			return l
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestQSIGNames checks the names of the callers on a QSIG tie line, and
// a name that the caller hides.
func TestQSIGNames(t *testing.T) {
	w := newWire()
	a, _ := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "qsig"}, end{w, 0})
	_, rb := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "qsig", Side: "network"}, end{w, 1})
	for _, tc := range []struct {
		opts module.DialOptions
		want string
	}{
		{module.DialOptions{From: "201"}, ""},
		{module.DialOptions{From: "201", Caller: callerNamed("Zoë Smith")}, "Zoë Smith"},
		{module.DialOptions{From: "201", Caller: callerNamed("Zoë Smith"), Hide: true}, ""},
	} {
		l := dialUp(t, a, "isdn:4201@tie", tc.opts)
		<-rb.dests
		if c := <-rb.callers; c.Name != tc.want || c.User != "201" {
			t.Errorf("%+v: caller %+v", tc.opts, c)
		}
		l.Hangup(context.Background(), 16)
	}
}

// TestQSIGDiversion checks that a forwarded call tells the other PBX
// who forwarded it and why (DivertingLegInformation2), and that the
// other PBX reads it into the caller.
func TestQSIGDiversion(t *testing.T) {
	w := newWire()
	a, _ := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "qsig"}, end{w, 0})
	_, rb := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "qsig", Side: "network"}, end{w, 1})
	for _, reason := range []string{guard.DivertUnconditional, guard.DivertBusy, guard.DivertNoAnswer} {
		caller := guard.Caller{Name: "Zoë Smith", Diverted: "202", DivertReason: reason}
		l := dialUp(t, a, "isdn:4201@tie", module.DialOptions{From: "201", Caller: caller})
		<-rb.dests
		if c := <-rb.callers; c.Name != "Zoë Smith" || c.Diverted != "202" || c.DivertReason != reason {
			t.Errorf("%s: caller %+v", reason, c)
		}
		l.Hangup(context.Background(), 16)
	}
}

// TestQSIGMWI checks the message waiting indications to the other PBX:
// MWIActivate with the count, then MWIDeactivate. It also checks that
// D-PBX refuses a signalling connection from the other PBX.
func TestQSIGMWI(t *testing.T) {
	w := newWire()
	a, _ := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "qsig", MWI: map[string]string{"201": "4201"}}, end{w, 0})
	got := make(chan rose.Component, 2)
	other := startNetwork(t, end{w, 1}, func(call *q931.Call) {
		cs, _ := rose.ParseFacility(call.Setup.Facility)
		if !call.Signal || call.Setup.Called.Digits != "4201" || len(cs) != 1 {
			call.Release(100)
			return
		}
		got <- cs[0]
		call.ReleaseFacility(16, rose.QSIGFacility(rose.Component{Kind: rose.Result, InvokeID: cs[0].InvokeID}))
	})
	s := a.spans[0]
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.dl.mu.Lock()
		up := s.dl.cur != nil
		s.dl.mu.Unlock()
		if up {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the data link is not up")
		}
	}
	for _, n := range []int{3, 0} {
		s.sendMWI("4201", n)
		c := <-got
		m, err := rose.ParseMWI(c.Arg)
		switch {
		case err != nil || m.User != "4201":
			t.Errorf("%d: %+v %v", n, m, err)
		case n == 3 && (c.Code != rose.MWIActivate || m.Count != 3):
			t.Errorf("activate: %+v %+v", c, m)
		case n == 0 && (c.Code != rose.MWIDeactivate || m.Count != -1):
			t.Errorf("deactivate: %+v %+v", c, m)
		}
	}
	a.SetMessageWaiting("999", 1, 0) // no "mwi" entry: nothing is sent
	select {
	case c := <-got:
		t.Errorf("sent %+v", c)
	case <-time.After(100 * time.Millisecond):
	}

	sig, err := other.Signal(q931.Setup{Called: q931.Number{Digits: "201"}, Facility: rose.QSIGFacility()})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sig.Events():
		if ev.Kind != q931.Released || ev.Cause != 69 {
			t.Errorf("%+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}
}

// callerNamed returns a caller with a caller ID name.
func callerNamed(name string) guard.Caller { return guard.Caller{Name: name} }
