package rtp

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// TestMOS checks the E-model against known points: a clean G.711 call
// is near 4.4, loss and jitter lower it, and GSM is lower than G.711.
func TestMOS(t *testing.T) {
	clean := Report{Expected: 1000, Received: 1000, Jitter: 2 * time.Millisecond}
	lossy := Report{Expected: 1000, Received: 950, Lost: 50, Jitter: 2 * time.Millisecond}
	jittery := Report{Expected: 1000, Received: 1000, Jitter: 120 * time.Millisecond}
	for _, c := range []struct {
		name     string
		r        Report
		codec    media.Codec
		min, max float64
	}{
		{"clean G.711", clean, media.CodecPCMU, 4.35, 4.45},
		{"5% loss G.711", lossy, media.CodecPCMU, 3.6, 3.9},
		{"120 ms jitter", jittery, media.CodecPCMA, 3.5, 4.1},
		{"clean GSM", clean, media.CodecGSM, 3.6, 3.9},
		{"no packets", Report{}, media.CodecPCMU, 0, 0},
	} {
		if m := c.r.MOS(c.codec); m < c.min || m > c.max {
			t.Errorf("%s: MOS %.2f, want %.2f to %.2f", c.name, m, c.min, c.max)
		}
	}
	if mosOf(-5) != 1 || mosOf(120) != 4.5 {
		t.Error("MOS must stay in 1 to 4.5")
	}
}

// BenchmarkMOS measures one estimate, made once for each leg at the
// end of a call.
func BenchmarkMOS(b *testing.B) {
	r := Report{Expected: 1000, Received: 980, Lost: 20, Jitter: 8 * time.Millisecond}
	for b.Loop() {
		r.MOS(media.CodecPCMU)
	}
}
