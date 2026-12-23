package isup

import (
	"bytes"
	"testing"
	"time"
)

func TestIAMRoundTrip(t *testing.T) {
	s := Setup{Called: Number{Digits: "15551000", Nature: NatureNational, Plan: 1, Complete: true},
		Calling: &Number{Digits: "4420712", Nature: NatureInternational, Plan: 1, Restricted: true}, TMR: TMR64k}
	m, err := NewIAM(0x123, s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	// CIC, type, fixed part, two pointers.
	if !bytes.Equal(b[:10], []byte{0x23, 0x01, 0x01, 0x00, 0x20, 0x01, 0x0a, 0x02, 0x02, 0x09}) {
		t.Errorf("head % x", b[:10])
	}
	d, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseIAM(d)
	if err != nil {
		t.Fatal(err)
	}
	if d.CIC != 0x123 || got.Called != s.Called || got.Calling == nil || *got.Calling != *s.Calling || got.TMR != TMR64k || got.Category != 10 {
		t.Errorf("got %+v %+v", got, got.Calling)
	}
}

func TestDecodeKnown(t *testing.T) {
	// A REL with cause 16, from a capture: CIC 1, type 0x0c, pointer
	// to the cause, pointer to no optional part.
	b := []byte{0x01, 0x00, 0x0c, 0x02, 0x00, 0x02, 0x84, 0x90}
	m, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseCause(m.Variable[0])
	if err != nil || c.Value != 16 || c.Location != 4 {
		t.Errorf("%+v %v", c, err)
	}
	enc, _ := NewREL(1, 16).Append(nil)
	if len(enc) != len(b) {
		t.Errorf("% x", enc)
	}
	for _, bad := range [][]byte{{1}, {1, 0, 0xee}, {1, 0, 0x0c, 0x09, 0}, {1, 0, 0x01, 0, 0, 0, 0}} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("% x accepted", bad)
		}
	}
}

func TestGroupRange(t *testing.T) {
	st := make([]bool, 20)
	st[3], st[19] = true, true
	b, _ := GroupMsg(5, CGB, 20, st, true).Append(nil)
	m, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	n, got, err := ParseRange(m)
	if err != nil || n != 20 || !got[3] || !got[19] || got[4] || m.Fixed[0] != 1 {
		t.Errorf("%d %v %v", n, got, err)
	}
}

// wire connects two groups, as the two exchanges at the ends of the
// circuits.
func wire(t *testing.T, n int) (a, b *Group, ain, bin chan *Call) {
	ain, bin = make(chan *Call, 4), make(chan *Call, 4)
	var ga, gb *Group
	to := func(g **Group) Sender {
		return func(_ uint8, data []byte) error {
			m, err := Decode(append([]byte(nil), data...))
			if err != nil {
				t.Errorf("decode: %v", err)
				return err
			}
			go (*g).Handle(m)
			return nil
		}
	}
	ga = NewGroup(GroupConfig{First: 1, Count: n, Controls: true}, to(&gb), func(c *Call) { ain <- c }, nil)
	gb = NewGroup(GroupConfig{First: 1, Count: n}, to(&ga), func(c *Call) { bin <- c }, nil)
	ctx := t.Context()
	go ga.Start(ctx)
	go gb.Start(ctx)
	waitIdle(t, ga)
	waitIdle(t, gb)
	return ga, gb, ain, bin
}

