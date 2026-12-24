package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// server starts a test AI server. h answers each request; the count
// tells how many requests came.
func server(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s, &n
}

// pool makes a pool of the URLs.
func pool(t *testing.T, cfg Config, urls ...string) *Pool {
	t.Helper()
	for _, u := range urls {
		cfg.Servers = append(cfg.Servers, Server{URL: u, Key: "k"})
	}
	p, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ok(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }
}

func TestNewChecks(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, cfg := range []Config{
		{},
		{Servers: []Server{{URL: "gpu1:8000"}}},
		{Servers: []Server{{URL: "http://gpu1"}}, Timeout: -1},
		{Servers: []Server{{URL: "http://gpu1", Tasks: []string{"video"}}}},
	} {
		if _, err := New(cfg, log); err == nil {
			t.Errorf("New(%+v): no error", cfg)
		}
	}
	p, err := New(Config{Servers: []Server{{URL: "http://gpu1:8000/"}}}, log)
	if err != nil {
		t.Fatal(err)
	}
	if c := p.Config(); c.ASRModel != "whisper-1" || c.TTSModel != "tts-1" || c.TTSVoice != "alloy" {
		t.Errorf("defaults: %+v", c)
	}
	if u := p.Status()[0].URL; u != "http://gpu1:8000" {
		t.Errorf("url %q", u)
	}
}

// TestFailover: a server that fails is down, and the next server does
// the work. After the down time, the first server gets work again.
func TestFailover(t *testing.T) {
	bad, badN := server(t, status(http.StatusServiceUnavailable))
	good, goodN := server(t, ok("hello"))
	p := pool(t, Config{}, bad.URL, good.URL)
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }

	for range 3 {
		b, err := p.Do(context.Background(), Request{Path: "/x"})
		if err != nil || string(b) != "hello" {
			t.Fatalf("Do: %q %v", b, err)
		}
	}
	if badN.Load() != 1 || goodN.Load() != 3 {
		t.Errorf("requests: bad %d, good %d", badN.Load(), goodN.Load())
	}
	st := p.Status()
	if st[0].Up || st[0].Failures != 1 || !st[1].Up || st[1].Requests != 3 {
		t.Errorf("status: %+v", st)
	}
	now = now.Add(31 * time.Second)
	p.Do(context.Background(), Request{Path: "/x"})
	if badN.Load() != 2 {
		t.Errorf("after the down time: bad %d", badN.Load())
	}
}

// TestAllDown: with no server up, Do returns ErrNoServer.
func TestAllDown(t *testing.T) {
	bad, _ := server(t, status(http.StatusInternalServerError))
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	p := pool(t, Config{}, bad.URL, closed.URL)
	_, err := p.Do(context.Background(), Request{Path: "/x"})
	if !errors.Is(err, ErrNoServer) {
		t.Fatalf("err %v", err)
	}
	// Both are down now: no request goes out.
	if _, err := p.Do(context.Background(), Request{Path: "/x"}); !errors.Is(err, ErrNoServer) {
		t.Fatalf("err %v", err)
	}
}

// TestBadRequest: a 400 answer is an error of the request; the next
// server does not get it, and the server stays up.
func TestBadRequest(t *testing.T) {
	a, _ := server(t, status(http.StatusBadRequest))
	b, bN := server(t, ok("x"))
	p := pool(t, Config{}, a.URL, b.URL)
	if _, err := p.Do(context.Background(), Request{Path: "/x"}); err == nil || errors.Is(err, ErrNoServer) {
		t.Fatalf("err %v", err)
	}
	if bN.Load() != 0 || !p.Status()[0].Up {
		t.Errorf("second server %d, status %+v", bN.Load(), p.Status())
	}
}

// TestLeastActive: a new request goes to the server with the fewest
// active requests.
func TestLeastActive(t *testing.T) {
	release := make(chan struct{})
	slow, slowN := server(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	fast, fastN := server(t, ok("x"))
	p := pool(t, Config{}, slow.URL, fast.URL)
	done := make(chan struct{})
	go func() { p.Do(context.Background(), Request{Path: "/x"}); close(done) }()
	for p.Status()[0].Active == 0 {
		time.Sleep(time.Millisecond)
	}
	p.Do(context.Background(), Request{Path: "/x"})
	close(release)
	<-done
	if slowN.Load() != 1 || fastN.Load() != 1 {
		t.Errorf("slow %d, fast %d", slowN.Load(), fastN.Load())
	}
}

func TestTranscribe(t *testing.T) {
	s, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		r.ParseMultipartForm(1 << 20)
		_, fh, _ := r.FormFile("file")
		io.WriteString(w, r.FormValue("model")+" "+r.FormValue("language")+" "+fh.Filename)
	})
	p := pool(t, Config{ASRModel: "large-v3"}, s.URL)
	got, err := p.Transcribe(context.Background(), []byte("RIFF"), "en")
	if err != nil || got != "large-v3 en audio.wav" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestSpeak(t *testing.T) {
	s, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/audio/speech" || req["voice"] != "af_heart" || req["response_format"] != "wav" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		io.WriteString(w, "WAV:"+req["input"])
	})
	p := pool(t, Config{TTSVoice: "af_heart"}, s.URL)
	got, err := p.Speak(context.Background(), "hi")
	if err != nil || string(got) != "WAV:hi" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestChat(t *testing.T) {
	s, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/chat/completions" || req.Model != "llama" || len(req.Messages) != 2 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":" `+strings.ToUpper(req.Messages[1].Content)+` "}}]}`)
	})
	p := pool(t, Config{LLMModel: "llama"}, s.URL)
	got, err := p.Chat(context.Background(), "sys", "summary")
	if err != nil || got != "SUMMARY" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := pool(t, Config{}, s.URL).Chat(context.Background(), "", ""); !errors.Is(err, ErrNoModel) {
		t.Errorf("no model: %v", err)
	}
}

// BenchmarkPick measures the choice of a server among 8.
func BenchmarkPick(b *testing.B) {
	cfg := Config{}
	for range 8 {
		cfg.Servers = append(cfg.Servers, Server{URL: "http://gpu"})
	}
	p, _ := New(cfg, slog.New(slog.DiscardHandler))
	tried := map[*node]bool{}
	b.ReportAllocs()
	for b.Loop() {
		p.pick(TaskASR, tried)
	}
}

// TestTasks: a request goes only to the servers that do its task.
func TestTasks(t *testing.T) {
	speech, speechN := server(t, ok("text"))
	llm, llmN := server(t, ok(`{"choices":[{"message":{"content":"sum"}}]}`))
	p, err := New(Config{LLMModel: "m", Servers: []Server{
		{URL: speech.URL, Tasks: []string{TaskASR, TaskTTS}},
		{URL: llm.URL, Tasks: []string{TaskLLM}},
	}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := p.Chat(context.Background(), "", "x"); err != nil || got != "sum" {
		t.Fatalf("chat %q %v", got, err)
	}
	if got, err := p.Transcribe(context.Background(), nil, ""); err != nil || got != "text" {
		t.Fatalf("asr %q %v", got, err)
	}
	if speechN.Load() != 1 || llmN.Load() != 1 {
		t.Errorf("speech %d, llm %d", speechN.Load(), llmN.Load())
	}
}
