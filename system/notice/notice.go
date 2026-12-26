// Package notice finds the events of the event hub (system/api) that a
// person must know about, and gives each one short text. The chat
// alerts and the helpdesk tickets use it.
package notice

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/system/alarm"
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
	Alarm     = "alarm"     // a system alarm is raised, changes or clears
	Survey    = "survey"    // a low score of a post-call survey of a queue
	Analytics = "analytics" // a call analysis with an alert: a keyword rule or a low sentiment
)

// Kinds are all the kinds, in the order of the docs.
var Kinds = []string{Missed, Voicemail, Emergency, Quality, Call, Alert, Alarm, Survey, Analytics}

// AlarmEvent is the data of the "alarm.raise", "alarm.change",
// "alarm.clear" and "alarm.ack" events of the hub.
type AlarmEvent struct {
	alarm.Alarm
	// From is the severity before the change.
	From alarm.Severity `json:"from"`
}

// Notice is one thing that happened.
type Notice struct {
	Kind     string
	Number   string    // the dialled number or the mailbox; empty for emergency and quality
	From     string    // the caller ID; empty if not known
	FromName string    // the caller name; empty if not known
	Time     time.Time // when it happened
	Text     string    // one line, for example "Missed call from 5551234 to 200 at 14:05"
	Seconds  int       // the length of the call or of the message; 0 if not known
	// Severity is the level of an alarm notice: the higher of the
	// severity before and after the change, so that a room that gets
	// an alarm also gets its clear.
	Severity alarm.Severity
	Current  alarm.Severity // the severity of an alarm after the change; Cleared after a clear
	Event    string         // for an alarm: alarm.Raise, alarm.Change or alarm.Clear
}

// alarmIcons start the text of an alarm, by severity.
var alarmIcons = [...]string{alarm.Cleared: "✅", alarm.Warning: "🔵", alarm.Minor: "🟡", alarm.Major: "🟠", alarm.Critical: "🔴"}

// Icon returns the icon of an alarm notice, or "".
func (n Notice) Icon() string {
	if n.Kind != Alarm {
		return ""
	}
	return alarmIcons[n.Current]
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
	case strings.HasPrefix(e.Type, "alarm.") && e.Type != "alarm.ack":
		var a AlarmEvent
		if !decode(e.Data, &a) {
			return Notice{}, false
		}
		return alarmNotice(e, a), true
	case e.Type == "queue.survey_low":
		var m struct {
			Queue  string `json:"queue"`
			Member string `json:"member"`
			Caller string `json:"caller"`
			Scores []int  `json:"scores"`
		}
		if !decode(e.Data, &m) {
			return Notice{}, false
		}
		n := Notice{Kind: Survey, Number: m.Queue, From: m.Caller, Time: e.Time}
		n.Text = fmt.Sprintf("Low survey score %v in queue %s for %s, from %s", m.Scores, m.Queue, m.Member, n.Caller())
		return n, true
	case e.Type == "call.analytics_alert":
		var m struct {
			Queue  string   `json:"queue"`
			Agent  string   `json:"agent"`
			Caller string   `json:"caller"`
			Alerts []string `json:"alerts"`
		}
		if !decode(e.Data, &m) {
			return Notice{}, false
		}
		n := Notice{Kind: Analytics, Number: m.Queue, From: m.Caller, Time: e.Time}
		n.Text = fmt.Sprintf("Call alert (%s): %s with %s", strings.Join(m.Alerts, ", "), n.Caller(), cmp.Or(m.Agent, "nobody"))
		if m.Queue != "" {
			n.Text += " in queue " + m.Queue
		}
		return n, true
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

// alarmNotice returns the notice of a change of an alarm.
func alarmNotice(e api.Event, a AlarmEvent) Notice {
	n := Notice{Kind: Alarm, Time: e.Time, Severity: max(a.Severity, a.From), Current: a.Severity, Event: strings.TrimPrefix(e.Type, "alarm.")}
	n.Text = alarm.Event{Kind: n.Event, Alarm: a.Alarm, From: a.From}.Text()
	return n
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
