package cn

import (
	"context"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// rmsDBov returns the level of a mu-law payload in dBov.
func rmsDBov(p []byte) float64 {
	var sum float64
	for _, b := range p {
		s := float64(g711.DecodeULaw(b))
		sum += s * s
	}
	return 20 * math.Log10(math.Sqrt(sum/float64(len(p)))/fullScale)
}

// TestGeneratorLevel checks that the noise has the level that it is set
// to, and that a level out of range is clamped.
func TestGeneratorLevel(t *testing.T) {
	p := make([]byte, 8000)
	for _, level := range []byte{40, 55, 65} {
		g := NewGenerator(level, 1)
		if !g.Fill(media.CodecPCMU, p) {
			t.Fatal("no noise for PCMU")
		}
		if got := rmsDBov(p); math.Abs(got+float64(level)) > 1.5 {
			t.Errorf("level %d: %.1f dBov", level, got)
		}
	}
	if g := NewGenerator(0, 1); g.Level() != minLevel {
		t.Errorf("level 0 is %d, want %d", g.Level(), minLevel)
	}
	if g := NewGenerator(127, 1); g.Level() != maxLevel {
		t.Errorf("level 127 is %d, want %d", g.Level(), maxLevel)
	}
	if NewGenerator(65, 1).Fill(media.CodecClearmode, p) {
		t.Error("noise for CLEARMODE")
	}
}

// audio returns a G.711 audio frame with numbers.
func audio(seq uint16) *media.Frame {
	f := media.NewFrame(media.G711u20, 160)
	f.Seq, f.Timestamp = seq, uint32(seq)*160
	for i := range f.Payload {
		f.Payload[i] = 0x11
	}
	return f
}

// TestFilter checks the noise in a gap, the noise for an RFC 3389
// frame, the numbers across the noise, and the marker after it.
func TestFilter(t *testing.T) {
	src := media.NewPipe(media.G711u20, 8)
	f := NewFilter(src, DefaultLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	read := func() *media.Frame {
		t.Helper()
		fr, err := f.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return fr
	}

	src.WriteFrame(ctx, audio(100))
	if fr := read(); fr.Seq != 100 || fr.Timestamp != 16000 {
		t.Fatalf("first frame: seq %d ts %d", fr.Seq, fr.Timestamp)
	}
	// No audio: noise after the start delay, then each packet time,
	// with numbers that continue.
	start := time.Now()
	for i := range 3 {
		fr := read()
		if fr.CN || fr.Event || len(fr.Payload) != 160 {
			t.Fatalf("noise frame %d: %+v", i, fr)
		}
		if want := uint16(101 + i); fr.Seq != want || fr.Timestamp != uint32(want)*160 {
			t.Errorf("noise frame %d: seq %d ts %d", i, fr.Seq, fr.Timestamp)
		}
		fr.Release()
	}
	if d := time.Since(start); d < f.start {
		t.Errorf("noise after %v, before the start delay %v", d, f.start)
	}
	// Audio again: the numbers continue from the noise and the frame
	// has the marker. The source jumped from 100 to 500.
	src.WriteFrame(ctx, audio(500))
	fr := read()
	if fr.Seq != 104 || fr.Timestamp != 104*160 || !fr.Marker {
		t.Errorf("audio after noise: seq %d ts %d marker %v", fr.Seq, fr.Timestamp, fr.Marker)
	}
	src.WriteFrame(ctx, audio(501))
	if fr := read(); fr.Seq != 105 || fr.Marker {
		t.Errorf("next audio: seq %d marker %v", fr.Seq, fr.Marker)
	}
	// An RFC 3389 frame changes into noise at its level at once.
	c := media.NewFrame(media.G711u20, 1)
	c.CN, c.Payload[0] = true, 50
	src.WriteFrame(ctx, c)
	fr = read()
	if fr.CN || len(fr.Payload) != 160 || fr.Seq != 106 || f.gen.Level() != 50 {
		t.Errorf("noise for a CN frame: seq %d CN %v level %d", fr.Seq, fr.CN, f.gen.Level())
	}

	// The end of the source ends the filter.
	src.Close()
	for {
		if _, err := f.ReadFrame(ctx); err != nil {
			if err != media.ErrClosed {
				t.Errorf("end: %v", err)
			}
			break
		}
	}
}

// TestFilterNotG711 checks that a filter on a CLEARMODE endpoint makes
// no noise.
func TestFilterNotG711(t *testing.T) {
	format := media.Format{Codec: media.CodecClearmode, Rate: 8000, Ptime: 20 * time.Millisecond}
	src := media.NewPipe(format, 4)
	f := NewFilter(src, DefaultLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	fr := media.NewFrame(format, 160)
	src.WriteFrame(ctx, fr)
	if got, err := f.ReadFrame(ctx); err != nil {
		t.Fatal(err)
	} else {
		got.Release()
	}
	if got, err := f.ReadFrame(ctx); err == nil {
		t.Errorf("a frame with no source frame: %+v", got)
	}
}

// BenchmarkFill measures the noise of one 20 ms G.711 frame.
func BenchmarkFill(b *testing.B) {
	g := NewGenerator(DefaultLevel, 1)
	p := make([]byte, 160)
	for b.Loop() {
		g.Fill(media.CodecPCMU, p)
	}
}

// heldPipe is a pipe whose far end can hold the call.
type heldPipe struct {
	*media.Pipe
	held atomic.Bool
}

func (p *heldPipe) Held() bool { return p.held.Load() }

// fakeMusic fills with 0x55 and counts the ends of holds.
type fakeMusic struct{ idle atomic.Int32 }

func (m *fakeMusic) Fill(_ media.Codec, p []byte) bool {
	for i := range p {
		p[i] = 0x55
	}
	return true
}

func (m *fakeMusic) Idle() { m.idle.Add(1) }

// TestFilterMusic checks the music on hold: it plays in place of the
// source while the source is held, and stops at the end of the hold.
func TestFilterMusic(t *testing.T) {
	src := &heldPipe{Pipe: media.NewPipe(media.G711u20, 8)}
	f := NewFilter(src, DefaultLevel)
	m := &fakeMusic{}
	f.SetMusic(m)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src.WriteFrame(ctx, audio(1))
	fr, err := f.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fr.Release()

	src.held.Store(true)
	src.WriteFrame(ctx, audio(2)) // dropped while held
	for i := range 3 {
		fr, err := f.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if fr.Payload[0] != 0x55 || fr.Seq != uint16(2+i) {
			t.Errorf("hold frame %d: seq %d byte %#x", i, fr.Seq, fr.Payload[0])
		}
		fr.Release()
	}
	src.held.Store(false)
	src.WriteFrame(ctx, audio(9))
	fr, err = f.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Payload[0] == 0x55 || fr.Seq != 5 || !fr.Marker || m.idle.Load() != 1 {
		t.Errorf("after hold: seq %d marker %v idle %d", fr.Seq, fr.Marker, m.idle.Load())
	}
}

// TestFilterModem checks that a modem answer tone on one filter stops
// the noise of the two filters of a bridge, and that found runs once.
func TestFilterModem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	near, far := media.NewPipe(media.G711u20, 64), media.NewPipe(media.G711u20, 8)
	nf, ff := NewFilter(near, DefaultLevel), NewFilter(far, DefaultLevel)
	var data atomic.Bool
	var calls atomic.Int32
	found := func() { calls.Add(1) }
	nf.WatchModem(&data, found)
	ff.WatchModem(&data, found)

	// 400 ms of the 2100 Hz answer tone on the near side.
	for seq := range uint16(20) {
		f := media.NewFrame(media.G711u20, 160)
		f.Seq, f.Timestamp = seq, uint32(seq)*160
		for i := range f.Payload {
			f.Payload[i] = g711.EncodeULaw(int16(8000 * math.Sin(2*math.Pi*2100*float64(int(seq)*160+i)/8000)))
		}
		near.WriteFrame(ctx, f)
	}
	for range 20 {
		fr, err := nf.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		fr.Release()
	}
	if !data.Load() || calls.Load() != 1 {
		t.Fatalf("data %v, found %d times", data.Load(), calls.Load())
	}

	// The far side: audio, then a gap and a comfort noise packet. No
	// noise comes: the next frame is the next audio.
	far.WriteFrame(ctx, audio(1))
	if fr, err := ff.ReadFrame(ctx); err != nil || fr.Seq != 1 {
		t.Fatalf("first far frame: %v", err)
	}
	c := media.NewFrame(media.G711u20, 1)
	c.CN, c.Payload[0] = true, 50
	far.WriteFrame(ctx, c)
	go func() {
		time.Sleep(3 * minStart)
		far.WriteFrame(ctx, audio(2))
	}()
	fr, err := ff.ReadFrame(ctx)
	if err != nil || fr.Seq != 2 || fr.Payload[0] != 0x11 {
		t.Fatalf("after the gap: %+v %v, want the audio frame and no noise", fr, err)
	}
}
