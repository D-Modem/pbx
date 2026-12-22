package g711

import "testing"

// TestRoundTrip checks that each byte decodes and encodes to the same
// byte, except the two zeros of mu-law, which are equal.
func TestRoundTrip(t *testing.T) {
	for i := range 256 {
		b := byte(i)
		if got := EncodeULaw(DecodeULaw(b)); got != b && !(b == 0x7f && got == 0xff) {
			t.Errorf("mu-law %#02x: %d encodes to %#02x", b, DecodeULaw(b), got)
		}
		if got := EncodeALaw(DecodeALaw(b)); got != b {
			t.Errorf("A-law %#02x: %d encodes to %#02x", b, DecodeALaw(b), got)
		}
	}
}

// TestKnownValues checks values from G.711: the silence bytes and the
// largest values.
func TestKnownValues(t *testing.T) {
	for _, c := range []struct {
		s    int16
		u, a byte
	}{
		{0, 0xff, 0xd5}, {32767, 0x80, 0xaa}, {-32768, 0x00, 0x2a},
	} {
		if u := EncodeULaw(c.s); u != c.u {
			t.Errorf("mu-law(%d) = %#02x, want %#02x", c.s, u, c.u)
		}
		if a := EncodeALaw(c.s); a != c.a {
			t.Errorf("A-law(%d) = %#02x, want %#02x", c.s, a, c.a)
		}
	}
}

// TestMonotonic checks that a larger sample never encodes to a smaller
// level.
func TestMonotonic(t *testing.T) {
	prevU, prevA := DecodeULaw(EncodeULaw(-32768)), DecodeALaw(EncodeALaw(-32768))
	for s := -32768; s <= 32767; s += 7 {
		u, a := DecodeULaw(EncodeULaw(int16(s))), DecodeALaw(EncodeALaw(int16(s)))
		if u < prevU || a < prevA {
			t.Fatalf("sample %d: mu-law %d < %d or A-law %d < %d", s, u, prevU, a, prevA)
		}
		prevU, prevA = u, a
	}
}

// BenchmarkEncodeULaw measures one 20 ms frame (160 samples).
func BenchmarkEncodeULaw(b *testing.B) {
	var in [160]int16
	for i := range in {
		in[i] = int16(i * 200)
	}
	var out [160]byte
	for b.Loop() {
		for i, s := range in {
			out[i] = EncodeULaw(s)
		}
	}
}
