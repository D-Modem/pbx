package cdr

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// TestSurveyArgs checks the values of the survey columns.
func TestSurveyArgs(t *testing.T) {
	for _, tc := range []struct {
		in   module.SurveyNote
		want string
	}{
		{module.SurveyNote{}, "[<nil> <nil> <nil>]"},
		{module.SurveyNote{Scores: []int{0, 0}, Member: "sip:201"}, "[0,0 <nil> {sip:201 true}]"},
		{module.SurveyNote{Scores: []int{5, 4, 0}, Member: "sip:201"}, "[5,4,0 450 {sip:201 true}]"},
	} {
		if got := fmt.Sprint(surveyArgs(tc.in)); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.in, got, tc.want)
		}
	}
}

// TestRecordSurvey writes a call record, then a late SMS answer, and
// reads the scores back through the queue calls of the reports.
func TestRecordSurvey(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := st.Tenant(ctx, "default", true)
	w := New(slog.New(slog.DiscardHandler), 0, NewStoreSink(st, tenant, nil))
	keyed := sample("c1")
	keyed.Peer, keyed.Survey = "sip:201", module.SurveyNote{Scores: []int{5, 4}, Member: "sip:201"}
	late := sample("c2")
	late.Peer = "sip:202"
	w.RecordCall(keyed)
	w.RecordCall(late)
	defer surveyRetry.set(10 * time.Millisecond)()
	// The record of c2 can come after the answer: the retry finds it.
	w.RecordSurvey("c2", module.SurveyNote{Scores: []int{2}, Member: "sip:202"})
	time.Sleep(50 * time.Millisecond)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	from := keyed.Started.Add(-time.Hour)
	var calls []store.QueueCall
	for range 100 {
		if calls, err = st.QueueCalls(ctx, tenant, from, from.Add(2*time.Hour)); err == nil && len(calls) == 2 && calls[1].Score == 200 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || len(calls) != 2 || calls[0].Score != 450 || calls[1].Score != 200 {
		t.Fatalf("calls %+v %v", calls, err)
	}
	stats := QueueReport(calls, 20*time.Second)
	if s := stats[0]; s.Surveys != 2 || s.Score != 3.25 || s.Agents[0].Score != 4.5 || s.Agents[1].Score != 2 {
		t.Fatalf("report %+v", s)
	}
	if text := ReportText(stats, from, from, 20*time.Second); !strings.Contains(text, "3.2 (2)") && !strings.Contains(text, "3.3 (2)") {
		t.Errorf("text:\n%s", text)
	}
}
