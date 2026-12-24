// Package notice finds the events of the event hub (system/api) that a
// person must know about, and gives each one short text. The chat
// alerts and the helpdesk tickets use it.
package notice

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/D-Modem/pbx/system/api"
)

// The kinds of notices.
const (
	Missed    = "missed"    // a call from a trunk that nobody answered
	Voicemail = "voicemail" // a new voicemail message
	Emergency = "emergency" // an emergency call from the site
	Quality   = "quality"   // a call with a low MOS
	Call      = "call"      // a call from a trunk, when it starts
	Alert     = "alert"     // a mass notification of app.alert
)

// Kinds are all the kinds, in the order of the docs.
var Kinds = []string{Missed, Voicemail, Emergency, Quality, Call, Alert}

// Notice is one thing that happened.
type Notice struct {
	Kind     string
	Number   string    // the dialled number or the mailbox; empty for emergency and quality
	From     string    // the caller ID; empty if not known
	FromName string    // the caller name; empty if not known
	Time     time.Time // when it happened
	Text     string    // one line, for example "Missed call from 5551234 to 200 at 14:05"
	Seconds  int       // the length of the call or of the message; 0 if not known
}

// Caller returns the caller for a text: the name and the number, the
// number, or "an unknown number".
func (n Notice) Caller() string {
	from := cmp.Or(n.From, "an unknown number")
	if n.FromName != "" {
		return n.FromName + " (" + from + ")"
	}
	return from
}

// From returns the notice of an event, and false for an event that
// is not a notice.
//
//   - minMOS: a call under this MOS is a quality notice.
func From(e api.Event, minMOS float64) (Notice, bool) {
	switch {
	case e.Type == "call.start" && e.Call != nil && e.Call.Trunk != "":
		c := e.Call
		n := Notice{Kind: Call, Number: c.Dest, From: c.From, Time: c.Start}
		n.Text = fmt.Sprintf("Call from %s to %s", n.Caller(), c.Dest)
		return n, true
	case e.Type == "call.end" && e.Record != nil:
		rec := e.Record
		if rec.Trunk != "" && rec.Answered == nil && rec.Mode != "data" {
			n := Notice{Kind: Missed, Number: rec.Dst, From: rec.Src, Time: rec.Started}
			n.Text = fmt.Sprintf("Missed call from %s to %s at %s", n.Caller(), rec.Dst, rec.Started.Local().Format("15:04"))
			return n, true
		}
		if q := worst(rec); q > 0 && q < minMOS {
			d := rec.Ended.Sub(rec.Started).Round(time.Second)
			n := Notice{Kind: Quality, From: rec.Src, Time: rec.Started, Seconds: int(d / time.Second)}
			n.Text = fmt.Sprintf("Poor call quality (MOS %.1f): %s to %s, %s", q, n.Caller(), rec.Dst, d)
			return n, true
		}
	case e.Type == "voicemail.message":
		var m struct {
			Mailbox  string    `json:"mailbox"`
			From     string    `json:"from"`
			FromName string    `json:"from_name"`
			Time     time.Time `json:"time"`
			Seconds  int       `json:"seconds"`
		}
		if !decode(e.Data, &m) {
			return Notice{}, false
		}
		n := Notice{Kind: Voicemail, Number: m.Mailbox, From: m.From, FromName: m.FromName, Time: m.Time, Seconds: m.Seconds}
		n.Text = fmt.Sprintf("New voicemail for %s from %s, %d s", m.Mailbox, n.Caller(), m.Seconds)
		return n, true
	case e.Type == "emergency.call":
		var m struct {
			Text string `json:"text"`
		}
		if !decode(e.Data, &m) {
			return Notice{}, false
		}
		return Notice{Kind: Emergency, Time: e.Time, Text: m.Text}, true
	case e.Type == "alert.sent":
		var m struct {
			Name string `json:"name"`
			Text string `json:"text"`
			By   string `json:"by"`
		}
		if !decode(e.Data, &m) {
			return Notice{}, false
		}
		text := fmt.Sprintf("Alert %q sent by %s", m.Name, cmp.Or(m.By, "unknown"))
		if m.Text != "" {
			text += ": " + m.Text
		}
		return Notice{Kind: Alert, Time: e.Time, Text: text}, true
	}
	return Notice{}, false
}

// worst returns the lower MOS of the two legs of a call, or 0 if not
// known.
func worst(rec *api.Record) float64 {
	var out float64
	for _, q := range []*api.Quality{rec.Quality, rec.PeerQuality} {
		if q != nil && q.MOS > 0 && (out == 0 || q.MOS < out) {
			out = q.MOS
		}
	}
	return out
}

// decode copies the data of an app event into v through JSON. The
// data is a struct of a different package.
func decode(data any, v any) bool {
	b, err := json.Marshal(data)
	return err == nil && json.Unmarshal(b, v) == nil
}

// Start runs each handler on the events of the hub, each in its own
// goroutine with its own subscription, until ctx ends. A slow handler
// does not stop the others. It returns a function that waits for the
// end of the handlers.
func Start(ctx context.Context, hub *api.Hub, handlers []func(context.Context, api.Event)) (wait func()) {
	var wg sync.WaitGroup
	for _, h := range handlers {
		ch, stop := hub.Subscribe(256, nil)
		wg.Go(func() {
			defer stop()
			for {
				select {
				case <-ctx.Done():
					return
				case e := <-ch:
					h(ctx, e)
				}
			}
		})
	}
	return wg.Wait
}
