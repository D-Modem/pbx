package tone

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// signal makes ms milliseconds of mu-law audio from a function of time.
func signal(ms int, f func(t float64) float64) []byte {
	out := make([]byte, ms*rate/1000)
	for i := range out {
		out[i] = g711.EncodeULaw(int16(f(float64(i) / rate)))
	}
	return out
}

// sine returns a tone at a level in dBm0.
func sine(freq, dbm0 float64) func(float64) float64 {
	a := Amplitude(dbm0)
	return func(t float64) float64 { return a * math.Sin(2*math.Pi*freq*t) }
}

// firstFound feeds audio in 20 ms frames and returns the time in ms of
// the frame where the detector found a tone, or -1.
func firstFound(audio []byte) int {
	d := NewModemDetector()
	for i := 0; i+160 <= len(audio); i += 160 {
		if d.Feed(media.CodecPCMU, audio[i:i+160]) {
			return (i + 160) / 8
		}
	}
	return -1
}

// TestModemDetector checks the modem and fax tones, and sounds that are
// not modems.
func TestModemDetector(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	noise := Amplitude(-20)
	for _, tc := range []struct {
		name  string
		audio []byte
		found bool
	}{
		{"ANS", signal(1000, sine(2100, -12)), true},
		{"ANSam", signal(1000, func(t float64) float64 {
			return (1 + 0.2*math.Sin(2*math.Pi*15*t)) * sine(2100, -12)(t)
		}), true},
		{"ANS with noise", signal(1000, func(t float64) float64 {
			return sine(2100, -12)(t) + 0.2*noise*r.NormFloat64()
		}), true},
		{"Bell answer", signal(1000, sine(2225, -10)), true},
		{"V.25 calling tone", signal(600, sine(1300, -15)), true},
		{"fax CNG", signal(500, sine(1100, -15)), true},
		{"quiet ANS", signal(1000, sine(2100, -50)), false},
		{"short ANS", signal(200, sine(2100, -12)), false},
		{"dial tone", signal(1000, func(t float64) float64 { return sine(350, -13)(t) + sine(440, -13)(t) }), false},
		{"DTMF 5", signal(1000, func(t float64) float64 { return sine(770, -10)(t) + sine(1336, -10)(t) }), false},
		{"noise", signal(1000, func(float64) float64 { return noise * r.NormFloat64() }), false},
		{"other tone", signal(1000, sine(1000, -10)), false},
	} {
		at := firstFound(tc.audio)
		if (at >= 0) != tc.found {
			t.Errorf("%s: found at %d ms, want found %v", tc.name, at, tc.found)
		}
		if tc.found && at > 340 {
			t.Errorf("%s: found late, at %d ms", tc.name, at)
		}
	}
}

// BenchmarkModemDetector measures one 20 ms frame of speech-like noise.
func BenchmarkModemDetector(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	frame := signal(20, func(float64) float64 { return Amplitude(-20) * r.NormFloat64() })
	d := NewModemDetector()
	b.ReportAllocs()
	for b.Loop() {
		d.Feed(media.CodecPCMU, frame)
	}
}

// BenchmarkFaxWatcher measures the fax watcher on one 20 ms frame of
// noise, the usual case of a voice call.
func BenchmarkFaxWatcher(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	frame := signal(20, func(float64) float64 { return Amplitude(-20) * r.NormFloat64() })
	w := NewFaxWatcher(0) // no limit: the watch never stops
	b.ReportAllocs()
	for b.Loop() {
		w.Feed(media.CodecPCMU, frame)
	}
}

// TestFaxWatcher checks that the watcher finds CNG once, ignores a
// modem calling tone, and stops after its time.
func TestFaxWatcher(t *testing.T) {
	feed := func(w *FaxWatcher, audio []byte) int {
		n := 0
		for i := 0; i+160 <= len(audio); i += 160 {
			if w.Feed(media.CodecPCMU, audio[i:i+160]) {
				n++
			}
		}
		return n
	}
	cng := signal(500, sine(FaxCNG, -15))
	if n := feed(NewFaxWatcher(0), append(append(signal(1000, sine(350, -13)), cng...), cng...)); n != 1 {
		t.Errorf("CNG after dial tone: found %d times, want 1", n)
	}
	if n := feed(NewFaxWatcher(0), signal(600, sine(1300, -15))); n != 0 {
		t.Error("a V.25 calling tone was taken as fax")
	}
	w := NewFaxWatcher(time.Second)
	if n := feed(w, append(signal(1000, sine(350, -13)), cng...)); n != 0 {
		t.Error("CNG after the time was found")
	}
	d := NewModemDetector()
	for i := 0; i+160 <= len(cng); i += 160 {
		d.Feed(media.CodecPCMU, cng[i:i+160])
	}
	if d.Freq() != FaxCNG {
		t.Errorf("Freq = %v, want %v", d.Freq(), FaxCNG)
	}
}
