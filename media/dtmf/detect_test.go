package dtmf

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// amp returns the peak of a sine at a level in dBm0.
func amp(dbm0 float64) float64 { return 32767 / math.Pow(10, 3.17/20) * math.Pow(10, dbm0/20) }

// keyFreqs returns the row and column frequency of a key.
func keyFreqs(k byte) (float64, float64) {
	for r := range 4 {
		for c := range 4 {
			if keyGrid[r][c] == k {
				return rowFreqs[r], colFreqs[c]
			}
		}
	}
	panic("no key")
}

// gen makes samples from a function of the time in seconds.
func gen(ms int, f func(t float64) float64) []int16 {
	out := make([]int16, ms*8)
	for i := range out {
		v := f(float64(i) / 8000)
		out[i] = int16(max(-32768, min(32767, v)))
	}
	return out
}

// sine returns a sine of a frequency and a level.
func sine(freq, dbm0 float64) func(float64) float64 {
	a := amp(dbm0)
	return func(t float64) float64 { return a * math.Sin(2*math.Pi*freq*t) }
}

// keyTone makes the sound of a key.
//
//   - offset: the frequency error, for example 0.015 for 1.5 %.
//   - low, high: the levels of the row and the column tone.
func keyTone(k byte, ms int, offset, low, high float64) []int16 {
	r, c := keyFreqs(k)
	a, b := sine(r*(1+offset), low), sine(c*(1+offset), high)
	return gen(ms, func(t float64) float64 { return a(t) + b(t) })
}

// detect returns the keys that a new detector finds in the samples,
// given in 20 ms frames as a channel does.
func detect(pcm []int16) string {
	var d Detector
	var out strings.Builder
	for len(pcm) > 0 {
		n := min(160, len(pcm))
		d.Write(pcm[:n], func(k byte) { out.WriteByte(k) })
		pcm = pcm[n:]
	}
	return out.String()
}

// TestDetectKeys checks each key, the frequency error, the level and
// the twist that a detector must accept (ITU-T Q.24).
func TestDetectKeys(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	silence := make([]int16, 400)
	for _, k := range []byte("0123456789*#ABCD") {
		for _, tc := range []struct {
			name              string
			offset, low, high float64
			ms                int
		}{
			{"nominal", 0, -10, -8, 60},
			{"short 40 ms", 0, -10, -8, 40},
			{"+1.5 %", 0.015, -10, -8, 60},
			{"-1.5 %", -0.015, -10, -8, 60},
			{"quiet", 0, -25, -25, 60},
			{"twist +6 dB", 0, -16, -10, 60},
			{"twist -6 dB", 0, -10, -16, 60},
			{"noise 15 dB below", 0, -10, -10, 60},
		} {
			pcm := append(append(append([]int16{}, silence...), keyTone(k, tc.ms, tc.offset, tc.low, tc.high)...), silence...)
			if strings.HasPrefix(tc.name, "noise") {
				// Each tone at -10 dBm0 has a power of 2.6e7; noise of
				// sigma 1300 has 1.7e6.
				for i := range pcm {
					pcm[i] += int16(1300 * r.NormFloat64())
				}
			}
			if got := detect(pcm); got != string(k) {
				t.Errorf("key %c %s: got %q", k, tc.name, got)
			}
		}
	}
}

// TestDetectRejects checks sounds that are not keys.
func TestDetectRejects(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, tc := range []struct {
		name string
		pcm  []int16
	}{
		{"too short 15 ms", keyTone('5', 15, 0, -10, -10)},
		{"6 % off", keyTone('5', 80, 0.06, -10, -10)},
		{"too quiet", keyTone('5', 80, 0, -40, -40)},
		{"twist 12 dB", keyTone('5', 80, 0, -22, -10)},
		{"one tone", gen(200, sine(770, -10))},
		{"dial tone", gen(500, func(t float64) float64 { return sine(350, -13)(t) + sine(440, -13)(t) })},
		{"ringback", gen(500, func(t float64) float64 { return sine(440, -19)(t) + sine(480, -19)(t) })},
		{"noise", gen(2000, func(float64) float64 { return 3000 * r.NormFloat64() })},
	} {
		if got := detect(tc.pcm); got != "" {
			t.Errorf("%s: got %q", tc.name, got)
		}
	}
}

// TestDetectSequence checks keys with short pauses, as a fast dialer
// sends them, and a key that stays down.
func TestDetectSequence(t *testing.T) {
	var pcm []int16
	for _, k := range []byte("5551234#") {
		pcm = append(pcm, keyTone(k, 50, 0, -10, -8)...)
		pcm = append(pcm, make([]int16, 50*8)...)
	}
	pcm = append(pcm, keyTone('9', 2000, 0, -10, -8)...)
	if got := detect(pcm); got != "5551234#9" {
		t.Errorf("got %q", got)
	}
}

// speech makes a sound like a voice: a pitch with many harmonics whose
// levels and pitch change slowly. It is the usual source of false keys
// (talk-off).
func speech(r *rand.Rand, ms int) []int16 {
	out := make([]int16, ms*8)
	pitch, phase := 120.0, 0.0
	var levels [30]float64
	for i := range out {
		if i%400 == 0 {
			pitch = 90 + r.Float64()*200
			for h := range levels {
				levels[h] = r.Float64() * 1500 / float64(h+1)
			}
		}
		phase += 2 * math.Pi * pitch / 8000
		v := 0.0
		for h, l := range levels {
			v += l * math.Sin(float64(h+1)*phase)
		}
		out[i] = int16(max(-32768, min(32767, v)))
	}
	return out
}

// TestDetectTalkOff runs one minute of synthetic speech and of random
// tone pairs and counts false keys.
func TestDetectTalkOff(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	if got := detect(speech(r, 60000)); len(got) > 0 {
		t.Errorf("speech: %d false keys %q", len(got), got)
	}
	// Two random tones near the DTMF band, 100 ms each.
	var pcm []int16
	for range 600 {
		f1, f2 := 600+r.Float64()*1200, 600+r.Float64()*1200
		if _, ok := nearKey(f1, f2); ok {
			continue
		}
		pcm = append(pcm, gen(100, func(t float64) float64 { return sine(f1, -10)(t) + sine(f2, -10)(t) })...)
	}
	if got := detect(pcm); len(got) > 0 {
		t.Errorf("tone pairs: %d false keys %q", len(got), got)
	}
}

// nearKey tells if two frequencies are within 5 % of a key: the
// detector can take such a pair. Between 1.5 % and 5 %, the result is
// not specified.
func nearKey(f1, f2 float64) (byte, bool) {
	near := func(f, g float64) bool { return math.Abs(f-g) <= g*0.05 }
	for r := range 4 {
		for c := range 4 {
			if (near(f1, rowFreqs[r]) && near(f2, colFreqs[c])) || (near(f2, rowFreqs[r]) && near(f1, colFreqs[c])) {
				return keyGrid[r][c], true
			}
		}
	}
	return 0, false
}

// BenchmarkDetector measures the detector on 20 ms frames of speech.
func BenchmarkDetector(b *testing.B) {
	pcm := speech(rand.New(rand.NewPCG(5, 6)), 1000)
	var d Detector
	b.SetBytes(160 * 2)
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		off := (i % 50) * 160
		d.Write(pcm[off:off+160], func(byte) {})
	}
}
