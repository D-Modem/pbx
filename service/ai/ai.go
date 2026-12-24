// Package ai sends the AI work of D-PBX to one or more AI servers, for
// example a server with a GPU: speech to text, text to speech and the
// language model of the summaries. The servers speak the HTTP API of
// OpenAI, which open servers such as Speaches, Ollama, vLLM and
// LocalAI also have.
//
// Pool selects the server for each request: the server that is up and
// has the fewest requests now. A server that fails is down for a short
// time, and the request goes to the next server. When all servers are
// down, the caller can use its local program.
package ai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Config is the "ai" object of the configuration file.
type Config struct {
	// Servers are the AI servers. Each request goes to one of them.
	Servers []Server `json:"servers"`
	// ASRModel is the speech-to-text model; default "whisper-1".
	ASRModel string `json:"asr_model"`
	// TTSModel is the text-to-speech model; default "tts-1".
	TTSModel string `json:"tts_model"`
	// TTSVoice is the voice of the speech; default "alloy".
	TTSVoice string `json:"tts_voice"`
	// LLMModel is the language model, for example "llama3.1:8b";
	// empty: no language model.
	LLMModel string `json:"llm_model"`
	// Timeout is the longest time of one request in seconds; default
	// 120.
	Timeout int `json:"timeout"`
	// Down is the time in seconds that a server that failed gets no
	// requests; default 30.
	Down int `json:"down"`
	// NoPull: the servers do not download the models at the start.
	NoPull bool `json:"no_pull"`
}

// Server is one AI server.
type Server struct {
	// URL is the base address, for example "http://gpu1:8000". The
	// request paths ("/v1/audio/transcriptions" and others) come after
	// it.
	URL string `json:"url"`
	// Key is the bearer token; empty sends none.
	Key string `json:"key"`
	// Tasks are the work that the server does: TaskASR, TaskTTS and
	// TaskLLM. Empty: all work. For example, a Speaches server does
	// "asr" and "tts", and an Ollama server does "llm".
	Tasks []string `json:"tasks"`
}

// The tasks of a server.
const (
	TaskASR = "asr" // speech to text
	TaskTTS = "tts" // text to speech
	TaskLLM = "llm" // the language model
)

// Status is the state of one server, for the control API.
type Status struct {
	URL      string   `json:"url"`
	Tasks    []string `json:"tasks,omitempty"`
	Up       bool     `json:"up"`
	Active   int64    `json:"active"`   // the requests that run now
	Requests int64    `json:"requests"` // all requests since the start
	Failures int64    `json:"failures"` // the requests that failed
	// Models is the state of the download of the models: "" (no
	// download), "pulling", "ready" or "failed: " and the error.
	Models string `json:"models,omitempty"`
}

// ErrNoServer tells that no server could do a request.
var ErrNoServer = errors.New("ai: no server is up")

// MaxResponse is the most bytes of one response, for example the WAV
// file of a long text.
const MaxResponse = 32 << 20

// Pool sends requests to the servers. It is safe for concurrent use.
type Pool struct {
	cfg    Config
	nodes  []*node
	client *http.Client
	log    *slog.Logger
	down   time.Duration
	now    func() time.Time // time.Now; tests change it
}

// node is the state of one server.
type node struct {
	srv       Server
	active    atomic.Int64
	requests  atomic.Int64
	failures  atomic.Int64
	downUntil atomic.Int64 // Unix nanoseconds; 0 when up
	models    atomic.Value // string: the state of the download of the models (Pull)
}

// New makes a pool and checks the configuration.
func New(cfg Config, log *slog.Logger) (*Pool, error) {
	if len(cfg.Servers) == 0 {
		return nil, errors.New("ai: no servers")
	}
	if cfg.Timeout < 0 || cfg.Down < 0 {
		return nil, errors.New("ai: timeout and down must not be negative")
	}
	if cfg.ASRModel == "" {
		cfg.ASRModel = "whisper-1"
	}
	if cfg.TTSModel == "" {
		cfg.TTSModel = "tts-1"
	}
	if cfg.TTSVoice == "" {
		cfg.TTSVoice = "alloy"
	}
	p := &Pool{cfg: cfg, log: log, now: time.Now, down: 30 * time.Second}
	if cfg.Down > 0 {
		p.down = time.Duration(cfg.Down) * time.Second
	}
	timeout := 120 * time.Second
	if cfg.Timeout > 0 {
		timeout = time.Duration(cfg.Timeout) * time.Second
	}
	p.client = &http.Client{Timeout: timeout}
	for _, s := range cfg.Servers {
		if !strings.HasPrefix(s.URL, "http://") && !strings.HasPrefix(s.URL, "https://") {
			return nil, fmt.Errorf("ai: server %q: use http:// or https://", s.URL)
		}
		s.URL = strings.TrimRight(s.URL, "/")
		for _, t := range s.Tasks {
			if t != TaskASR && t != TaskTTS && t != TaskLLM {
				return nil, fmt.Errorf("ai: server %q: unknown task %q; use asr, tts or llm", s.URL, t)
			}
		}
		p.nodes = append(p.nodes, &node{srv: s})
	}
	return p, nil
}

