// Package chatalert posts short alerts about calls to chat rooms:
// Slack, Microsoft Teams, Discord, Mattermost, Google Chat and
// Rocket.Chat, through the incoming webhook of the room. It reads the
// events of the event hub (system/api), the same events that the
// webhooks get.
//
// The alerts are:
//
//   - missed: a call from a trunk that nobody answered.
//   - voicemail: a new voicemail message.
//   - emergency: an emergency call from the site.
//   - quality: a call with a low MOS.
//   - call: each call from a trunk, when it starts.
package chatalert

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/webhook"
)

// Config is one item of the "chat_alerts" list.
type Config struct {
	Type    string   `json:"type"`    // "slack", "teams", "discord", "mattermost", "googlechat" or "rocketchat"
	URL     string   `json:"url"`     // the incoming webhook of the room
	Alerts  []string `json:"alerts"`  // the alerts to post; empty: missed, voicemail and emergency
	Numbers []string `json:"numbers"` // for missed and call: only calls to these numbers or mailboxes; empty: all
	MinMOS  float64  `json:"min_mos"` // for quality: post a call under this MOS; default 3.5
	Prefix  string   `json:"prefix"`  // the text before each alert, for example the name of the site
}

// Kinds are the alerts.
var Kinds = []string{"missed", "voicemail", "emergency", "quality", "call"}

// defaultKinds are the alerts of a room with no "alerts".
var defaultKinds = []string{"missed", "voicemail", "emergency"}

// formats make the JSON body of a message for each type of room.
var formats = map[string]func(text string) any{
	"slack":      func(t string) any { return map[string]string{"text": t} },
	"mattermost": func(t string) any { return map[string]string{"text": t} },
	"rocketchat": func(t string) any { return map[string]string{"text": t} },
	"googlechat": func(t string) any { return map[string]string{"text": t} },
	"discord":    func(t string) any { return map[string]string{"content": truncate(t, 2000)} },
	// A Teams workflow ("When a Teams webhook request is received")
	// takes an Adaptive Card.
	"teams": func(t string) any {
		return map[string]any{"type": "message", "attachments": []any{map[string]any{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"content": map[string]any{
				"type": "AdaptiveCard", "version": "1.4", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
				"body": []any{map[string]any{"type": "TextBlock", "text": t, "wrap": true}},
			},
		}}}
	},
}

// truncate cuts a text to n bytes at most, at a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// utf8RuneStart tells if a byte starts a UTF-8 rune.
func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// Validate checks the configuration of a room.
func (c Config) Validate() error {
	if _, ok := formats[c.Type]; !ok {
		return fmt.Errorf("chat_alerts: type %q is not slack, teams, discord, mattermost, googlechat or rocketchat", c.Type)
	}
	if u, err := url.Parse(c.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("chat_alerts: the %s url must be https", c.Type)
	}
	for _, k := range c.Alerts {
		if !slices.Contains(Kinds, k) {
			return fmt.Errorf("chat_alerts: unknown alert %q; the alerts are %s", k, strings.Join(Kinds, ", "))
		}
	}
	return nil
}

// room is one configured chat room.
type room struct {
	Config
	client *http.Client
	log    *slog.Logger
}

// Start posts the alerts of the events of hub to each room until ctx
// ends. It returns a function that waits for the end of the senders.
//
//   - cfgs: the rooms; each must be valid.
func Start(ctx context.Context, hub *api.Hub, cfgs []Config, log *slog.Logger) (wait func()) {
	return start(ctx, hub, cfgs, log, &http.Client{Timeout: 10 * time.Second})
}

// start is Start with an HTTP client. Tests give a client that trusts
// their server.
func start(ctx context.Context, hub *api.Hub, cfgs []Config, log *slog.Logger, client *http.Client) (wait func()) {
	done := make(chan struct{})
	n := len(cfgs)
	for _, c := range cfgs {
		if len(c.Alerts) == 0 {
			c.Alerts = defaultKinds
		}
		c.MinMOS = cmp.Or(c.MinMOS, 3.5)
		r := &room{Config: c, client: client, log: log}
		ch, stop := hub.Subscribe(256, nil)
		go func() {
			defer func() { stop(); done <- struct{}{} }()
			r.run(ctx, ch)
		}()
	}
	return func() {
		for range n {
			<-done
		}
	}
}

// run posts the alert of each event of ch that the room wants.
func (r *room) run(ctx context.Context, ch <-chan api.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			text, ok := r.alert(e)
			if !ok {
				continue
			}
			if r.Prefix != "" {
				text = r.Prefix + " " + text
			}
			body, err := json.Marshal(formats[r.Type](text))
			if err == nil {
				err = webhook.Post(ctx, r.client, r.URL, nil, body)
			}
			if err != nil {
				r.log.Warn("chat_alerts: the alert was not posted", "type", r.Type, "event", e.Type, "err", err)
			}
		}
	}
}

// wants tells if the room posts an alert, and if a number passes the
// number filter.
func (r *room) wants(kind, number string) bool {
	return slices.Contains(r.Alerts, kind) && (len(r.Numbers) == 0 || number == "" || slices.Contains(r.Numbers, number))
}

// alert returns the text of the alert of an event, and false if the
// room does not post one.
func (r *room) alert(e api.Event) (string, bool) {
	switch {
	case e.Type == "call.start" && e.Call != nil && e.Call.Trunk != "":
		c := e.Call
		if !r.wants("call", c.Dest) {
			return "", false
		}
		return fmt.Sprintf("📞 Call from %s to %s", caller(c.From), c.Dest), true
	case e.Type == "call.end" && e.Record != nil:
		rec := e.Record
		if rec.Trunk != "" && rec.Answered == nil && rec.Mode != "data" && r.wants("missed", rec.Dst) {
			return fmt.Sprintf("📵 Missed call from %s to %s at %s", caller(rec.Src), rec.Dst, rec.Started.Local().Format("15:04")), true
		}
		if q := worst(rec); q > 0 && q < r.MinMOS && r.wants("quality", "") {
			return fmt.Sprintf("⚠️ Poor call quality (MOS %.1f): %s to %s, %s", q, caller(rec.Src), rec.Dst, rec.Ended.Sub(rec.Started).Round(time.Second)), true
		}
	case e.Type == "voicemail.message":
		var m struct {
			Mailbox  string `json:"mailbox"`
			From     string `json:"from"`
			FromName string `json:"from_name"`
			Seconds  int    `json:"seconds"`
		}
		if !decode(e.Data, &m) || !r.wants("voicemail", m.Mailbox) {
			return "", false
		}
		from := caller(m.From)
		if m.FromName != "" {
			from = m.FromName + " (" + from + ")"
		}
		return fmt.Sprintf("📼 New voicemail for %s from %s, %d s", m.Mailbox, from, m.Seconds), true
	case e.Type == "emergency.call":
		var m struct {
			Text string `json:"text"`
		}
		if !decode(e.Data, &m) || !r.wants("emergency", "") {
			return "", false
		}
		return "🚨 " + m.Text, true
	}
	return "", false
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

// caller returns a caller ID for a message.
func caller(s string) string { return cmp.Or(s, "an unknown number") }

// decode copies the data of an app event into v through JSON. The
// data is a struct of a different package.
func decode(data any, v any) bool {
	b, err := json.Marshal(data)
	return err == nil && json.Unmarshal(b, v) == nil
}
