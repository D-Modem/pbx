package dahdi

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// fake is a channel file that records the writes and gives the reads.
type fake struct {
	reads  [][]byte
	writes [][]byte
}

func (f *fake) Read(b []byte) (int, error) {
	r := f.reads[0]
	f.reads = f.reads[1:]
	return copy(b, r), nil
}

func (f *fake) Write(b []byte) error {
	f.writes = append(f.writes, append([]byte(nil), b...))
	return nil
}

func (f *fake) Close() error { return nil }

func TestDChannelFCS(t *testing.T) {
	f := &fake{reads: [][]byte{{1, 2}, {0x00, 0x01, 0x7f, 0xaa, 0xbb}}}
	d := &DChannel{f: f}
	buf := make([]byte, 64)
	n, err := d.ReadFrame(buf)
	if err != nil || !bytes.Equal(buf[:n], []byte{0x00, 0x01, 0x7f}) {
		t.Errorf("% x %v", buf[:n], err)
	}
	d.WriteFrame([]byte{0x02, 0x01, 0x73})
	if !bytes.Equal(f.writes[0], []byte{0x02, 0x01, 0x73, 0, 0}) {
		t.Errorf("% x", f.writes[0])
	}
}

func TestBChannel(t *testing.T) {
	f := &fake{reads: [][]byte{bytes.Repeat([]byte{0xd5}, BlockSize), bytes.Repeat([]byte{0x55}, BlockSize)}}
	b := &BChannel{f: f, format: media.G711a20}
	ctx := context.Background()
	for i, want := range []byte{0xd5, 0x55} {
		fr, err := b.ReadFrame(ctx)
		if err != nil || len(fr.Payload) != BlockSize || fr.Payload[0] != want || fr.Timestamp != uint32(i*BlockSize) {
			t.Errorf("frame %d: %v", i, err)
		}
		fr.Release()
	}
	fr := media.NewFrame(media.G711a20, BlockSize)
	b.WriteFrame(ctx, fr)
	ev := media.NewFrame(media.G711a20, 4)
	ev.Event = true
	b.WriteFrame(ctx, ev)
	if len(f.writes) != 1 {
		t.Errorf("%d writes", len(f.writes))
	}
}

// fakeFXS is an FXS channel file that records the controls.
type fakeFXS struct {
	fake
	ops  []HookOp
	cad  [MaxCadence]int32
	xfer int
	lamp int
}

func (f *fakeFXS) hook(op HookOp) error               { f.ops = append(f.ops, op); return nil }
func (f *fakeFXS) cadence(c *[MaxCadence]int32) error { f.cad = *c; return nil }
func (f *fakeFXS) onHookTransfer(ms int) error        { f.xfer = ms; return nil }
func (f *fakeFXS) vmwi(n int) error                   { f.lamp = n; return nil }

// TestFXS checks the controls and the events of an FXS port.
func TestFXS(t *testing.T) {
	f := &fakeFXS{}
	p := newFXS(f, media.G711u20)
	p.Hook(HookRing)
	p.SetCadence([]time.Duration{2 * time.Second, 4 * time.Second, 300 * time.Microsecond})
	p.OnHookTransfer(1500 * time.Millisecond)
	p.SetVMWI(3)
	if len(f.ops) != 1 || f.ops[0] != HookRing || f.xfer != 1500 || f.lamp != 3 {
		t.Errorf("controls: %+v", f)
	}
	if f.cad[0] != 2000 || f.cad[1] != 4000 || f.cad[2] != 1 || f.cad[3] != 0 {
		t.Errorf("cadence %v", f.cad)
	}
	for _, tc := range []struct {
		v    int
		want Event
	}{
		{1, Event{Kind: EventOnHook}},
		{2, Event{Kind: EventOffHook}},
		{3, Event{Kind: EventFlash}},
		{1<<16 | '7', Event{Kind: EventPulse, Digit: '7'}},
	} {
		p.event(tc.v)
		if got := <-p.Events(); got != tc.want {
			t.Errorf("event %#x: %+v", tc.v, got)
		}
	}
}

// fakeCAS is a CAS channel file that keeps the bits.
type fakeCAS struct {
	fake
	tx, rx int
}

func (f *fakeCAS) setTxBits(v int) error { f.tx = v; return nil }
func (f *fakeCAS) rxBits() (int, error)  { return f.rx, nil }

// TestCAS sets and reads the bits, and queues the bits event.
func TestCAS(t *testing.T) {
	f := &fakeCAS{rx: 0x1d}
	c := newCAS(f, media.G711a20)
	if err := c.SetBits(0x19); err != nil || f.tx != 0x09 {
		t.Fatalf("tx %x %v", f.tx, err)
	}
	if b, err := c.Bits(); err != nil || b != 0x0d {
		t.Fatalf("rx %x %v", b, err)
	}
	c.event(int(EventBits))
	if ev := <-c.Events(); ev.Kind != EventBits {
		t.Fatalf("event %+v", ev)
	}
}