// Config returns the configuration with the defaults set.
func (p *Pool) Config() Config { return p.cfg }

// Status returns the state of each server, in the order of the
// configuration.
func (p *Pool) Status() []Status {
	now := p.now().UnixNano()
	out := make([]Status, len(p.nodes))
	for i, n := range p.nodes {
		out[i] = Status{URL: n.srv.URL, Tasks: n.srv.Tasks, Up: n.downUntil.Load() <= now, Active: n.active.Load(),
			Requests: n.requests.Load(), Failures: n.failures.Load()}
		out[i].Models, _ = n.models.Load().(string)
	}
	return out
}

// Request is one HTTP request to a server. Body is in memory, so that
// the pool can send it again to the next server.
type Request struct {
	Task        string // TaskASR, TaskTTS or TaskLLM; "" for any server
	Path        string // for example "/v1/audio/speech"
	ContentType string
	Body        []byte
}

// Do sends a request to the best server and returns the body of a 200
// response. On a network error, a time-out, 429 or 5xx, the server is
// down for a short time, and the request goes to the next server. Any
// other answer is an error of the request: no other server gets it.
func (p *Pool) Do(ctx context.Context, r Request) ([]byte, error) {
	tried := make(map[*node]bool, len(p.nodes))
	var errs []error
	for {
		n := p.pick(r.Task, tried)
		if n == nil {
			return nil, errors.Join(append([]error{ErrNoServer}, errs...)...)
		}
		tried[n] = true
		body, retry, err := p.send(ctx, n, r)
		if err == nil {
			return body, nil
		}
		if !retry || ctx.Err() != nil {
			return nil, err
		}
		n.failures.Add(1)
		n.downUntil.Store(p.now().Add(p.down).UnixNano())
		p.log.Warn("ai: the server failed; it is down for a short time", "server", n.srv.URL, "for", p.down, "err", err)
		errs = append(errs, err)
	}
}

// pick returns the server that does the task, is up, is not tried
// yet, and has the fewest active requests. The first of equal servers wins, so that a
// quiet system sends its work to the first server. A server is up
// again when its down time is over. With no such server, it returns
// nil.
func (p *Pool) pick(task string, tried map[*node]bool) *node {
	now := p.now().UnixNano()
	var best *node
	for _, n := range p.nodes {
		if tried[n] || n.downUntil.Load() > now || !n.does(task) {
			continue
		}
		if best == nil || n.active.Load() < best.active.Load() {
			best = n
		}
	}
	return best
}

// does tells if the server does a task.
func (n *node) does(task string) bool {
	return task == "" || len(n.srv.Tasks) == 0 || slices.Contains(n.srv.Tasks, task)
}

// send sends one request to one server. retry tells that the next
// server can try it.
func (p *Pool) send(ctx context.Context, n *node, r Request) (body []byte, retry bool, err error) {
	n.active.Add(1)
	n.requests.Add(1)
	defer n.active.Add(-1)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.srv.URL+r.Path, bytes.NewReader(r.Body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", r.ContentType)
	if n.srv.Key != "" {
		req.Header.Set("Authorization", "Bearer "+n.srv.Key)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("ai: %s: %w", n.srv.URL, err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, MaxResponse))
	if err != nil {
		return nil, true, fmt.Errorf("ai: %s: %w", n.srv.URL, err)
	}
	if resp.StatusCode != http.StatusOK {
		retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500
		return nil, retry, fmt.Errorf("ai: %s%s: %s: %s", n.srv.URL, r.Path, resp.Status, snippet(body))
	}
	return body, false, nil
}

// snippet returns the start of an error body, on one line.
func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b[:min(len(b), 200)])), " ")
	return s
}
