package ai

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitModels waits until all servers leave the state "pulling".
func waitModels(t *testing.T, p *Pool) []Status {
	t.Helper()
	for range 2000 {
		st := p.Status()
		done := true
		for _, s := range st {
			if s.Models == ModelsPulling || s.Models == ModelsUnknown {
				done = false
			}
		}
		if done {
			return st
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the downloads did not end")
	return nil
}

// TestPull: a Speaches server downloads the two speech models that it
// does not have, an Ollama server pulls the language model, and a
// server with no download API is ready.
func TestPull(t *testing.T) {
	var mu sync.Mutex
	var reqs []string
	have := map[string]bool{"speaches-ai/Kokoro-82M-v1.0-ONNX": true}
	speech := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		id := strings.TrimPrefix(r.URL.Path, "/v1/models/")
		switch {
		case r.Method == http.MethodGet && have[id]:
			io.WriteString(w, `{"id":"`+id+`"}`)
		case r.Method == http.MethodGet:
			w.WriteHeader(404)
		default:
			have[id] = true
			io.WriteString(w, "Model downloaded")
		}
	}))
	defer speech.Close()
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/api/pull" || !strings.Contains(string(b), `"model":"llama3.1:8b"`) || !strings.Contains(string(b), `"stream":false`) {
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, `{"status":"success"}`)
	}))
	defer ollama.Close()
	vllm := httptest.NewServer(http.NotFoundHandler())
	defer vllm.Close()

	p, err := New(Config{ASRModel: "Systran/faster-whisper-small", TTSModel: "speaches-ai/Kokoro-82M-v1.0-ONNX", LLMModel: "llama3.1:8b", Servers: []Server{
		{URL: speech.URL, Tasks: []string{TaskASR, TaskTTS}},
		{URL: ollama.URL, Tasks: []string{TaskLLM}},
		{URL: vllm.URL, Tasks: []string{TaskLLM}},
	}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Pull(ctx)
	for i, s := range waitModels(t, p) {
		if s.Models != ModelsReady {
			t.Errorf("server %d: %q", i, s.Models)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := "GET /v1/models/Systran/faster-whisper-small POST /v1/models/Systran/faster-whisper-small GET /v1/models/speaches-ai/Kokoro-82M-v1.0-ONNX"
	if got := strings.Join(reqs, " "); got != want {
		t.Errorf("requests:\n%s\nwant:\n%s", got, want)
	}
}

// TestPullFails: a refused download shows in the status.
func TestPullFails(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(404)
			return
		}
		http.Error(w, "gated repository", http.StatusUnauthorized)
	}))
	defer s.Close()
	p, _ := New(Config{ASRModel: "org/private", TTSModel: "org/private", Servers: []Server{{URL: s.URL, Tasks: []string{TaskASR}}}}, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Pull(ctx)
	st := waitModels(t, p)
	if !strings.HasPrefix(st[0].Models, "failed: ") || !strings.Contains(st[0].Models, "HTTP 401") {
		t.Errorf("models %q", st[0].Models)
	}
}

// TestPullCloud: the model names of the OpenAI service need no
// download.
func TestPullCloud(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("request %s", r.URL) }))
	defer s.Close()
	p, _ := New(Config{Servers: []Server{{URL: s.URL, Tasks: []string{TaskASR, TaskTTS}}}}, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Pull(ctx)
	if st := waitModels(t, p); st[0].Models != ModelsReady {
		t.Errorf("models %q", st[0].Models)
	}
}
