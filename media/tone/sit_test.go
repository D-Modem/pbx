package tone

import (
	"math"
	"testing"
)

// goertzel returns the power of one frequency in a block of samples.
func goertzel(s []int16, f float64) float64 {
	w := 2 * math.Cos(2*math.Pi*f/8000)
	var s1, s2 float64
	for _, v := range s {
		s1, s2 = float64(v)+w*s1-s2, s1
	}
	return s1*s1 + s2*s2 - w*s1*s2
}

// TestSIT checks the length and the frequency of each segment of the
// vacant code SIT: long high, short low, long low.
func TestSIT(t *testing.T) {
	src, err := SIT("VC")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]int16, 10000)
	n := src.Read(buf)
	if want := samples(sitLong + sitShort + sitLong); n != want {
		t.Fatalf("%d samples, want %d", n, want)
	}
	// The middle 200 samples of each segment.
	segs := []struct {
		start int
		want  float64
	}{{samples(sitLong) / 2, 985.2}, {samples(sitLong) + samples(sitShort)/2, 1370.6}, {samples(sitLong+sitShort) + samples(sitLong)/2, 1776.7}}
	for i, s := range segs {
		block := buf[s.start-100 : s.start+100]
		best, bestF := 0.0, 0.0
		for _, f := range []float64{913.8, 985.2, 1370.6, 1428.5, 1776.7} {
			if p := goertzel(block, f); p > best {
				best, bestF = p, f
			}
		}
		if bestF != s.want {
			t.Errorf("segment %d: %v Hz, want %v", i+1, bestF, s.want)
		}
	}
	if _, err := SIT("XX"); err == nil {
		t.Error("unknown SIT passed")
	}
}
