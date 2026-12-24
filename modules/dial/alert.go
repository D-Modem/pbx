package dial

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// alertInfo is the registry entry of app.alert. init sets it.
var alertInfo module.Info

func init() {
	alertInfo = module.Info{ID: "app.alert", New: func() module.Module { return &App{info: alertInfo} }}
	module.Register(alertInfo)
}

// Alert is one mass notification of app.alert ("alerts"): a message
// that goes at one time to speakers and phones (a page), to the
// screens of phones and to mobiles (texts), to a call list, and as an
// event to the chat alerts, the webhooks and MQTT.
type Alert struct {
	// Text is the message. The texts carry it, and the page and the
	// calls say it with text-to-speech when there is no Sound.
	Text  string `json:"text"`
	Sound string `json:"sound"` // a WAV file for the page and the calls, for example a siren
	// Repeat is how many times the page and the calls play the
	// message; default 2.
	Repeat int `json:"repeat"`
	// Page are the targets of the page, for example
	// "multicast:all" or "sip:201".
	Page []string `json:"page"`
	// Texts are the targets of the text message, for example
	// "sip:201" (the screen of the phone) or "sms:+15552234567".
	Texts []string `json:"texts"`
	// Call are the targets that get a call that plays the message, for
	// example "sip:+15552234567@pstn".
	Call []string `json:"call"`
	// Ring is the time in seconds that a target has to answer; default
	// 30. The page uses the ring time of app.page (5).
	Ring int `json:"ring"`
}

// splitTargets splits the targets that are joined with "&".
func splitTargets(ts []string) []string {
	var out []string
	for _, t := range ts {
		out = append(out, strings.Split(t, "&")...)
	}
	return out
}

// maxAlert is the longest message of an alert, one time.
const maxAlert = 2 * time.Minute

// readAll reads a sound to its end, at most max of it, at 8000 Hz.
func readAll(src tone.Source, max time.Duration) []int16 {
	var out []int16
	p := make([]int16, 160)
	for len(out) < int(max/time.Second)*8000 {
		n := src.Read(p)
		out = append(out, p[:n]...)
		if n < len(p) {
			break
		}
	}
	return out
}

// alertSent is the data of the event "alert.sent".
type alertSent struct {
	Name     string    `json:"name"`
	Text     string    `json:"text"`
	By       string    `json:"by"` // who sent it: a user, "api" or "mqtt"
	Time     time.Time `json:"time"`
	Paged    int       `json:"paged"`    // the page targets that answered
	Texted   int       `json:"texted"`   // the texts that were sent
	Answered int       `json:"answered"` // the calls that were answered
}

// checkAlerts checks the alerts of the configuration.
func checkAlerts(alerts map[string]Alert) error {
	for name, al := range alerts {
		switch {
		case name == "" || strings.ContainsAny(name, "/ "):
			return fmt.Errorf("alert name %q is empty or has / or a space", name)
		case al.Text == "" && al.Sound == "":
			return fmt.Errorf("alert %q: it needs text or sound", name)
		case len(al.Page)+len(al.Texts)+len(al.Call) == 0:
			return fmt.Errorf("alert %q: it needs page, texts or call targets", name)
		case len(al.Texts) > 0 && al.Text == "":
			return fmt.Errorf("alert %q: texts need text", name)
		}
	}
	return nil
}

// AlertNames returns the names of the alerts, sorted.
func (a *App) AlertNames() []string {
	names := make([]string, 0, len(a.cfg.Alerts))
	for n := range a.cfg.Alerts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// SendAlert starts an alert and returns at once. The page, the texts
// and the calls go at the same time, in the background.
//
//   - name: one of AlertNames.
//   - by: who sends it, for the log and the event, for example a user
//     or "api".
func (a *App) SendAlert(ctx context.Context, name, by string) error {
	al, ok := a.cfg.Alerts[name]
	if !ok {
		return fmt.Errorf("app.alert: no alert %q", name)
	}
	msg, err := a.intro(ctx, al.Sound, cmpText(al))
	if err != nil {
		return fmt.Errorf("app.alert: %s: %w", name, err)
	}
	a.log.Warn("app.alert: alert sent", "alert", name, "by", by)
	a.running.Go(func() { a.runAlert(a.base, name, by, al, msg) })
	return nil
}

// cmpText returns the text that the page says: none when a sound is
// set, because the sound is the message.
func cmpText(al Alert) string {
	if al.Sound != "" {
		return ""
	}
	return al.Text
}

// runAlert sends the page, the texts and the calls of an alert, waits
// for them, and sends the event with the results.
//
//   - msg: the sound of the page and of the calls.
func (a *App) runAlert(ctx context.Context, name, by string, al Alert, msg tone.Source) {
	ev := alertSent{Name: name, Text: al.Text, By: by, Time: time.Now()}
	caller := guard.Caller{User: "alert", Authenticated: true}
	repeat := max(al.Repeat, 1)
	if al.Repeat == 0 {
		repeat = 2
	}
	// The message with a pause after each time, as samples: each
	// target reads its own copy from the start.
	once := readAll(msg, maxAlert)
	var buf []int16
	for range repeat {
		buf = append(buf, once...)
		buf = append(buf, make([]int16, 8000)...) // 1 s
	}
	play := func() tone.Source { return tone.Samples(buf) }
	ring := 30 * time.Second
	if al.Ring > 0 {
		ring = time.Duration(al.Ring) * time.Second
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	count := func(n *int, d int) { mu.Lock(); *n += d; mu.Unlock() }
	if len(al.Page) > 0 {
		wg.Go(func() {
			if n := a.broadcastCount(ctx, splitTargets(al.Page), pageRing, caller, play()); n > 0 {
				count(&ev.Paged, n)
			}
		})
	}
	for _, t := range al.Texts {
		wg.Go(func() {
			if a.texts == nil {
				return
			}
			err := a.texts.SendText(ctx, t, module.Text{From: "alert", Name: "Alert", To: t, Body: al.Text})
			if err != nil {
				a.log.Warn("app.alert: text not sent", "alert", name, "target", t, "err", err)
				return
			}
			count(&ev.Texted, 1)
		})
	}
	// Each call is a page to one target, so that each person hears all
	// of the message from the start.
	for _, t := range al.Call {
		wg.Go(func() {
			if a.broadcastCount(ctx, []string{t}, ring, caller, play()) > 0 {
				count(&ev.Answered, 1)
			} else {
				a.log.Warn("app.alert: call not answered", "alert", name, "target", t)
			}
		})
	}
	wg.Wait()
	a.log.Info("app.alert: alert done", "alert", name, "paged", ev.Paged, "texted", ev.Texted, "answered", ev.Answered)
	if a.events != nil {
		a.events.Event("alert.sent", ev)
	}
}

// alert is app.alert: the caller sends an alert by its name. The
// caller hears a beep when the alert goes, and two short beeps for an
// unknown alert.
//
//   - args: the name of the alert.
func (a *App) alert(ctx context.Context, call module.Call, args []string) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	p := tone.NewPlayer(call.Media())
	if len(args) == 0 {
		return call.Hangup(ctx, 1)
	}
	by := call.Caller().User
	if err := a.SendAlert(ctx, args[0], by); err != nil {
		a.log.Warn("app.alert", "err", err)
		p.Play(ctx, tone.Concat(tone.Beep.Source(), tone.Silence(100*time.Millisecond), tone.Beep.Source()), 0)
		return call.Hangup(ctx, 1)
	}
	p.Play(ctx, tone.Beep.Source(), 0)
	return call.Hangup(ctx, 16)
}
