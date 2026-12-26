package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/crm"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/system/store"
)

// noteStore is the part of the database that the call notes read.
type noteStore interface {
	ListCalls(ctx context.Context, tenant int64, f store.CallFilter) ([]store.CallRow, error)
	CallTranscript(ctx context.Context, tenant, id int64, user string) (transcript, summary string, err error)
}

// noteSink gets the notes of the calls; *crm.CRM is one.
type noteSink interface{ AddNote(n crm.Note) }

// callNotes returns an event function that sends the notes of each
// call with a transcript to the CRM. It reads the call record of a
// "call.transcript" or a "call.analytics" event, and ignores the other
// events.
//
//   - sink: gets the notes.
//   - st, tenant: the database and the tenant of the call records.
func callNotes(sink noteSink, st noteStore, tenant int64, log *slog.Logger) func(kind string, data any) {
	return func(kind string, data any) {
		var (
			id  int64
			res *analytics.Result
		)
		switch d := data.(type) {
		case transcript.Result:
			if d.State != transcript.StateDone {
				return
			}
			id = d.ID
		case analytics.Result:
			id, res = d.ID, &d
		default:
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rows, err := st.ListCalls(ctx, tenant, store.CallFilter{ID: id, Limit: 1})
		if err != nil || len(rows) == 0 {
			log.Warn("crm: read the call record for the notes", "id", id, "err", err)
			return
		}
		r := rows[0]
		// A call from a user has no trunk: the call record does not
		// keep the log-in, so a call with no trunk counts as a user.
		call, ok := crm.Classify(module.CallRecord{ID: r.CallID, Src: r.Src, Dst: r.Dst, Trunk: r.Trunk, Peer: r.Peer, Authenticated: r.Trunk == "",
			Disposition: r.Disposition, Started: r.Started, Answered: r.Answered, Ended: r.Ended, Recording: r.Recording})
		if !ok {
			return // a call between users
		}
		n := crm.Note{Call: call, RecordID: id}
		if n.Transcript, n.Summary, err = st.CallTranscript(ctx, tenant, id, ""); err != nil {
			log.Warn("crm: read the transcript for the notes", "id", id, "err", err)
		}
		if res != nil {
			n.Sentiment, n.Topics, n.Keywords = res.Sentiment, res.Topics, res.Keywords
		}
		sink.AddNote(n)
	}
}

// fanOut returns an event function that calls each function that is
// not nil; nil if none is.
func fanOut(fs ...func(string, any)) func(string, any) {
	var out []func(string, any)
	for _, f := range fs {
		if f != nil {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return func(kind string, data any) {
		for _, f := range out {
			f(kind, data)
		}
	}
}
