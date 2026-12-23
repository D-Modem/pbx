package mtp3

import (
	"testing"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
)

func TestPointCodes(t *testing.T) {
	for _, tc := range []struct {
		f    Format
		in   string
		pc   uint32
		text string
	}{
		{ITU, "2-100-3", 2<<11 | 100<<3 | 3, "2-100-3"},
		{ITU, "1000", 1000, "0-125-0"},
		{ANSI, "1.2.3", 1<<16 | 2<<8 | 3, "1-2-3"},
	} {
		pc, err := tc.f.ParsePC(tc.in)
		if err != nil || pc != tc.pc || tc.f.FormatPC(pc) != tc.text {
			t.Errorf("%q: %d %v %s", tc.in, pc, err, tc.f.FormatPC(pc))
		}
	}
	for _, bad := range []string{"8-0-0", "1-2", "16384", "x"} {
		if _, err := ITU.ParsePC(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// fakeLink records the messages that it sends.
type fakeLink struct {
	state m3ua.State
	sent  []m3ua.ProtocolData
}

func (l *fakeLink) Send(d m3ua.ProtocolData) error { l.sent = append(l.sent, d); return nil }
func (l *fakeLink) State() m3ua.State              { return l.state }

func TestRouter(t *testing.T) {
	r := NewRouter(100, 2, nil)
	a, b, c := &fakeLink{state: m3ua.StateActive}, &fakeLink{state: m3ua.StateActive}, &fakeLink{state: m3ua.StateActive}
	r.AddLink("a", a, 200)
	r.AddLink("b", b, 200)
	r.AddLink("def", c)

	// The SLS shares the load between a and b.
	for sls := range uint8(4) {
		if err := r.Send(m3ua.ProtocolData{DPC: 200, SI: m3ua.SIISUP, SLS: sls}); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.sent) != 2 || len(b.sent) != 2 || a.sent[0].OPC != 100 || a.sent[0].NI != 2 {
		t.Fatalf("a %d b %d", len(a.sent), len(b.sent))
	}
	// DUNA on a: all go to b.
	r.SetAvailable("a", 200, false)
	r.Send(m3ua.ProtocolData{DPC: 200, SLS: 0})
	if len(b.sent) != 3 {
		t.Error("DUNA ignored")
	}
	// An unknown destination takes the default route.
	r.Send(m3ua.ProtocolData{DPC: 999})
	if len(c.sent) != 1 {
		t.Error("no default route")
	}
	// No active link.
	b.state = m3ua.StateInactive
	if err := r.Send(m3ua.ProtocolData{DPC: 200}); err != ErrNoRoute {
		t.Errorf("err %v", err)
	}

	// Delivery to the user part, and transfer with STP.
	var got []uint32
	r.Register(m3ua.SIISUP, func(link string, d m3ua.ProtocolData) { got = append(got, d.OPC) })
	r.Deliver("def", m3ua.ProtocolData{OPC: 999, DPC: 100, SI: m3ua.SIISUP})
	r.Deliver("def", m3ua.ProtocolData{OPC: 999, DPC: 300, SI: m3ua.SIISUP})
	if len(got) != 1 || got[0] != 999 || len(c.sent) != 1 {
		t.Errorf("got %v, sent %d", got, len(c.sent))
	}
	r.SetSTP(true)
	r.Deliver("a", m3ua.ProtocolData{OPC: 999, DPC: 300, SI: m3ua.SIISUP})
	if len(c.sent) != 2 {
		t.Error("STP did not transfer")
	}
	r.RemoveLink("def")
	if err := r.Send(m3ua.ProtocolData{DPC: 999}); err != ErrNoRoute {
		t.Errorf("after remove: %v", err)
	}
}

func BenchmarkRoute(b *testing.B) {
	r := NewRouter(100, 2, nil)
	r.AddLink("a", &nopLink{}, 200)
	r.AddLink("b", &nopLink{}, 200)
	d := m3ua.ProtocolData{DPC: 200, SI: m3ua.SIISUP}
	b.ReportAllocs()
	for b.Loop() {
		r.Send(d)
	}
}

// nopLink is an active link that sends nothing.
type nopLink struct{}

func (nopLink) Send(m3ua.ProtocolData) error { return nil }
func (nopLink) State() m3ua.State            { return m3ua.StateActive }

func BenchmarkMSU(b *testing.B) {
	d := m3ua.ProtocolData{OPC: 100, DPC: 200, SI: m3ua.SIISUP, NI: 2, SLS: 5, Data: make([]byte, 40)}
	buf := make([]byte, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		buf = ITU.AppendMSU(buf[:0], d)
		ITU.ParseMSU(buf)
	}
}
