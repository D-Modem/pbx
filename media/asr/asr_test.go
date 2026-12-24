package asr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/wav"
)

// tone returns n samples of a loud square wave.
func tone(n int) []int16 {
	p := make([]int16, n)
	for i := range p {
		p[i] = 8000
		if i/20%2 == 0 {
			p[i] = -8000
		}
	}
	return p
}

func TestCommand(t *testing.T) {
	e, err := New(Config{Command: []string{"sh", "-c", `test -s "$0" && printf 'hello\n  world [%s]\n' "$1"`, "{in}", "{lang}"}, Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Recognize(context.Background(), tone(800), "")
	if err != nil || got != "hello world [en]" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := e.Recognize(context.Background(), nil, ""); got != "" || err != nil {
		t.Errorf("no audio: %q, %v", got, err)
	}
	if _, err := e.Recognize(context.Background(), tone(800), "en; rm"); err == nil {
		t.Error("bad language accepted")
	}
	e, _ = New(Config{Command: []string{"sh", "-c", "echo broken >&2; exit 3"}})
	if _, err := e.Recognize(context.Background(), tone(800), ""); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("failed program: %v", err)
	}
}

func TestURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.FormValue("model") != "small" || r.FormValue("language") != "de" ||
			r.FormValue("response_format") != "text" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b, _ := io.ReadAll(f)
		samples, rate, err := wav.Decode(strings.NewReader(string(b)))
		if err != nil || rate != Rate || len(samples) != 800 {
			http.Error(w, "bad wav", http.StatusBadRequest)
			return
		}
		io.WriteString(w, " guten tag\n")
	}))
	defer srv.Close()
	e, err := New(Config{URL: srv.URL, Model: "small", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Recognize(context.Background(), tone(800), "de"); err != nil || got != "guten tag" {
		t.Fatalf("got %q, %v", got, err)
	}
	e, _ = New(Config{URL: srv.URL})
	if _, err := e.Recognize(context.Background(), tone(800), "de"); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("refused request: %v", err)
	}
}

func TestConfig(t *testing.T) {
	for _, c := range []Config{{}, {Command: []string{"x"}, URL: "http://a"}, {URL: "ftp://a"}} {
		if _, err := New(c); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

func TestDetector(t *testing.T) {
	quiet := make([]int16, 160)
	// Speech, then quiet: done after the silence time.
	d := &Detector{Silence: 200 * time.Millisecond}
	if d.Feed(tone(1600)) || d.Feed(make([]int16, 1440)) || !d.Feed(quiet) || !d.Heard() {
		t.Error("speech then 200 ms of quiet")
	}
	// No speech: done after NoInput.
	d = &Detector{NoInput: time.Second}
	if d.Feed(make([]int16, 7840)) || !d.Feed(quiet) || d.Heard() {
		t.Error("1 s of quiet")
	}
	// Blocks of any size.
	d = &Detector{Silence: 100 * time.Millisecond}
	for _, n := range []int{7, 300, 1293} {
		d.Feed(tone(n))
	}
	if !d.Heard() {
		t.Error("speech in odd blocks")
	}
}

func BenchmarkDetector(b *testing.B) {
	p := tone(160)
	d := &Detector{}
	b.ReportAllocs()
	for b.Loop() {
		d.Feed(p)
	}
}

// remote is a fake Remote. err is its answer when set.
type remote struct {
	err   error
	calls int
}

func (r *remote) Transcribe(_ context.Context, wavFile []byte, lang string) (string, error) {
	r.calls++
	if r.err != nil {
		return "", r.err
	}
	return " gpu\n" + lang + " ", nil
}

// TestRemote: the remote servers do the work first; when they fail, the
// program does it.
func TestRemote(t *testing.T) {
	r := &remote{}
	e, err := NewRemote(r, &Config{Command: []string{"echo", "cpu"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Recognize(context.Background(), tone(800), "en"); err != nil || got != "gpu en" {
		t.Fatalf("remote: %q %v", got, err)
	}
	r.err = io.ErrUnexpectedEOF
	if got, err := e.Recognize(context.Background(), tone(800), "en"); err != nil || got != "cpu" {
		t.Fatalf("fallback: %q %v", got, err)
	}
	// With no local engine, the error of the servers comes back.
	e, _ = NewRemote(r, nil)
	if _, err := e.Recognize(context.Background(), tone(800), ""); err != io.ErrUnexpectedEOF {
		t.Errorf("no fallback: %v", err)
	}
	if _, err := NewRemote(r, &Config{}); err == nil {
		t.Error("bad fallback accepted")
	}
}
