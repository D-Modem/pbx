package analytics

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/system/store"
)

// fakeStore keeps the records in memory.
type fakeStore struct {
	pending []store.PendingAnalysis
	set     map[int64]store.Analysis
}

func (f *fakeStore) PendingAnalyses(_ context.Context, _ int64, _ time.Time, limit int) ([]store.PendingAnalysis, error) {
	var out []store.PendingAnalysis
	for _, p := range f.pending {
		if _, done := f.set[p.ID]; !done && len(out) < limit {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeStore) SetAnalysis(_ context.Context, id int64, a store.Analysis) error {
	f.set[id] = a
	return nil
}

// fakeEngine gives a fixed answer.
type fakeEngine struct {
	answer string
	err    error
	calls  int
}

func (e *fakeEngine) Chat(context.Context, string, string) (string, error) {
	e.calls++
	return e.answer, e.err
}

// frames makes the samples of 100 ms frames at 8000 Hz: loud frames
// have the level 2000, the others 0.
func frames(loud ...bool) []int16 {
	out := make([]int16, 0, len(loud)*800)
	for _, l := range loud {
		v := int16(0)
		if l {
			v = 2000
		}
		for i := range 800 {
			out = append(out, v*int16(1-2*(i%2))) // a square wave: no DC level
		}
	}
	return out
}

// span returns n frames with the value v.
func span(n int, v bool) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = v
	}
	return out
}

// conversation returns the two channels of a test call, in 100 ms
// frames: 0.5 s of ring, 1 s of the caller, 0.5 s of silence, 1 s of
// the agent with the caller in the last 0.5 s, and 0.5 s of silence.
func conversation() (left, right []int16) {
	l := append(append(append(append(span(5, false), span(10, true)...), span(10, false)...), span(5, true)...), span(5, false)...)
	r := append(append(span(20, false), span(10, true)...), span(5, false)...)
	return frames(l...), frames(r...)
}

// TestMeasure checks the speech times of a conversation.
func TestMeasure(t *testing.T) {
	l, r := conversation()
	s := measure(l, r, 8000)
	want := speechTimes{caller: 1500, agent: 1000, silence: 500, longest: 500, overtalk: 500}
	if s != want || s.callerPct() != 60 {
		t.Fatalf("measure %+v, caller %v%%", s, s.callerPct())
	}
	if s := measure(frames(span(10, false)...), frames(span(10, false)...), 8000); s != (speechTimes{}) {
		t.Errorf("quiet %+v", s)
	}
}

// BenchmarkMeasure measures the speech times of 5 minutes of a call at
// 8000 Hz.
func BenchmarkMeasure(b *testing.B) {
	l, r := conversation()
	for len(l) < 5*60*8000 {
		l, r = append(l, l...), append(r, r...)
	}
	b.SetBytes(int64(len(l) * 4))
	for b.Loop() {
		measure(l, r, 8000)
	}
}

// TestParseTranscript checks the sides of the lines.
func TestParseTranscript(t *testing.T) {
	got := parseTranscript("[00:00] 5551234: I want to Cancel.\r\nnoise\n[01:05] 201: Sorry to hear that.\n", "5551234")
	want := []line{{caller: true, text: "i want to cancel."}, {text: "sorry to hear that."}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines %+v", got)
	}
}

