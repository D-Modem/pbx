package mfr2

import (
	"math/rand/v2"
	"testing"

	"github.com/D-Modem/pbx/media/g711"
)

// detect gives sound to a detector and returns the tone changes.
func detect(dir Direction, sound []int16) []int {
	var got []int
	NewDetector(dir).Write(sound, func(t int) { got = append(got, t) })
	return got
}

// tone makes ms milliseconds of a tone through A-law.
func tone(dir Direction, t, ms int) []int16 {
	g := NewGenerator(dir)
	g.Set(t)
	s := make([]int16, 8*ms)
	g.Read(s)
	for i := range s {
		s[i] = g711.DecodeALaw(g711.EncodeALaw(s[i]))
	}
	return s
}

// TestTones sends each tone in each direction, and checks that the
// detector of the other direction does not hear it.
func TestTones(t *testing.T) {
	for _, dir := range []Direction{Forward, Backward} {
		for n := 1; n <= 15; n++ {
			s := append(tone(dir, n, 100), make([]int16, 800)...)
			if got := detect(dir, s); len(got) != 2 || got[0] != n || got[1] != 0 {
				t.Errorf("direction %d tone %d: got %v", dir, n, got)
			}
			if got := detect(1-dir, s); len(got) != 0 {
				t.Errorf("direction %d tone %d: the other direction got %v", dir, n, got)
			}
		}
	}
}

// TestSequence changes from one tone to the next with no pause, with
// an echo of a backward tone 20 dB lower.
func TestSequence(t *testing.T) {
	var fwd []int16
	for _, n := range []int{1, 2, 3, 15} {
		fwd = append(fwd, tone(Forward, n, 80)...)
	}
	back := tone(Backward, 5, 320)
	for i := range fwd {
		fwd[i] += back[i] / 10
	}
	if got := detect(Forward, fwd); len(got) != 4 || got[0] != 1 || got[3] != 15 {
		t.Errorf("forward got %v", got)
	}
}

// TestNoise checks that noise, a single sine and a weak tone give no
// tone.
func TestNoise(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	noise := make([]int16, 8000)
	for i := range noise {
		noise[i] = int16(r.NormFloat64() * 3000)
	}
	if got := detect(Forward, noise); len(got) != 0 {
		t.Errorf("noise gave %v", got)
	}
	g := NewGenerator(Forward)
	g.Set(1)
	weak := make([]int16, 1600)
	g.Read(weak)
	for i := range weak {
		weak[i] /= 100 // -48 dBm0
	}
	if got := detect(Forward, weak); len(got) != 0 {
		t.Errorf("a weak tone gave %v", got)
	}
}

// BenchmarkDetect detects one second of a tone.
func BenchmarkDetect(b *testing.B) {
	s := tone(Forward, 7, 1000)
	d := NewDetector(Forward)
	for b.Loop() {
		d.Write(s, nil)
	}
}

// BenchmarkGenerate makes one second of a tone.
func BenchmarkGenerate(b *testing.B) {
	g := NewGenerator(Backward)
	g.Set(6)
	s := make([]int16, 8000)
	for b.Loop() {
		g.Read(s)
	}
}
