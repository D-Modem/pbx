package mtp2

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp3"
)

// slot is one end of a simulated timeslot.
type slot struct {
	in, out chan []byte
	drop    func([]byte) bool
	done    chan struct{}
	once    sync.Once
}

func (s *slot) ReadFrame(buf []byte) (int, error) {
	select {
	case b := <-s.in:
		return copy(buf, b), nil
	case <-s.done:
		return 0, ErrFailed
	}
}

func (s *slot) WriteFrame(b []byte) error {
	if s.drop != nil && s.drop(b) {
		return nil
	}
	select {
	case s.out <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func (s *slot) Close() error { s.once.Do(func() { close(s.done) }); return nil }

// pair aligns two links on a simulated timeslot.
func pair(t *testing.T, dropA func([]byte) bool, fb func(m3ua.ProtocolData)) (*Link, *Link) {
	t.Helper()
	ab, ba := make(chan []byte, 512), make(chan []byte, 512)
	sa := &slot{in: ba, out: ab, drop: dropA, done: make(chan struct{})}
	sb := &slot{in: ab, out: ba, done: make(chan struct{})}
	cfg := Config{Format: mtp3.ITU, Proving: 100 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	got := make(chan *Link, 1)
	go func() {
		l, err := Start(ctx, sb, cfg, fb)
		if err != nil {
			t.Error(err)
		}
		got <- l
	}()
	a, err := Start(ctx, sa, cfg, func(m3ua.ProtocolData) {})
	if err != nil {
		t.Fatal(err)
	}
	b := <-got
	if b == nil {
		t.FailNow()
	}
	return a, b
}

func TestUnits(t *testing.T) {
	for _, u := range []Unit{
		{BSN: 5, BIB: true, FSN: 127, FIB: false},
		{BSN: 1, FSN: 2, LSSU: true, Status: SIN},
		{BSN: 100, FSN: 3, FIB: true, MSU: []byte{0x85, 1, 2, 3, 4, 5}},
	} {
		got, err := Decode(u.Append(nil))
		if err != nil || got.BSN != u.BSN || got.BIB != u.BIB || got.FSN != u.FSN || got.FIB != u.FIB || got.LSSU != u.LSSU || got.Status != u.Status || !bytes.Equal(got.MSU, u.MSU) {
			t.Errorf("%+v: %+v %v", u, got, err)
		}
	}
	// A FISU from a capture: BSN 127 BIB 1, FSN 127 FIB 1.
	if u, err := Decode([]byte{0xff, 0xff, 0x00}); err != nil || u.BSN != 127 || !u.BIB || u.MSU != nil || u.LSSU {
		t.Errorf("%+v %v", u, err)
	}
	for _, bad := range [][]byte{{1, 2}, {0, 0, 5, 1}, {0, 0, 0, 9}} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("% x accepted", bad)
		}
	}
}

// collect returns a data function that records the messages.
func collect(in chan<- m3ua.ProtocolData) func(m3ua.ProtocolData) {
	return func(d m3ua.ProtocolData) {
		d.Data = bytes.Clone(d.Data)
		in <- d
	}
}

// check reads n messages in order.
func check(t *testing.T, in <-chan m3ua.ProtocolData, n int) {
	t.Helper()
	for i := range n {
		select {
		case d := <-in:
			if d.Data[0] != byte(i) || d.SI != m3ua.SIISUP {
				t.Fatalf("message %d: %+v", i, d)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d missing", i)
		}
	}
}

func TestLink(t *testing.T) {
	in := make(chan m3ua.ProtocolData, 256)
	a, _ := pair(t, nil, collect(in))
	for i := range 100 {
		if err := a.Send(m3ua.ProtocolData{OPC: 1, DPC: 2, SI: m3ua.SIISUP, Data: []byte{byte(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	check(t, in, 100)
}

func TestRetransmission(t *testing.T) {
	in := make(chan m3ua.ProtocolData, 256)
	var n atomic.Int64
	// Drop every fourth MSU of A: B asks for it again.
	drop := func(b []byte) bool { return len(b) > 3 && b[2]&0x3f > 2 && n.Add(1)%4 == 0 }
	a, _ := pair(t, drop, collect(in))
	for i := range 40 {
		a.Send(m3ua.ProtocolData{OPC: 1, DPC: 2, SI: m3ua.SIISUP, Data: []byte{byte(i)}})
		time.Sleep(time.Millisecond)
	}
	check(t, in, 40)
}

func TestFailure(t *testing.T) {
	a, b := pair(t, nil, func(m3ua.ProtocolData) {})
	a.Close()
	select {
	case <-b.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the far end did not see SIOS")
	}
}

func BenchmarkUnit(b *testing.B) {
	u := Unit{BSN: 5, FSN: 6, MSU: make([]byte, 40)}
	buf := make([]byte, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		buf = u.Append(buf[:0])
		Decode(buf)
	}
}
