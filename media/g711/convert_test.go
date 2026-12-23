package g711

import (
	"context"
	"testing"

	"github.com/D-Modem/pbx/media"
)

// TestConvert checks that a mu-law endpoint shows A-law in both
// directions, that a round trip keeps the sound near, and that events
// pass with no change.
func TestConvert(t *testing.T) {
	ctx := context.Background()
	p := media.NewPipe(media.G711u20, 4)
	c := Convert(p, media.G711a20)
	if c.Format().Codec != media.CodecPCMA {
		t.Fatalf("format %v", c.Format())
	}
	if Convert(p, media.G711u20) != media.Endpoint(p) {
		t.Fatal("a conversion to the same law is not ep")
	}

	// Write A-law; the pipe gets mu-law; read it back as A-law.
	f := media.NewFrame(media.G711a20, 160)
	for i := range f.Payload {
		f.Payload[i] = EncodeALaw(int16(i*200 - 16000))
	}
	want := append([]byte(nil), f.Payload...)
	if err := c.WriteFrame(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		// The step of A-law is about 1/16 of the value: allow one
		// step of error, and 64 near zero.
		a, b := int(DecodeALaw(want[i])), int(DecodeALaw(got.Payload[i]))
		if d, lim := abs(a-b), abs(a)/16+64; d > lim {
			t.Fatalf("sample %d: %d became %d", i, a, b)
		}
	}
	got.Release()

	ev := media.NewFrame(media.G711a20, 4)
	copy(ev.Payload, []byte{5, 0x80, 0, 160})
	ev.Event = true
	c.WriteFrame(ctx, ev)
	got, _ = c.ReadFrame(ctx)
	if got.Payload[0] != 5 || got.Payload[1] != 0x80 {
		t.Fatal("an event changed")
	}
}

// abs returns the magnitude of n.
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// BenchmarkConvert measures the conversion of one 20 ms frame.
func BenchmarkConvert(b *testing.B) {
	f := media.NewFrame(media.G711u20, 160)
	defer f.Release()
	b.ReportAllocs()
	for b.Loop() {
		convert(f, &ulawToALaw, media.CodecPCMA)
		convert(f, &alawToULaw, media.CodecPCMU)
	}
}
