package gsm

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

// readPCM reads 16-bit little-endian samples.
func readPCM(t testing.TB, name string) []int16 {
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// TestBitExact compares the encoder and the decoder with frames of
// the reference implementation (libgsm 1.0.22). The input has tones,
// noise, a loud part that clips and silence.
func TestBitExact(t *testing.T) {
	in := readPCM(t, "testdata/in.pcm")
	ref, err := os.ReadFile("testdata/ref.gsm")
	if err != nil {
		t.Fatal(err)
	}
	out := readPCM(t, "testdata/ref.pcm")
	e, d := NewEncoder(), NewDecoder()
	for k := range len(in) / FrameSamples {
		var pcm [FrameSamples]int16
		copy(pcm[:], in[k*FrameSamples:])
		want := ref[k*FrameBytes : (k+1)*FrameBytes]
		if got := e.Encode(nil, &pcm); !bytes.Equal(got, want) {
			t.Fatalf("frame %d:\n% x\n% x", k, got, want)
		}
		if err := d.Decode(&pcm, want); err != nil {
			t.Fatal(err)
		}
		for i, v := range pcm {
			if v != out[k*FrameSamples+i] {
				t.Fatalf("frame %d sample %d: %d, want %d", k, i, v, out[k*FrameSamples+i])
			}
		}
	}
}

func TestBadFrame(t *testing.T) {
	var pcm [FrameSamples]int16
	d := NewDecoder()
	if d.Decode(&pcm, make([]byte, 32)) == nil || d.Decode(&pcm, make([]byte, 33)) == nil {
		t.Error("bad frame accepted")
	}
}

func BenchmarkEncode(b *testing.B) {
	in := readPCM(b, "testdata/in.pcm")
	e := NewEncoder()
	var pcm [FrameSamples]int16
	copy(pcm[:], in)
	buf := make([]byte, 0, FrameBytes)
	b.ReportAllocs()
	for b.Loop() {
		buf = e.Encode(buf[:0], &pcm)
	}
}

func BenchmarkDecode(b *testing.B) {
	ref, _ := os.ReadFile("testdata/ref.gsm")
	d := NewDecoder()
	var pcm [FrameSamples]int16
	b.ReportAllocs()
	for b.Loop() {
		d.Decode(&pcm, ref[:FrameBytes])
	}
}