// TestRules checks the configuration and the matches of the keyword
// rules.
func TestRules(t *testing.T) {
	for _, r := range []Rule{{Words: []string{"x"}}, {Name: "x"}, {Name: "x", Words: []string{" "}}, {Name: "x", Words: []string{"a"}, Side: "both"}} {
		if _, err := newWorker(Config{Rules: []Rule{r}}, nil, 1, nil, "", nil, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("rule %+v: no error", r)
		}
	}
	if _, err := newWorker(Config{AlertBelow: -2}, nil, 1, nil, "", nil, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("alert_below -2: no error")
	}
	w, err := newWorker(Config{Rules: []Rule{
		{Name: "cancel", Words: []string{"cancel", "close my  account"}, Side: SideCaller},
		{Name: "sorry", Words: []string{"sorry"}, Side: SideAgent},
		{Name: "price", Words: []string{"price"}},
		{Name: "none", Words: []string{"refund"}},
	}}, nil, 1, nil, "", nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	lines := []line{
		{caller: true, text: "please cancel, close my account. not cancelled. sorry."},
		{text: "sorry, i can cancel. the price is 5."},
		{caller: true, text: "the price?"},
	}
	want := map[string]int{"cancel": 2, "sorry": 1, "price": 2}
	if got := w.match(lines); !reflect.DeepEqual(got, want) {
		t.Fatalf("match %v", got)
	}
}

// TestParseSentiment checks the answers of the model.
func TestParseSentiment(t *testing.T) {
	s, err := parseSentiment("Sure:\n```json\n{\"caller\": -1.5, \"agent\": 0.5, \"overall\": -0.25, \"topics\": [\"a\",\"b\",\"c\",\"d\"]}\n```")
	if err != nil || *s.Caller != -1 || *s.Agent != 0.5 || *s.Overall != -0.25 || len(s.Topics) != 3 {
		t.Fatalf("sentiment %+v %v", s, err)
	}
	for _, a := range []string{"no", "{bad}", "} {"} {
		if _, err := parseSentiment(a); err == nil {
			t.Errorf("%q: no error", a)
		}
	}
}

// setup makes a worker with three calls: 1 with a recording, 2 with no
// recording, 3 with no transcript lines.
func setup(t *testing.T, e *fakeEngine) (*Worker, *fakeStore, *[]string, *[]Result) {
	dir := t.TempDir()
	l, r := conversation()
	inter := make([]int16, 0, 2*len(l))
	for i := range l {
		inter = append(inter, l[i], r[i])
	}
	var b bytes.Buffer
	if err := wav.EncodeChannels(&b, inter, 8000, 2); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "a.wav")
	if err := os.WriteFile(rec, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &fakeStore{set: map[int64]store.Analysis{}}
	text := "[00:00] 5551234: I want to cancel.\n[00:02] 201: Sorry about that."
	st.pending = []store.PendingAnalysis{
		{ID: 1, CallID: "c1", Src: "5551234", Peer: "sip:201", Queue: "support", Recording: rec, Transcript: text},
		{ID: 2, CallID: "c2", Src: "5551234", Peer: "sip:201", Recording: "/etc/passwd", Transcript: text},
		{ID: 3, CallID: "c3", Src: "5551234", Transcript: "nothing"},
	}
	var kinds []string
	var results []Result
	var eng Engine
	if e != nil {
		eng = e
	}
	w, err := newWorker(Config{AlertBelow: -0.3, Rules: []Rule{
		{Name: "cancel", Words: []string{"cancel"}, Side: SideCaller, Alert: true},
		{Name: "sorry", Words: []string{"sorry"}},
	}}, st, 1, eng, dir, func(kind string, d any) {
		kinds = append(kinds, kind)
		results = append(results, d.(Result))
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return w, st, &kinds, &results
}

// TestOnce checks the analysis of the calls, the records and the
// events.
func TestOnce(t *testing.T) {
	e := &fakeEngine{answer: `{"caller": -0.6, "agent": 0.4, "overall": -0.5, "topics": ["cancel"]}`}
	w, st, kinds, results := setup(t, e)
	if n := w.Once(context.Background()); n != 3 {
		t.Fatalf("Once: %d", n)
	}
	a := st.set[1]
	if a.State != "done" || *a.Sentiment != -50 || *a.CallerSentiment != -60 || *a.AgentSentiment != 40 ||
		*a.TalkCaller != 1500 || *a.TalkAgent != 1000 || *a.Silence != 500 || *a.Overtalk != 500 ||
		!reflect.DeepEqual(a.Keywords, map[string]int{"cancel": 1, "sorry": 1}) || !reflect.DeepEqual(a.Topics, []string{"cancel"}) {
		t.Errorf("record 1: %+v", a)
	}
	if a := st.set[2]; a.State != "done" || a.TalkCaller != nil || a.Sentiment == nil { // no recording: no speech times
		t.Errorf("record 2: %+v", a)
	}
	if a := st.set[3]; a.State != "skipped" {
		t.Errorf("record 3: %+v", a)
	}
	want := []string{"call.analytics", "call.analytics_alert", "call.analytics", "call.analytics_alert", "call.analytics"}
	if !reflect.DeepEqual(*kinds, want) {
		t.Fatalf("events %v", *kinds)
	}
	r := (*results)[0]
	if r.Caller != "5551234" || r.Agent != "sip:201" || r.Queue != "support" || r.CallerTalk != 60 ||
		!reflect.DeepEqual(r.Alerts, []string{"cancel", "sentiment"}) {
		t.Errorf("result %+v", r)
	}
	if e.calls != 2 {
		t.Errorf("model calls %d", e.calls)
	}
}

// TestOnceNoServer checks that the worker stops when no AI server is
// up, and that a bad answer leaves the sentiment out.
func TestOnceNoServer(t *testing.T) {
	e := &fakeEngine{err: ai.ErrNoServer}
	w, st, _, _ := setup(t, e)
	if n := w.Once(context.Background()); n != 0 || len(st.set) != 0 {
		t.Fatalf("Once: %d, %d records", n, len(st.set))
	}
	e.err, e.answer = errors.New("down"), ""
	if n := w.Once(context.Background()); n != 3 || st.set[1].Sentiment != nil || st.set[1].TalkCaller == nil {
		t.Fatalf("Once: %d, %+v", n, st.set[1])
	}
}

// TestNoSentiment checks a worker with no language model.
func TestNoSentiment(t *testing.T) {
	w, st, _, results := setup(t, nil)
	w.Once(context.Background())
	if st.set[1].Sentiment != nil || !reflect.DeepEqual((*results)[0].Alerts, []string{"cancel"}) {
		t.Fatalf("record %+v, result %+v", st.set[1], (*results)[0])
	}
}
