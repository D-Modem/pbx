package record

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// clock is a test clock that moves only when the test moves it.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// frame returns a mu-law frame of 160 samples of one value.
func frame(v int16) *media.Frame {
	f := &media.Frame{Format: media.G711u20}
	f.Payload = make([]byte, 160)
	for i := range f.Payload {
		f.Payload[i] = g711.EncodeULaw(v)
	}
	return f
}

// read returns the left and right samples of a stereo WAV file.
func read(t *testing.T, path string) (left, right []int16) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:4]) != "RIFF" || binary.LittleEndian.Uint16(b[22:]) != 2 || int(binary.LittleEndian.Uint32(b[40:])) != len(b)-44 {
		t.Fatalf("header % x", b[:44])
	}
	for i := 44; i+4 <= len(b); i += 4 {
		left = append(left, int16(binary.LittleEndian.Uint16(b[i:])))
		right = append(right, int16(binary.LittleEndian.Uint16(b[i+2:])))
	}
	return left, right
}

// TestRecord records two sides: the right side starts 100 ms later,
// and has a gap of 500 ms (hold). The sides must stay in step.
func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "call.wav")
	r, err := Create(path, 8000)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: r.start}
	r.now = c.now
	for i := range 150 { // 3 seconds
		c.t = r.start.Add(time.Duration(i) * 20 * time.Millisecond)
		r.add(Left, frame(1000))
		if i >= 5 && (i < 50 || i >= 75) {
			r.add(Right, frame(-1000))
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	left, right := read(t, path)
	if len(left) != 150*160 {
		t.Fatalf("%d samples, want %d", len(left), 150*160)
	}
	near := func(v, want int16) bool { return v > want-50 && v < want+50 }
	for i, v := range left {
		if !near(v, 1000) {
			t.Fatalf("left sample %d = %d", i, v)
		}
	}
	for _, c := range []struct {
		at   int
		want int16
	}{{0, 0}, {799, 0}, {800, -1000}, {7999, -1000}, {8000, 0}, {11999, 0}, {12000, -1000}, {23999, -1000}} {
		if !near(right[c.at], c.want) {
			t.Errorf("right sample %d = %d, want %d", c.at, right[c.at], c.want)
		}
	}
}

// TestPause checks that a paused recorder writes silence for the time
// of the pause, so that the file keeps its length.
func TestPause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pause.wav")
	r, err := Create(path, 8000)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: r.start}
	r.now = c.now
	for i := range 30 { // 600 ms; frames 10 to 19 are paused
		c.t = r.start.Add(time.Duration(i) * 20 * time.Millisecond)
		r.Pause(i >= 10 && i < 20)
		r.add(Left, frame(1000))
		r.add(Right, frame(-1000))
	}
	if r.Paused() {
		t.Fatal("still paused")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	left, right := read(t, path)
	if len(left) != 30*160 {
		t.Fatalf("%d samples, want %d", len(left), 30*160)
	}
	for _, at := range []int{0, 1599, 3200, 4799} {
		if left[at] < 950 || right[at] > -950 {
			t.Errorf("sample %d = %d %d, want audio", at, left[at], right[at])
		}
	}
	for _, at := range []int{1600, 2400, 3199} {
		if left[at] != 0 || right[at] != 0 {
			t.Errorf("sample %d = %d %d, want silence", at, left[at], right[at])
		}
	}
}

// TestTap checks that a tap records the frames that it reads and does
// not change them.
func TestTap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tap.wav")
	r, err := Create(path, 8000)
	if err != nil {
		t.Fatal(err)
	}
	p := media.NewPipe(media.G711u20, 4)
	ep := r.Tap(p, Right)
	ctx := context.Background()
	in := frame(500)
	p.WriteFrame(ctx, in)
	out, err := ep.ReadFrame(ctx)
	if err != nil || out != in {
		t.Fatalf("frame %p %v", out, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	left, right := read(t, path)
	if len(right) != 160 || right[0] < 450 || left[0] != 0 {
		t.Fatalf("%d samples, %d %d", len(right), left[0], right[0])
	}
	if _, err := Create(path, 8000); err == nil {
		t.Fatal("Create replaced a file")
	}
}

// BenchmarkAdd measures the recording of one frame of each side.
func BenchmarkAdd(b *testing.B) {
	r, err := Create(filepath.Join(b.TempDir(), "b.wav"), 8000)
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	c := &clock{t: r.start}
	r.now = c.now
	f := frame(1000)
	b.ReportAllocs()
	for b.Loop() {
		c.t = c.t.Add(20 * time.Millisecond)
		r.add(Left, f)
		r.add(Right, f)
	}
}
