package wav

import (
	"bytes"
	"math"
	"testing"
)

// sine returns n samples of a sine.
func sine(freq float64, rate, n int, amp float64) []int16 {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return s
}

// rms returns the RMS of the middle of samples, away from the ends.
func rms(s []int16) float64 {
	s = s[len(s)/4 : 3*len(s)/4]
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(s)))
}

func TestRoundTrip(t *testing.T) {
	in := sine(440, 8000, 800, 10000)
	var b bytes.Buffer
	if err := Encode(&b, in, 8000); err != nil {
		t.Fatal(err)
	}
	out, rate, err := Decode(&b)
	if err != nil || rate != 8000 || len(out) != len(in) || out[100] != in[100] {
		t.Fatalf("%d samples at %d Hz, %v", len(out), rate, err)
	}
	if _, _, err := Decode(bytes.NewReader([]byte("RIFF....WAVEjunk"))); err == nil {
		t.Error("no error for a bad file")
	}
}

// TestResample checks that a tone in the pass band keeps its level, and
// that a tone above 4 kHz is removed when 22050 Hz goes to 8000 Hz.
func TestResample(t *testing.T) {
	const amp = 10000
	pass := Resample(sine(1000, 22050, 22050, amp), 22050, 8000)
	if len(pass) != 8000 {
		t.Fatalf("%d samples, want 8000", len(pass))
	}
	if got := rms(pass) * math.Sqrt2; math.Abs(got-amp)/amp > 0.02 {
		t.Errorf("1000 Hz: peak %.0f, want %d", got, amp)
	}
	// 6000 Hz would alias to 2000 Hz with no filter.
	if got := rms(Resample(sine(6000, 22050, 22050, amp), 22050, 8000)) * math.Sqrt2; got > amp/1000 {
		t.Errorf("6000 Hz: peak %.0f after the filter, want less than %d", got, amp/1000)
	}
	up := Resample(sine(1000, 8000, 8000, amp), 8000, 16000)
	if got := rms(up) * math.Sqrt2; len(up) != 16000 || math.Abs(got-amp)/amp > 0.02 {
		t.Errorf("up: %d samples, peak %.0f", len(up), got)
	}
}

// BenchmarkResample measures one second of 22050 Hz speech to 8000 Hz.
func BenchmarkResample(b *testing.B) {
	in := sine(1000, 22050, 22050, 10000)
	for b.Loop() {
		Resample(in, 22050, 8000)
	}
}
