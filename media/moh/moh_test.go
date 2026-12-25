package moh

import (
	"encoding/binary"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/system/sandbox"
)

// toneSamples returns seconds of a 440 Hz tone at 8000 Hz.
func toneSamples(seconds float64) []int16 {
	s := make([]int16, int(8000*seconds))
	for i := range s {
		s[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/8000))
	}
	return s
}

// writeWAV writes 8000 Hz mono 16-bit samples as a WAV file.
func writeWAV(t *testing.T, path string, s []int16) {
	t.Helper()
	data := make([]byte, 2*len(s))
	for i, v := range s {
		binary.LittleEndian.PutUint16(data[2*i:], uint16(v))
	}
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+len(data)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], 8000)
	binary.LittleEndian.PutUint32(h[28:], 16000)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(data)))
	if err := os.WriteFile(path, append(h, data...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// heard waits for music that is not silence from a listener.
func heard(t *testing.T, fill func(media.Codec, []byte) bool) bool {
	t.Helper()
	p := make([]byte, 160)
	for range 100 {
		time.Sleep(20 * time.Millisecond)
		if !fill(media.CodecPCMU, p) {
			t.Fatal("no PCMU")
		}
		for _, b := range p {
			if b != 0xff && b != 0x7f {
				return true
			}
		}
	}
	return false
}

func TestConfig(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, bad := range []ClassConfig{{}, {Files: "a", URL: "http://x"}, {URL: "ftp://x"}, {Files: "a", Network: true}} {
		if _, err := New(map[string]ClassConfig{"x": bad}, log); err == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
	s, err := New(map[string]ClassConfig{"default": {Files: t.TempDir()}}, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Listen("nothing"); err == nil {
		t.Error("no error for a class that does not exist")
	}
	if _, ok := s.Hold("nothing"); ok {
		t.Error("a hold for a class that does not exist")
	}
}

// TestFiles plays a folder of WAV files to two listeners, which share
// one player, and checks that the player stops after the last one.
func TestFiles(t *testing.T) {
	linger = 50 * time.Millisecond
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "a.wav"), toneSamples(0.5))
	s, err := New(map[string]ClassConfig{"default": {Files: dir}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	l1, _ := s.Listen("")
	l2, _ := s.Listen("default")
	if !heard(t, l1.Fill) || !heard(t, l2.Fill) {
		t.Fatal("no music")
	}
	p := make([]byte, 160)
	if l1.Fill(media.CodecClearmode, p) {
		t.Error("music for CLEARMODE")
	}
	c := s.classes["default"]
	l1.Close()
	l2.Close()
	l2.Close() // a second Close does nothing
	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	running := c.running
	c.mu.Unlock()
	if running {
		t.Error("the player runs with no listener")
	}
}

// TestCommand plays the output of a program, and checks the lazy hold.
func TestCommand(t *testing.T) {
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("no cat")
	}
	raw := filepath.Join(t.TempDir(), "music.raw")
	s16 := toneSamples(3)
	b := make([]byte, 2*len(s16))
	for i, v := range s16 {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	os.WriteFile(raw, b, 0o644)
	s, err := New(map[string]ClassConfig{"radio": {Command: []string{cat, raw}}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	h, ok := s.Hold("radio")
	if !ok {
		t.Fatal("no hold")
	}
	defer h.Close()
	c := s.classes["radio"]
	c.mu.Lock()
	if c.running {
		t.Error("the player runs before the hold")
	}
	c.mu.Unlock()
	if !heard(t, h.Fill) {
		t.Fatal("no music from the program")
	}
	h.Idle()
	c.mu.Lock()
	n := len(c.listeners)
	c.mu.Unlock()
	if n != 0 {
		t.Errorf("%d listeners after the hold", n)
	}
}

// BenchmarkFanOut measures one 20 ms chunk to 1,000 calls on hold: the
// cost of the player for each chunk.
func BenchmarkFanOut(b *testing.B) {
	c := &class{listeners: map[*Listener]struct{}{}}
	for range 1000 {
		l := &Listener{c: c, ch: make(chan *chunk, 10)}
		c.listeners[l] = struct{}{}
	}
	ck := new(chunk)
	p := make([]byte, 160)
	for b.Loop() {
		for l := range c.listeners {
			l.push(ck)
			l.Fill(media.CodecPCMU, p)
		}
	}
}

// TestStreamArgs checks that ffmpeg may open only network protocols.
func TestStreamArgs(t *testing.T) {
	args := streamArgs("https://radio.example.org/a.mp3")
	i := slices.Index(args, "-protocol_whitelist")
	if i < 0 || args[i+1] != streamProtocols || slices.Index(args, "-i") < i {
		t.Fatalf("%q", args)
	}
}

// TestURLSandbox plays a stream from an HTTP server on this host, with
// the sandbox on. The stream must play: the profile "stream" has the
// network. A program in the profile "media" must not reach the server
// when the system has network namespaces.
func TestURLSandbox(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	linger = 50 * time.Millisecond
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "a.wav"), toneSamples(5))
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	sandbox.Setup(sandbox.Config{}, nil)
	defer sandbox.Setup(sandbox.Config{Off: true}, nil)
	_, _, netns := sandbox.Status()
	t.Logf("network namespaces %v", netns)

	log := slog.New(slog.DiscardHandler)
	s, err := New(map[string]ClassConfig{"default": {URL: srv.URL + "/a.wav"}}, log)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.Listen("")
	defer l.Close()
	if !heard(t, l.Fill) {
		t.Fatal("no music from the stream")
	}

	// The same server is not available to the profile "media".
	if !netns {
		return
	}
	cmd := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-i", srv.URL+"/a.wav", "-f", "null", "-")
	done := sandbox.Apply(cmd, sandbox.Media)
	err = cmd.Run()
	done()
	if err == nil {
		t.Error("a program in the profile media reached the network")
	}
}
