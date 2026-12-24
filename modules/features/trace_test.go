package features

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// fakeTrace gives fixed last calls and keeps the text messages.
type fakeTrace struct {
	last  map[string]module.CallRecord
	texts []module.Text
}

func (f *fakeTrace) LastAnswered(user string) (module.CallRecord, bool) {
	r, ok := f.last[user]
	return r, ok
}

func (f *fakeTrace) LastCaller(user string) (module.CallRecord, bool) { return f.LastAnswered(user) }

func (f *fakeTrace) LastDialled(string) (string, bool) { return "", false }

func (f *fakeTrace) SendText(_ context.Context, target string, t module.Text) error {
	t.To = target
	f.texts = append(f.texts, t)
	return nil
}

// TestTrace checks that app.trace writes the last call of the user to
// the file and sends the text messages, that a user with no call gets
// no trace, and that a caller that did not log in cannot trace.
func TestTrace(t *testing.T) {
	orig := play
	play = func(context.Context, media.Endpoint, tone.Source) error { return nil }
	defer func() { play = orig }()

	start := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	f := &fakeTrace{last: map[string]module.CallRecord{
		"201": {ID: "abc@pstn", Src: "+15550100", Trunk: "pstn", Dst: "201", Started: start, Answered: start, Ended: start.Add(time.Minute)},
	}}
	file := filepath.Join(t.TempDir(), "trace", "trace.jsonl")
	a := &traceApp{calls: f, texter: f, cfg: TraceConfig{File: file, Notify: []string{"sip:200"}}, log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()

	call := &testCall{moduletest.Call{From: &guard.Caller{Authenticated: true, User: "201"}}}
	if err := a.run(ctx, call, nil); err != nil || !call.Answered {
		t.Fatalf("trace: answered %v, %v", call.Answered, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var tr Trace
	if err := json.Unmarshal(data, &tr); err != nil {
		t.Fatal(err)
	}
	if tr.User != "201" || tr.From != "+15550100" || tr.Trunk != "pstn" || tr.CallID != "abc@pstn" || !tr.Start.Equal(start) {
		t.Fatalf("trace line: %+v", tr)
	}
	if len(f.texts) != 1 || f.texts[0].To != "sip:200" || !strings.Contains(f.texts[0].Body, "+15550100") {
		t.Fatalf("text messages: %+v", f.texts)
	}

	none := &testCall{moduletest.Call{From: &guard.Caller{Authenticated: true, User: "202"}}}
	if err := a.run(ctx, none, nil); err != nil || !none.Answered {
		t.Fatalf("no call: answered %v, %v", none.Answered, err)
	}
	if data2, _ := os.ReadFile(file); len(data2) != len(data) {
		t.Fatal("a user with no call wrote a trace")
	}

	anon := &testCall{moduletest.Call{From: &guard.Caller{User: "201"}}}
	if err := a.run(ctx, anon, nil); err != nil || anon.Cause != causeNotAllowed {
		t.Fatalf("a caller that did not log in: cause %d, %v", anon.Cause, err)
	}
}
