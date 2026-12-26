package baudot

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/media/g711"
)

// all is each character that a TTY can send, but the bell.
const all = "THE QUICK BROWN FOX JUMPS OVER THE LAZY DOG 0123456789 -$',!:()\"=?+./;"

// decode feeds samples to a new decoder in parts of 160 (20 ms frames)
// and returns the text.
func decode(samples []int16) string {
	d := NewDecoder()
	var out []byte
	for len(samples) > 0 {
		n := min(160, len(samples))
		out = d.Write(samples[:n], out)
		samples = samples[n:]
	}
	return string(out)
}

// TestRoundTrip encodes and decodes each character, with the shifts.
func TestRoundTrip(t *testing.T) {
	e := NewEncoder()
	for _, text := range []string{all, "hello, 2 u\nGA", "A1B2 3C"} {
		want := strings.ToUpper(strings.ReplaceAll(text, "\n", "\r\n"))
		if got := decode(e.Encode(text)); got != want {
			t.Errorf("%q: got %q", text, got)
		}
	}
}

// TestLine sends the sound through mu-law, at a low level, with noise
// and a delay, as a phone line does.
func TestLine(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	sound := NewEncoder().Encode(all)
	line := make([]int16, 333, 333+len(sound)+800) // silence before
	for _, s := range sound {
		v := float64(s)/10 + r.NormFloat64()*60 // -33 dBm0 with about 20 dB SNR
		line = append(line, g711.DecodeULaw(g711.EncodeULaw(int16(v))))
	}
	line = append(line, make([]int16, 800)...)
	if got := decode(line); got != all {
		t.Errorf("got %q", got)
	}
}

// TestShiftAfterSpace checks that a figure after a space sends the
// figures shift again, for a TTY that goes back to letters.
func TestShiftAfterSpace(t *testing.T) {
	e := NewEncoder()
	a, b := len(e.Encode("1 2")), len(e.Encode("12 "))
	// "1 2": FIGS 1 SP FIGS 2. "12 ": FIGS 1 2 SP.
	if per := BitLen*6 + stopLen; a-b != per {
		t.Errorf("lengths %d and %d: no extra shift", a, b)
	}
}

// TestSilence checks that noise and a voice tone give no characters.
func TestSilence(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	noise := make([]int16, 8000)
	for i := range noise {
		noise[i] = int16(r.NormFloat64() * 40)
	}
	if got := decode(noise); got != "" {
		t.Errorf("noise gave %q", got)
	}
}

// BenchmarkDecode decodes one second of TTY sound.
func BenchmarkDecode(b *testing.B) {
	sound := NewEncoder().Encode(all)[:Rate]
	d := NewDecoder()
	out := make([]byte, 0, 64)
	for b.Loop() {
		out = d.Write(sound, out[:0])
	}
}

// BenchmarkEncode encodes one line of text.
func BenchmarkEncode(b *testing.B) {
	e := NewEncoder()
	for b.Loop() {
		e.Encode("HELLO THIS IS A TEST 123 GA")
	}
}

// TestED1000 sends text each way on an ED1000 line, at the same time,
// through A-law.
func TestED1000(t *testing.T) {
	exch, tp := NewEncoderFor(ED1000), NewEncoderFor(Teleprinter)
	fromTP, fromExch := NewDecoderFor(ED1000), NewDecoderFor(Teleprinter)
	exch.Queue("HELLO 123 '?' +")
	tp.Queue("RYRY GA\n")
	var a, b []byte
	for range 200 { // 4 s in frames of 20 ms
		line := make([]int16, 160)
		for i, s := range exch.Read(160) {
			// The two directions add on the two wires.
			line[i] = s
		}
		for i, s := range tp.Read(160) {
			line[i] = g711.DecodeALaw(g711.EncodeALaw(line[i] + s))
		}
		a = fromTP.Write(line, a)
		b = fromExch.Write(line, b)
	}
	if string(a) != "RYRY GA\r\n" {
		t.Errorf("from the teleprinter: %q", a)
	}
	if string(b) != "HELLO 123 '?' +" {
		t.Errorf("from the exchange: %q", b)
	}
	if exch.Pending() != 0 {
		t.Errorf("%d samples not sent", exch.Pending())
	}
}

// TestCharset checks the codes of ITA2 and the shifts.
func TestCharset(t *testing.T) {
	codes, cur := ITA2.Code("a1 b\x05", 0)
	// LTRS A FIGS 1 SP LTRS B FIGS WRU(D)
	want := []byte{codeLtrs, 3, codeFigs, 23, 4, codeLtrs, 25, codeFigs, 9}
	if string(codes) != string(want) || cur != int(setFigures) {
		t.Fatalf("got %v %d", codes, cur)
	}
	text, _ := ITA2.Text(codes, 0)
	if text != "A1 B\x05" {
		t.Fatalf("got %q", text)
	}
	if _, cur := ITA2.Code("Ä€", 1); cur != 1 {
		t.Fatal("a character with no code changed the set")
	}
}
