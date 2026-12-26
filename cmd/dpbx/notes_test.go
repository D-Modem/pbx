package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/crm"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/system/store"
)

// fakeNoteStore has two call records: 1 from a trunk, 2 between users.
type fakeNoteStore struct{}

func (fakeNoteStore) ListCalls(_ context.Context, _ int64, f store.CallFilter) ([]store.CallRow, error) {
	t := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	switch f.ID {
	case 1:
		return []store.CallRow{{ID: 1, CallID: "c1", Src: "+15551234567", Dst: "600", Trunk: "pstn", Peer: "sip:201", Disposition: "answered",
			Started: t, Answered: t, Ended: t.Add(time.Minute), Recording: "/rec/c1.wav"}}, nil
	case 2:
		return []store.CallRow{{ID: 2, CallID: "c2", Src: "201", Dst: "202", Peer: "sip:202", Disposition: "answered", Started: t}}, nil
	}
	return nil, nil
}

func (fakeNoteStore) CallTranscript(_ context.Context, _, id int64, _ string) (string, string, error) {
	return "[00:00] +15551234567: Hello.", "A call.", nil
}

// fakeSink keeps the notes.
type fakeSink struct{ notes []crm.Note }

func (f *fakeSink) AddNote(n crm.Note) { f.notes = append(f.notes, n) }

// TestCallNotes checks the notes of the transcript and analytics
// events.
func TestCallNotes(t *testing.T) {
	sink := &fakeSink{}
	events := fanOut(nil, callNotes(sink, fakeNoteStore{}, 1, slog.New(slog.DiscardHandler)))
	s := 0.5
	events("call.transcript", transcript.Result{ID: 1, State: transcript.StateDone})
	events("call.transcript", transcript.Result{ID: 1, State: transcript.StateFailed}) // no transcript
	events("call.analytics", analytics.Result{ID: 1, State: "done", Sentiment: &s, Topics: []string{"sales"}})
	events("call.analytics", analytics.Result{ID: 2, State: "done"}) // between users
	events("call.analytics", analytics.Result{ID: 3, State: "done"}) // no record
	events("call.end", nil)
	if len(sink.notes) != 2 {
		t.Fatalf("notes %+v", sink.notes)
	}
	n := sink.notes[1]
	if !n.Call.Inbound || n.Call.Number != "+15551234567" || n.Call.User != "201" || n.Call.Talk != time.Minute || !n.Call.Recording ||
		n.RecordID != 1 || n.Summary != "A call." || n.Transcript == "" || *n.Sentiment != 0.5 || n.Topics[0] != "sales" {
		t.Errorf("note %+v", n)
	}
	if fanOut(nil, nil) != nil {
		t.Error("fanOut of nothing is not nil")
	}
}
