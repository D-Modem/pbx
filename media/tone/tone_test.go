package tone

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// power returns the power of one frequency in samples (the Goertzel
// algorithm), as a share of the total power.
func power(s []int16, freq float64) float64 {
	k := 2 * math.Cos(2*math.Pi*freq/rate)
	var s1, s2, total float64
	for _, v := range s {
		x := float64(v)
		total += x * x
		s1, s2 = x+k*s1-s2, s1
	}
	p := s1*s1 + s2*s2 - k*s1*s2
	return p / (total * float64(len(s)) / 2)
}

// TestDialTone plays dial tone through mu-law and checks its
// frequencies and level.
func TestDialTone(t *testing.T) {
	pipe := media.NewPipe(media.G711u20, 100)
	p := NewPlayer(pipe)
	if err := p.Play(context.Background(), Dial.Source(), 400*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	var s []int16
	for range 20 {
		f, _ := pipe.ReadFrame(context.Background())
		for _, b := range f.Payload {
			s = append(s, g711.DecodeULaw(b))
		}
		f.Release()
	}
	if len(s) != 3200 {
		t.Fatalf("%d samples, want 3200", len(s))
	}
	if p350, p440, p1000 := power(s, 350), power(s, 440), power(s, 1000); p350 < 0.4 || p440 < 0.4 || p1000 > 0.01 {
		t.Errorf("power at 350 Hz %.2f, 440 Hz %.2f, 1000 Hz %.2f", p350, p440, p1000)
	}
	// Two tones at -13 dBm0 each: the RMS of each is A/sqrt(2).
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	want := Amplitude(-13) * Amplitude(-13) // two sines of A: 2 * A^2/2
	if got := sum / float64(len(s)); math.Abs(10*math.Log10(got/want)) > 0.5 {
		t.Errorf("level %.2f dB from -10 dBm0", 10*math.Log10(got/want))
	}
}

// TestCadence checks the on and off times and the count.
func TestCadence(t *testing.T) {
	src := Tone{Freqs: []float64{1000}, Level: -10, On: 10 * time.Millisecond, Off: 5 * time.Millisecond, Count: 2}.Source()
	buf := make([]int16, 1000)
	n := src.Read(buf)
	if n != 240 {
		t.Fatalf("%d samples, want 240 (2 x 15 ms)", n)
	}
	for i := 80; i < 120; i++ {
		if buf[i] != 0 {
			t.Fatalf("sample %d is %d in the off time", i, buf[i])
		}
	}
	if n := Concat(Silence(time.Millisecond), Beep.Source()).Read(make([]int16, 4000)); n != 8+samples(300*time.Millisecond) {
		t.Errorf("Concat: %d samples", n)
	}
}

// BenchmarkPlayFrame measures the work of one 20 ms frame of a
// two-frequency tone, without the wait.
func BenchmarkPlayFrame(b *testing.B) {
	src := Dial.Source()
	buf := make([]int16, 160)
	out := make([]byte, 160)
	b.ReportAllocs()
	for b.Loop() {
		src.Read(buf)
		for i, s := range buf {
			out[i] = g711.EncodeULaw(s)
		}
	}
}

func TestStream(t *testing.T) {
	src := Stream(bytes.NewReader([]byte{1, 0, 0xff, 0xff, 7})) // two samples and half of one
	buf := make([]int16, 4)
	if n := src.Read(buf); n != 2 || buf[0] != 1 || buf[1] != -1 {
		t.Errorf("%d samples %v", n, buf[:n])
	}
	if n := Samples([]int16{5, 6, 7}).Read(buf[:2]); n != 2 || buf[1] != 6 {
		t.Errorf("Samples: %d %v", n, buf)
	}
}
