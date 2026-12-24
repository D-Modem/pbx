package tts

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/D-Modem/pbx/media/wav"
)

// TestMain runs the test binary as a fake speech program when
// DPBX_TTS_FAKE is set: it writes 100 samples at 16000 Hz for each
// character of the text, and appends a line to the file in
// DPBX_TTS_LOG.
func TestMain(m *testing.M) {
	if os.Getenv("DPBX_TTS_FAKE") == "" {
		os.Exit(m.Run())
	}
	text, out := os.Args[1], os.Args[2]
	if f, err := os.OpenFile(os.Getenv("DPBX_TTS_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(text + "\n")
		f.Close()
	}
	if text == "fail" {
		os.Stderr.WriteString("no voice")
		os.Exit(1)
	}
	w := os.Stdout
	if out != "-" {
		w, _ = os.Create(out)
	}
	wav.Encode(w, make([]int16, 100*len(text)), 16000)
	w.Close()
	os.Exit(0)
}

// fake returns an engine with the fake program and the path of its log.
//
//   - out: "{out}" for a file, "-" for standard output.
func fake(t *testing.T, out string) (*Engine, string) {
	log := t.TempDir() + "/log"
	t.Setenv("DPBX_TTS_FAKE", "1")
	t.Setenv("DPBX_TTS_LOG", log)
	return New(Config{Command: []string{os.Args[0], "{text}", out}}), log
}

// runs returns the texts that the fake program got.
func runs(t *testing.T, log string) []string {
	b, _ := os.ReadFile(log)
	return strings.Fields(string(b))
}

func TestSpeak(t *testing.T) {
	for _, out := range []string{"{out}", "-"} {
		e, log := fake(t, out)
		var wg sync.WaitGroup
		for range 8 { // the same text at the same time: one run
			wg.Go(func() {
				s, err := e.Speak(context.Background(), " hello\x07 ")
				if err != nil || len(s) != 50*len("hello") {
					t.Errorf("%s: %d samples, %v", out, len(s), err)
				}
			})
		}
		wg.Wait()
		if _, err := e.Speak(context.Background(), "hello"); err != nil {
			t.Fatal(err)
		}
		if got := runs(t, log); len(got) != 1 || got[0] != "hello" {
			t.Errorf("%s: runs %q, want one run of hello", out, got)
		}
	}
}

func TestSpeakErrors(t *testing.T) {
	e, log := fake(t, "{out}")
	if _, err := e.Speak(context.Background(), "fail"); err == nil || !strings.Contains(err.Error(), "no voice") {
		t.Errorf("err %v, want the message of the program", err)
	}
	if _, err := e.Speak(context.Background(), "fail"); err == nil {
		t.Error("a failure is in the cache")
	}
	if len(runs(t, log)) != 2 {
		t.Error("a failed text did not run again")
	}
	if _, err := e.Speak(context.Background(), strings.Repeat("a", MaxText+1)); err == nil {
		t.Error("no error for a long text")
	}
	if s, err := e.Speak(context.Background(), "  "); s != nil || err != nil {
		t.Error("an empty text did not give no speech")
	}
}

// TestCacheSize checks that the cache drops the oldest text.
func TestCacheSize(t *testing.T) {
	e := New(Config{})
	for i := range cacheSize + 1 {
		e.add(strings.Repeat("x", i+1), nil)
	}
	if _, ok := e.cache["x"]; ok || len(e.cache) != cacheSize {
		t.Errorf("%d texts; the oldest is there: %v", len(e.cache), ok)
	}
}

// remote is a fake Remote: it returns 10 ms at 24000 Hz for each
// character, or err when set.
type remote struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (r *remote) Speak(_ context.Context, text string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	var b strings.Builder
	wav.Encode(&b, make([]int16, 240*len(text)), 24000)
	return []byte(b.String()), nil
}

// TestRemote: the remote servers make the speech and the cache keeps
// it. When they fail, the program makes it, and the cache does not
// keep it, so that the next request asks the servers again.
func TestRemote(t *testing.T) {
	e, log := fake(t, "{out}")
	r := &remote{}
	e.remote = r
	a, err := e.Speak(context.Background(), "abc")
	if err != nil || len(a) != 240 { // 30 ms at 8000 Hz
		t.Fatalf("remote: %d samples, %v", len(a), err)
	}
	e.Speak(context.Background(), "abc")
	if r.calls != 1 || len(runs(t, log)) != 0 {
		t.Errorf("cache: %d calls, runs %v", r.calls, runs(t, log))
	}
	r.err = context.DeadlineExceeded
	a, err = e.Speak(context.Background(), "xyz")
	if err != nil || len(a) != 150 { // 300 samples at 16000 Hz
		t.Fatalf("fallback: %d samples, %v", len(a), err)
	}
	r.err = nil
	e.Speak(context.Background(), "xyz")
	if r.calls != 3 || len(runs(t, log)) != 1 {
		t.Errorf("no cache of the fallback: %d calls, runs %v", r.calls, runs(t, log))
	}
}
