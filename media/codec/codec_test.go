package codec

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// sine returns n samples of a 440 Hz tone at 8 kHz.
func sine(n int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/8000))
	}
	return out
}

// roundTrip encodes and decodes one second of a tone in 20 ms packets.
func roundTrip(t *testing.T, k Codec) (in, out []int16) {
	t.Helper()
	enc, err := k.NewEncoder()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := k.NewDecoder()
	if err != nil {
		t.Fatal(err)
	}
	in = sine(8000)
	for i := 0; i < len(in); i += 160 {
		pkt, err := enc.Encode(nil, in[i:i+160])
		if err != nil {
			t.Fatal(err)
		}
		if out, err = dec.Decode(out, pkt); err != nil {
			t.Fatal(err)
		}
	}
	return in, out
}

// bestSNR returns the signal to noise ratio in dB of out against in,
// at the delay (0 to 400 samples) that gives the best ratio. The first
// 200 ms are skipped, while the codec starts.
func bestSNR(in, out []int16) float64 {
	best := math.Inf(-1)
	for lag := 0; lag <= 400; lag++ {
		var sig, noise float64
		for i := 1600; i+lag < len(out) && i < len(in); i++ {
			d := float64(out[i+lag]) - float64(in[i])
			sig += float64(in[i]) * float64(in[i])
			noise += d * d
		}
		if noise > 0 {
			best = max(best, 10*math.Log10(sig/noise))
		}
	}
	return best
}

// rms returns the level of the samples after the first 200 ms.
func rms(s []int16) float64 {
	var sum float64
	for _, v := range s[1600:] {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(s)-1600))
}

// TestG722 checks that a tone comes back through G.722 with little
// noise.
func TestG722(t *testing.T) {
	k, _ := Lookup(media.CodecG722)
	in, out := roundTrip(t, k)
	if len(out) != len(in) {
		t.Fatalf("%d samples out, want %d", len(out), len(in))
	}
	if snr := bestSNR(in, out); snr < 20 {
		t.Fatalf("SNR %.1f dB", snr)
	}
}

// TestOpus checks that a tone comes back through Opus at about the
// same level. A speech codec does not keep the wave form exactly.
func TestOpus(t *testing.T) {
	k, _ := Lookup(media.CodecOpus)
	in, out := roundTrip(t, k)
	if len(out) != len(in) {
		t.Fatalf("%d samples out, want %d", len(out), len(in))
	}
	if r := rms(out) / rms(in); r < 0.5 || r > 2 {
		t.Fatalf("level ratio %.2f", r)
	}
}

// TestGSM checks that a tone comes back through GSM 06.10 with one
// 33-byte frame for each 20 ms, at about the same level.
func TestGSM(t *testing.T) {
	k, _ := Lookup(media.CodecGSM)
	enc, _ := k.NewEncoder()
	if pkt, _ := enc.Encode(nil, sine(160)); len(pkt) != 33 {
		t.Fatalf("packet of %d bytes", len(pkt))
	}
	in, out := roundTrip(t, k)
	if len(out) != len(in) {
		t.Fatalf("%d samples out, want %d", len(out), len(in))
	}
	if r := rms(out) / rms(in); r < 0.7 || r > 1.4 {
		t.Fatalf("level ratio %.2f", r)
	}
	dec, _ := k.NewDecoder()
	if _, err := dec.Decode(nil, make([]byte, 20)); err == nil {
		t.Error("a short packet is accepted")
	}
}

// TestNarrow sends G.711 through the G.711 view of a wideband pipe, and
// checks the formats, the payloads and the timestamps.
func TestNarrow(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		f     media.Format
		scale uint32
	}{
		{media.Format{Codec: media.CodecG722, Rate: 16000, Ptime: 20 * time.Millisecond}, 1},
		{media.Format{Codec: media.CodecOpus, Rate: 48000, Ptime: 20 * time.Millisecond}, 6},
		{media.Format{Codec: media.CodecGSM, Rate: 8000, Ptime: 20 * time.Millisecond}, 1},
	} {
		wire := media.NewPipe(c.f, 4)
		n := Narrow(wire, media.CodecPCMU)
		if n.Format() != media.G711u20 {
			t.Fatalf("%v: view format %+v", c.f.Codec, n.Format())
		}
		f := media.NewFrame(media.G711u20, 160)
		g711.EncodeTo(f.Payload, sine(160), media.CodecPCMU)
		f.Timestamp = 160
		if err := n.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := n.ReadFrame(ctx) // the pipe gives the frame back
		if err != nil {
			t.Fatal(err)
		}
		if got.Format != media.G711u20 || len(got.Payload) != 160 || got.Timestamp != 160 {
			t.Fatalf("%v: read %+v, %d bytes, ts %d", c.f.Codec, got.Format, len(got.Payload), got.Timestamp)
		}
		ev := media.NewFrame(media.G711u20, 4)
		ev.Event, ev.Timestamp = true, 320
		n.WriteFrame(ctx, ev)
		raw, _ := wire.ReadFrame(ctx)
		if !raw.Event || raw.Timestamp != 320*c.scale || raw.Format.Codec != c.f.Codec {
			t.Fatalf("%v: event on the wire %+v ts %d", c.f.Codec, raw.Format, raw.Timestamp)
		}
	}
	if p := media.NewPipe(media.G711a20, 1); Narrow(p, media.CodecPCMU) != media.Endpoint(p) {
		t.Fatal("Narrow wrapped a G.711 endpoint")
	}
}

// benchNarrow measures one 20 ms frame in each direction.
func benchNarrow(b *testing.B, f media.Format) {
	ctx := context.Background()
	wire := media.NewPipe(f, 4)
	n := Narrow(wire, media.CodecPCMU)
	pcm := sine(160)
	b.ReportAllocs()
	for b.Loop() {
		fr := media.NewFrame(media.G711u20, 160)
		g711.EncodeTo(fr.Payload, pcm, media.CodecPCMU)
		n.WriteFrame(ctx, fr)
		got, _ := n.ReadFrame(ctx)
		got.Release()
	}
}

func BenchmarkNarrowG722(b *testing.B) {
	benchNarrow(b, media.Format{Codec: media.CodecG722, Rate: 16000, Ptime: 20 * time.Millisecond})
}

func BenchmarkNarrowOpus(b *testing.B) {
	benchNarrow(b, media.Format{Codec: media.CodecOpus, Rate: 48000, Ptime: 20 * time.Millisecond})
}

func BenchmarkNarrowGSM(b *testing.B) {
	benchNarrow(b, media.Format{Codec: media.CodecGSM, Rate: 8000, Ptime: 20 * time.Millisecond})
}
