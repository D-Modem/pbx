package ppp

import (
	"bytes"
	"io"
	"math/rand/v2"
	"testing"
)

// TestFCS checks the FCS with the example of RFC 1662: the FCS of a
// frame followed by its FCS is fcsGood.
func TestFCS(t *testing.T) {
	p := []byte{0xff, 0x03, 0xc0, 0x21, 0x01, 0x01, 0x00, 0x04}
	f := ^fcs16(fcsInit, p)
	if got := fcs16(fcsInit, append(p, byte(f), byte(f>>8))); got != fcsGood {
		t.Fatalf("FCS of the frame and its FCS = %#04x, want %#04x", got, fcsGood)
	}
}

// TestFrameRoundTrip writes random frames with each ACCM and reads them
// back.
func TestFrameRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, accm := range []uint32{0xffffffff, 0, 0x000a0000} {
		var stream bytes.Buffer
		w := NewWriter(&stream)
		w.SetACCM(accm)
		var frames [][]byte
		for range 200 {
			p := make([]byte, 1+rng.IntN(1500))
			for i := range p {
				p[i] = byte(rng.Uint32())
			}
			frames = append(frames, p)
			if err := w.WriteFrame(p); err != nil {
				t.Fatal(err)
			}
		}
		if n := bytes.Count(stream.Bytes(), []byte{flagByte}); n != 2*len(frames) {
			t.Fatalf("%d flag bytes, want %d: a flag in the data is not escaped", n, 2*len(frames))
		}
		if accm == 0xffffffff && bytes.ContainsFunc(stream.Bytes(), func(r rune) bool { return r < 0x20 }) {
			t.Fatal("a control character is not escaped")
		}
		r := NewReader(&stream)
		for i, want := range frames {
			got, err := r.ReadFrame()
			if err != nil {
				t.Fatalf("ACCM %#x frame %d: %v", accm, i, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("ACCM %#x frame %d differs", accm, i)
			}
		}
		if _, err := r.ReadFrame(); err != io.EOF {
			t.Fatalf("after the frames: %v, want EOF", err)
		}
	}
}

// TestReaderDropsBadFrames checks that a frame with a bad FCS, noise
// and a frame that is too long do not come out, and that the next good
// frame does.
func TestReaderDropsBadFrames(t *testing.T) {
	var good bytes.Buffer
	NewWriter(&good).WriteFrame([]byte("good frame"))
	var bad bytes.Buffer
	NewWriter(&bad).WriteFrame([]byte("bad frame"))
	b := bad.Bytes()
	b[3] ^= 0x01 // a line error

	var stream bytes.Buffer
	stream.Write(b)
	stream.Write([]byte{flagByte, 1, 2, flagByte})                                         // noise
	stream.Write(append(append([]byte{flagByte}, make([]byte, MaxFrame+10)...), flagByte)) // too long
	stream.Write(good.Bytes())
	r := NewReader(&stream)
	got, err := r.ReadFrame()
	if err != nil || string(got) != "good frame" {
		t.Fatalf("got %q %v, want the good frame", got, err)
	}
	if n := r.BadFCS.Load(); n != 1 {
		t.Errorf("BadFCS = %d, want 1", n)
	}
}

func FuzzReader(f *testing.F) {
	var b bytes.Buffer
	NewWriter(&b).WriteFrame([]byte{0xff, 0x03, 0xc0, 0x21, 1, 1, 0, 4})
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		for {
			if _, err := r.ReadFrame(); err != nil {
				return
			}
		}
	})
}

// BenchmarkFrameRoundTrip writes and reads one 1500-byte frame of
// random data with the default ACCM.
func BenchmarkFrameRoundTrip(b *testing.B) {
	p := make([]byte, 1500)
	for i := range p {
		p[i] = byte(i * 7)
	}
	var stream bytes.Buffer
	w := NewWriter(&stream)
	r := NewReader(&stream)
	b.SetBytes(int64(len(p)))
	b.ReportAllocs()
	for b.Loop() {
		w.WriteFrame(p)
		if _, err := r.ReadFrame(); err != nil {
			b.Fatal(err)
		}
	}
}
