package callerid

import (
	"bytes"
	"math"
	"testing"
	"time"
)

// demodulate decodes FSK sound to bytes: it compares the power of the
// mark and the space frequency over one bit, and reads the bytes as a
// UART does. It is the reference receiver of the tests.
func demodulate(m FSK, pcm []int16) []byte {
	const win = 7 // about one bit
	bits := make([]bool, len(pcm))
	for i := range pcm {
		var mi, mq, si, sq float64
		for k := max(0, i-win+1); k <= i; k++ {
			t := float64(k) / rate
			x := float64(pcm[k])
			mi += x * math.Cos(2*math.Pi*m.Mark*t)
			mq += x * math.Sin(2*math.Pi*m.Mark*t)
			si += x * math.Cos(2*math.Pi*m.Space*t)
			sq += x * math.Sin(2*math.Pi*m.Space*t)
		}
		bits[i] = mi*mi+mq*mq > si*si+sq*sq
	}
	per := float64(rate) / baud
	var out []byte
	// Wait for 10 marks, then read each start bit.
	marks := 0
	for i := 0; i < len(bits); {
		if bits[i] {
			marks++
			i++
			continue
		}
		if marks < int(10*per) && len(out) == 0 {
			marks = 0
			i++
			continue
		}
		// The start bit begins at i: sample each bit at its centre,
		// The edge that the filter shows is already late by half a window.
		at := func(n int) bool { return bits[min(len(bits)-1, i+int(per*(float64(n)+0.5)))] }
		var b byte
		for n := range 8 {
			if at(1 + n) {
				b |= 1 << n
			}
		}
		if !at(9) {
			return out // no stop bit
		}
		out = append(out, b)
		i += int(per * 9.5)
		for i < len(bits) && bits[i] {
			i++
		}
	}
	return out
}

// TestRoundTrip modulates messages and decodes them again.
func TestRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 26, 9, 5, 0, 0, time.UTC)
	for _, m := range []FSK{Bell202, V23} {
		for _, msg := range [][]byte{
			Info{Time: at, Number: "+1 (555) 010-0199", Name: "Ada Lovelace"}.MDMF(),
			Info{Time: at, Private: true}.MDMF(),
			MWI(true),
			ADSI(TypeADSIDisplay, 1, []byte("HELLO")),
		} {
			pcm := m.Modulate(nil, SeizureBits, OnHookMarks, msg)
			if want := Samples(SeizureBits, OnHookMarks, len(msg)); len(pcm) != want {
				t.Errorf("Samples: got %d, want %d", want, len(pcm))
			}
			// The data follows the seizure and the marks.
			got := demodulate(m, pcm[Samples(SeizureBits, 0, 0)-30:])
			if !bytes.Equal(got, msg) {
				t.Errorf("%v: got % x, want % x", m, got, msg)
			}
		}
	}
}

// TestMDMF checks the bytes of a call setup message.
func TestMDMF(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	got := Info{Time: at, Number: "5550100", Name: "A Very Long Name That Ends"}.MDMF()
	want := []byte{0x80, 0x22,
		0x01, 8, '0', '1', '0', '2', '0', '3', '0', '4',
		0x02, 7, '5', '5', '5', '0', '1', '0', '0',
		0x07, 15, 'A', ' ', 'V', 'e', 'r', 'y', ' ', 'L', 'o', 'n', 'g', ' ', 'N', 'a', 'm'}
	want[1] = byte(len(want) - 2)
	want = append(want, checksum(want))
	if !bytes.Equal(got, want) {
		t.Errorf("got  % x\nwant % x", got, want)
	}
	var sum byte
	for _, b := range got {
		sum += b
	}
	if sum != 0 {
		t.Errorf("checksum: the sum is %d", sum)
	}
	// No number and no name: out of area.
	got = Info{Time: at}.MDMF()
	if !bytes.Contains(got, []byte{0x04, 1, 'O'}) || !bytes.Contains(got, []byte{0x08, 1, 'O'}) {
		t.Errorf("absent: % x", got)
	}
}

// TestMWIAndADSI checks the fixed messages.
func TestMWIAndADSI(t *testing.T) {
	if got, want := MWI(true), []byte{0x82, 3, 0x0b, 1, 0xff, 0x70}; !bytes.Equal(got, want) {
		t.Errorf("MWI on: % x", got)
	}
	if got, want := MWI(false), []byte{0x82, 3, 0x0b, 1, 0x00, 0x6f}; !bytes.Equal(got, want) {
		t.Errorf("MWI off: % x", got)
	}
	if got, want := ADSI(TypeADSIDisplay, 1, []byte{0x89}), []byte{0x84, 2, 1, 0x89, 0xf0}; !bytes.Equal(got, want) {
		t.Errorf("ADSI: % x", got)
	}
}

// TestTones checks the lengths of the alert tones.
func TestTones(t *testing.T) {
	if n := len(CAS()); n != 640 {
		t.Errorf("CAS: %d samples", n)
	}
	if n := len(SAS()); n != 2400 {
		t.Errorf("SAS: %d samples", n)
	}
}

// BenchmarkModulate measures the sound of one caller ID message.
func BenchmarkModulate(b *testing.B) {
	msg := Info{Time: time.Now(), Number: "5550100", Name: "Ada Lovelace"}.MDMF()
	buf := make([]int16, 0, Samples(SeizureBits, OnHookMarks, len(msg)))
	for b.Loop() {
		buf = Bell202.Modulate(buf[:0], SeizureBits, OnHookMarks, msg)
	}
}

// TestADSIScreen checks the display commands of a screen.
func TestADSIScreen(t *testing.T) {
	got := ADSIScreen([]string{"Hi", "a line that is longer than twenty", "3", "4", "5"}, AlignLeft)
	want := []byte{0x82, 6, 1, 0x40, 0xff, 'H', 'i', 0xff}
	if !bytes.HasPrefix(got, want) {
		t.Errorf("line 1: % x", got[:len(want)])
	}
	if !bytes.Contains(got, append([]byte{0x82, 24, 2, 0x40, 0xff}, "a line that is longe"...)) {
		t.Errorf("line 2 must have 20 characters: % x", got)
	}
	if bytes.Contains(got, []byte{0x82, 4, 5}) {
		t.Error("a fifth line must be dropped")
	}
	if !bytes.HasSuffix(got, []byte{0x83, 1, 1, 0x87, 1, 0}) {
		t.Errorf("end: % x", got[len(got)-6:])
	}
	msg := ADSI(TypeADSIDisplay, 1, got)
	if d := demodulate(Bell202, Bell202.Modulate(nil, 0, 180, msg)); !bytes.Equal(d, msg) {
		t.Errorf("round trip: % x", d)
	}
}
