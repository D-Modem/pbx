package webhook

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/api"
)

// receiver records the requests of a webhook. fail is the number of
// first requests that get 503.
type receiver struct {
	mu   sync.Mutex
	got  []*http.Request
	body [][]byte
	fail int
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	b, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, req)
	r.body = append(r.body, b)
	if r.fail > 0 {
		r.fail--
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

func (r *receiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

// wait waits until cond is true or 5 s pass.
func wait(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("timeout")
}

// TestDeliver checks the body, the headers, the signature and the
// event filter.
func TestDeliver(t *testing.T) {
	rcv := &receiver{}
	srv := httptest.NewServer(rcv)
	defer srv.Close()
	hub := api.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	hooks, done := Start(ctx, hub, []Config{{URL: srv.URL, Secret: "s3cret", Events: []string{"call.end"}}}, slog.New(slog.DiscardHandler))
	hub.CallStarted(core.CallInfo{ID: "c1", From: "201", Dest: "600"})
	hub.RecordCall(module.CallRecord{ID: "c1", Src: "201", Dst: "600", Disposition: "answered", Cause: 16})
	wait(t, func() bool { return hooks[0].Sent.Load() == 1 })
	cancel()
	done()
	if rcv.count() != 1 {
		t.Fatalf("got %d requests, want only call.end", rcv.count())
	}
	req, body := rcv.got[0], rcv.body[0]
	if req.Header.Get("X-DPBX-Event") != "call.end" || req.Header.Get("Content-Type") != "application/json" {
		t.Errorf("headers %v", req.Header)
	}
	if got, want := req.Header.Get("X-DPBX-Signature"), Sign("s3cret", body); got != want {
		t.Errorf("signature %q, want %q", got, want)
	}
	var e api.Event
	if err := json.Unmarshal(body, &e); err != nil || e.Record == nil || e.Record.ID != "c1" {
		t.Errorf("body %s: %v", body, err)
	}
}

// TestRetry checks that a 503 gets a new try with the same delivery
// ID, and that a 400 gets no new try.
func TestRetry(t *testing.T) {
	retries = []time.Duration{time.Millisecond, time.Millisecond}
	rcv := &receiver{fail: 1}
	srv := httptest.NewServer(rcv)
	defer srv.Close()
	h := &Hook{cfg: Config{URL: srv.URL}, client: srv.Client(), log: slog.New(slog.DiscardHandler)}
	if err := h.deliver(context.Background(), Event{Type: "call.start"}); err != nil {
		t.Fatal(err)
	}
	if rcv.count() != 2 || rcv.got[0].Header.Get("X-DPBX-Delivery") != rcv.got[1].Header.Get("X-DPBX-Delivery") {
		t.Fatalf("got %d tries", rcv.count())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400) }))
	defer bad.Close()
	h.cfg.URL = bad.URL
	if err := h.deliver(context.Background(), Event{Type: "call.start"}); err == nil {
		t.Fatal("a 400 must be an error")
	}
}

// TestValidate checks the configuration checks.
func TestValidate(t *testing.T) {
	for _, c := range []struct {
		cfg Config
		ok  bool
	}{
		{Config{URL: "https://crm.example/hook"}, true},
		{Config{URL: "http://10.0.0.5:8080/x", Events: []string{"call.start"}}, true},
		{Config{URL: "http://[fd00::5]:8080/x"}, true},
		{Config{URL: "ftp://x/y"}, false},
		{Config{URL: "https://user:pass@x/y"}, false},
		{Config{URL: "https://x/y z"}, false},
		{Config{URL: "https://x/y", Events: []string{"call.ring"}}, false},
		{Config{URL: "https://x/y", Timeout: -1}, false},
	} {
		if err := c.cfg.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.cfg, err)
		}
	}
}

// BenchmarkSign measures the signature of a body of a typical size.
func BenchmarkSign(b *testing.B) {
	body := make([]byte, 400)
	for b.Loop() {
		Sign("s3cret", body)
	}
}