// waitIdle waits until all circuits of g are idle.
func waitIdle(t *testing.T, g *Group) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ok := true
		for _, s := range g.Circuits() {
			ok = ok && s.State == "idle"
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("circuits %+v", g.Circuits())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// event waits for the next event of a call.
func event(t *testing.T, c *Call) Event {
	t.Helper()
	select {
	case ev := <-c.Events():
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

func TestCall(t *testing.T) {
	a, b, _, bin := wire(t, 4)
	out, err := a.Originate(Setup{Called: Number{Digits: "100", Nature: NatureSubscriber, Plan: 1, Complete: true}})
	if err != nil {
		t.Fatal(err)
	}
	if out.CIC%2 != 0 {
		t.Errorf("CIC %d: the controlling end takes even CICs first", out.CIC)
	}
	in := <-bin
	if in.Setup.Called.Digits != "100" || in.CIC != out.CIC {
		t.Errorf("incoming %+v", in)
	}
	in.Alert()
	if ev := event(t, out); ev.Kind != Ringing {
		t.Errorf("event %+v", ev)
	}
	in.Answer()
	if ev := event(t, out); ev.Kind != Answered {
		t.Errorf("event %+v", ev)
	}
	out.Release(16)
	if ev := event(t, in); ev.Kind != Released || ev.Cause != 16 {
		t.Errorf("event %+v", ev)
	}
	<-in.Done()
	waitIdle(t, a)
	waitIdle(t, b)
}

func TestBusyAndBlocking(t *testing.T) {
	a, b, _, bin := wire(t, 2)
	if err := b.Block(1, 1, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !a.Circuits()[0].RemoteBlocked {
		if time.Now().After(deadline) {
			t.Fatal("BLO not seen")
		}
		time.Sleep(5 * time.Millisecond)
	}
	out, err := a.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil || out.CIC != 2 {
		t.Fatalf("CIC %v %v", out, err)
	}
	in := <-bin
	in.Release(17) // user busy
	if ev := event(t, out); ev.Kind != Released || ev.Cause != 17 {
		t.Errorf("event %+v", ev)
	}
	waitIdle(t, a)
	if _, err := a.Originate(Setup{Called: Number{Digits: "1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Originate(Setup{Called: Number{Digits: "1"}}); err != ErrNoCircuit {
		t.Errorf("err %v", err)
	}
}

func TestDualSeizure(t *testing.T) {
	// D-PBX has the lower point code: it controls the odd CIC 1, and
	// the far end controls the even CIC 2.
	g := NewGroup(GroupConfig{First: 1, Count: 2}, func(uint8, []byte) error { return nil }, func(*Call) {}, nil)
	g.Handle(GroupMsg(1, GRA, 2, nil, false))
	won, err := g.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil || won.CIC != 1 {
		t.Fatal(won, err)
	}
	lost, err := g.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil || lost.CIC != 2 {
		t.Fatal(lost, err)
	}
	for _, cic := range []uint16{1, 2} {
		iam, _ := NewIAM(cic, Setup{Called: Number{Digits: "2"}})
		g.Handle(iam)
	}
	if ev := event(t, lost); ev.Kind != DualSeizure {
		t.Errorf("event %+v", ev)
	}
	if st := g.Circuits(); st[0].State != "outgoing" || st[1].State != "incoming" {
		t.Errorf("states %+v", st)
	}
}

func TestReleaseTimers(t *testing.T) {
	old1, old5 := T1, T5
	T1, T5 = 10*time.Millisecond, 50*time.Millisecond
	defer func() { T1, T5 = old1, old5 }()
	var types []Type
	sent := make(chan Type, 64)
	g := NewGroup(GroupConfig{First: 7, Count: 1}, func(_ uint8, d []byte) error {
		m, _ := Decode(d)
		sent <- m.Type
		return nil
	}, nil, nil)
	g.Handle(GroupMsg(7, GRA, 1, nil, false))
	g.Handle(Simple(7, RLC)) // the reset of one circuit ends with RLC
	call, err := g.Originate(Setup{Called: Number{Digits: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	call.Release(16)
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ty := <-sent:
			types = append(types, ty)
		case <-deadline:
			t.Fatalf("sent %v", types)
		}
		if types[len(types)-1] == RSC {
			break
		}
	}
	rel := 0
	for _, ty := range types {
		if ty == REL {
			rel++
		}
	}
	if rel < 2 {
		t.Errorf("sent %v: REL is not sent again", types)
	}
	g.Handle(Simple(7, RLC))
	if st := g.Circuits()[0].State; st != "idle" {
		t.Errorf("state %s", st)
	}
}

func BenchmarkIAM(b *testing.B) {
	s := Setup{Called: Number{Digits: "15551000", Nature: NatureNational, Plan: 1, Complete: true},
		Calling: &Number{Digits: "15552000", Nature: NatureNational, Plan: 1}}
	buf := make([]byte, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		m, _ := NewIAM(1, s)
		buf, _ = m.Append(buf[:0])
		d, _ := Decode(buf)
		ParseIAM(d)
	}
}
