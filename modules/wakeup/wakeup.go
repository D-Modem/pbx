// Package wakeup is app.wakeup: wake-up calls, reminder calls and
// appointment reminders. A user sets a wake-up time from the phone,
// for one day or for each day. At that time, D-PBX calls the phone and
// says the text. The user can press 1 to snooze. The control API adds
// reminder calls with their own text. An appointment reminder asks the
// person to confirm or cancel with a key. Answering machine detection
// leaves the reminder on a machine. The calls and the results stay in
// files, so a restart keeps them.
package wakeup

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/internal/jsonfile"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/amd"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// info is the registry entry of app.wakeup. init sets it.
var info module.Info

func init() {
	info = module.Info{ID: "app.wakeup", New: func() module.Module { return new(App) }}
	module.Register(info)
}

// Config is the configuration of app.wakeup.
type Config struct {
	// File keeps the calls; default /var/spool/dpbx/wakeup.json.
	File string `json:"file"`
	// Target is the dial target of a call; "{user}" is the user or
	// number of the call. Default "sip:{user}".
	Target string `json:"target"`
	// Caller is the user that the calls come from, for the toll policy
	// and the caller ID; default "wakeup".
	Caller string `json:"caller"`
	// Text is said on a wake-up call; empty for the default text.
	Text string `json:"text"`
	// Snooze is the minutes of a snooze; default 9.
	Snooze int `json:"snooze"`
	// Tries is how many times D-PBX calls when the phone does not
	// answer; default 3.
	Tries int `json:"tries"`
	// Retry is the minutes between two tries; default 5.
	Retry int `json:"retry"`
	// Ring is the seconds that the phone rings for one try; default 45.
	Ring int `json:"ring"`
	// Zone is the time zone of the times that users key, for example
	// "America/Chicago"; empty for the time zone of the server.
	Zone string `json:"zone"`
	// AMD turns on answering machine detection for the reminder calls.
	// On a machine, D-PBX leaves the text of the reminder (or the
	// message of AMD) after the beep. nil: off.
	AMD *amd.Options `json:"amd"`
	// Reschedule is the number that a person reaches with key 3 on an
	// appointment reminder, for example the front desk. The number goes
	// through the context of Caller. Empty: no key 3.
	Reschedule string `json:"reschedule"`
	// Results keeps the results of the reminder calls; default
	// /var/spool/dpbx/reminder-results.json. It holds the last 1000.
	Results string `json:"results"`
}

// Call is one scheduled call.
type Call struct {
	ID    string    `json:"id"`
	User  string    `json:"user"`  // the user or number to call
	At    time.Time `json:"at"`    // the next time of the call
	Daily bool      `json:"daily"` // repeat each day at the same time
	Text  string    `json:"text"`  // the text of a reminder; empty for the wake-up text
	// Target replaces the dial target of the configuration, for
	// example "sip:+15551234567@pstn"; empty for none.
	Target string `json:"target,omitempty"`
	Tries  int    `json:"tries,omitempty"` // the tries with no answer so far
	// Appointment asks the person to confirm or cancel with a key, or
	// to talk about a new time (Config.Reschedule).
	Appointment bool `json:"appointment,omitempty"`
	// Tag names the program that added the call, for example "hotel".
	// A wake-up call with a tag has a result too (SetResultHook).
	Tag string `json:"tag,omitempty"`
}

// The results of a reminder call (Result.Result).
const (
	ResultHeard      = "heard"      // a person heard a reminder
	ResultConfirmed  = "confirmed"  // the person pressed 1 on an appointment reminder
	ResultCanceled   = "canceled"   // the person pressed 2
	ResultReschedule = "reschedule" // the person pressed 3 and went to Config.Reschedule
	ResultNoKey      = "nokey"      // a person answered an appointment reminder, but pressed no key
	ResultMachine    = "machine"    // an answering machine answered, and got the reminder
	ResultNoAnswer   = "noanswer"   // nobody answered after all tries
)

// Result is the result of one reminder call. The control API lists
// them, and each goes to the event stream as "reminder.result".
type Result struct {
	ID          string    `json:"id"`   // the ID of the reminder
	User        string    `json:"user"` // the user or number of the call
	Target      string    `json:"target,omitempty"`
	Text        string    `json:"text"`
	Appointment bool      `json:"appointment,omitempty"`
	Tag         string    `json:"tag,omitempty"` // Call.Tag
	Result      string    `json:"result"`        // ResultHeard, ResultConfirmed, ...
	Tries       int       `json:"tries"`         // the tries, with this one
	Time        time.Time `json:"time"`          // the end of the call
}

// maxResults is the most results that the results file keeps.
const maxResults = 1000

// The texts of app.wakeup.
const (
	textWake     = "Good morning. This is your wake-up call. Press 1 to snooze for %d minutes. Press 2 to stop."
	textReminder = "This is a reminder. %s Press 1 to hear it again in %d minutes. Press 2 to stop."
	textAsk      = "Please enter the wake-up time as four digits, hour and minutes, in 24-hour format. To cancel your wake-up calls, press star."
	textBadTime  = "That is not a time."
	textDaily    = "Press 1 for one time. Press 2 for every day."
	textSet      = "Wake-up call set for %s."
	textSetDaily = "Wake-up call set for %s, every day."
	textCanceled = "Your wake-up calls are canceled."

	textAppointment = "%s Press 1 to confirm. Press 2 to cancel."
	textNewTime     = " Press 3 to talk to us about a new time."
	textConfirmed   = "Thank you. Your appointment is confirmed."
	textCanceledApp = "Your appointment is canceled. Thank you for telling us."
	textConnect     = "Please wait."
)

// App is app.wakeup.
type App struct {
	cfg     Config
	sw      module.Switch
	speaker module.Speaker   // nil: beeps in place of the texts
	router  module.Router    // nil: no key 3 on an appointment reminder
	events  module.EventSink // nil: the results go to the file only
	hook    func(Result)     // gets each result; nil for none (SetResultHook)
	log     *slog.Logger
	loc     *time.Location
	now     func() time.Time // time.Now; tests change it

	mu      sync.Mutex
	calls   []*Call       // sorted by At
	results []Result      // the last results, the oldest first
	changed chan struct{} // closed and replaced at each change
	stop    context.CancelFunc
	done    chan struct{} // closed when the scheduler stops
	running sync.WaitGroup
}

// ModuleInfo returns the registry entry of the module.
func (a *App) ModuleInfo() module.Info { return info }

// Provision reads the configuration and the file of the calls, and
// starts the scheduler.
func (a *App) Provision(host module.Host) error {
	sw, ok := host.(module.Switch)
	if !ok {
		return errors.New("app.wakeup: the host cannot make calls")
	}
	a.sw, a.log = sw, host.Logger()
	a.speaker, _ = host.(module.Speaker)
	a.router, _ = host.(module.Router)
	a.events, _ = host.(module.EventSink)
	if err := host.Decode(&a.cfg); err != nil {
		return fmt.Errorf("app.wakeup: %w", err)
	}
	if err := a.cfg.defaults(); err != nil {
		return err
	}
	loc, err := time.LoadLocation(a.cfg.Zone)
	if err != nil {
		return fmt.Errorf("app.wakeup: zone %q: %w", a.cfg.Zone, err)
	}
	if a.cfg.Zone == "" {
		loc = time.Local
	}
	a.loc, a.changed = loc, make(chan struct{})
	if a.now == nil {
		a.now = time.Now
	}
	if err := a.load(); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stop, a.done = stop, make(chan struct{})
	go a.schedule(ctx)
	return nil
}

// defaults sets the default values and checks the configuration.
func (c *Config) defaults() error {
	c.File = cmp.Or(c.File, "/var/spool/dpbx/wakeup.json")
	c.Target = cmp.Or(c.Target, "sip:{user}")
	c.Caller = cmp.Or(c.Caller, "wakeup")
	c.Results = cmp.Or(c.Results, "/var/spool/dpbx/reminder-results.json")
	if c.AMD != nil {
		if err := c.AMD.Validate(); err != nil {
			return fmt.Errorf("app.wakeup: %w", err)
		}
	}
	for _, v := range []struct {
		p   *int
		def int
	}{{&c.Snooze, 9}, {&c.Tries, 3}, {&c.Retry, 5}, {&c.Ring, 45}} {
		if *v.p < 0 {
			return errors.New("app.wakeup: a negative number")
		}
		if *v.p == 0 {
			*v.p = v.def
		}
	}
	if !strings.Contains(c.Target, "{user}") {
		return errors.New("app.wakeup: the target has no {user}")
	}
	return nil
}

// Close stops the scheduler and waits for the calls that ring now.
func (a *App) Close() error {
	if a.stop == nil {
		return nil
	}
	a.stop()
	<-a.done
	a.running.Wait()
	return nil
}

// load reads the file of the calls and the file of the results. A
// missing file is empty.
func (a *App) load() error {
	if err := jsonfile.Read(a.cfg.File, &a.calls); err != nil {
		return fmt.Errorf("app.wakeup: %w", err)
	}
	a.sortCalls()
	if err := jsonfile.Read(a.cfg.Results, &a.results); err != nil {
		return fmt.Errorf("app.wakeup: %w", err)
	}
	return nil
}

// save writes the calls to the file. The caller holds a.mu.
func (a *App) save() {
	if err := jsonfile.Write(a.cfg.File, a.calls); err != nil {
		a.log.Error("app.wakeup: the calls are not saved", "file", a.cfg.File, "err", err)
	}
}

// Results returns a copy of the results of the reminder calls, the
// oldest first.
func (a *App) Results() []Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.results)
}

// record keeps the result of a reminder call, and sends it to the
// event stream. A wake-up call has no result.
//
//   - c: the call.
//   - result: what happened, for example ResultConfirmed.
func (a *App) record(c *Call, result string) {
	if c.Text == "" && !c.Appointment && c.Tag == "" {
		return
	}
	r := Result{ID: c.ID, User: c.User, Target: c.Target, Text: c.Text, Appointment: c.Appointment, Tag: c.Tag,
		Result: result, Tries: c.Tries + 1, Time: a.now()}
	if result == ResultNoAnswer {
		r.Tries = c.Tries
	}
	a.mu.Lock()
	a.results = append(a.results, r)
	if over := len(a.results) - maxResults; over > 0 {
		a.results = slices.Delete(a.results, 0, over)
	}
	err := jsonfile.Write(a.cfg.Results, a.results)
	hook := a.hook
	a.mu.Unlock()
	if hook != nil {
		hook(r)
	}
	if err != nil {
		a.log.Error("app.wakeup: the results are not saved", "file", a.cfg.Results, "err", err)
	}
	a.log.Info("app.wakeup: reminder result", "id", r.ID, "user", r.User, "result", r.Result)
	if a.events != nil {
		a.events.Event("reminder.result", r)
	}
}

// SetResultHook sets the function that gets the result of each
// reminder call and each wake-up call with a tag. It runs on the
// goroutine of the call, and must not block for long.
//
//   - f: gets the result; nil for none.
func (a *App) SetResultHook(f func(Result)) {
	a.mu.Lock()
	a.hook = f
	a.mu.Unlock()
}

// sortCalls sorts the calls by time. The caller holds a.mu.
func (a *App) sortCalls() {
	slices.SortStableFunc(a.calls, func(x, y *Call) int { return x.At.Compare(y.At) })
}

// changedLocked saves the calls and wakes the scheduler. The caller
// holds a.mu.
func (a *App) changedLocked() {
	a.sortCalls()
	a.save()
	close(a.changed)
	a.changed = make(chan struct{})
}

// Add schedules a call and returns its ID. The ID is new if c.ID is
// empty.
func (a *App) Add(c Call) (string, error) {
	if strings.TrimSpace(c.User) == "" && c.Target == "" {
		return "", errors.New("app.wakeup: a call needs a user or a target")
	}
	if c.At.IsZero() {
		return "", errors.New("app.wakeup: a call needs a time")
	}
	if c.ID == "" {
		var b [8]byte
		rand.Read(b[:])
		c.ID = hex.EncodeToString(b[:])
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, &c)
	a.changedLocked()
	return c.ID, nil
}

// Remove removes a call by ID, and tells if it was found.
func (a *App) Remove(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(a.calls)
	a.calls = slices.DeleteFunc(a.calls, func(c *Call) bool { return c.ID == id })
	if len(a.calls) == n {
		return false
	}
	a.changedLocked()
	return true
}

// cancelUser removes the wake-up calls of a user (not the reminders),
// and returns how many it removed.
func (a *App) cancelUser(user string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(a.calls)
	a.calls = slices.DeleteFunc(a.calls, func(c *Call) bool { return c.User == user && c.Text == "" && c.Target == "" })
	if removed := n - len(a.calls); removed > 0 {
		a.changedLocked()
		return removed
	}
	return 0
}

// Calls returns a copy of the calls, sorted by time.
func (a *App) Calls() []Call {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Call, len(a.calls))
	for i, c := range a.calls {
		out[i] = *c
	}
	return out
}

// schedule starts each call at its time, until ctx ends.
func (a *App) schedule(ctx context.Context) {
	defer close(a.done)
	for {
		a.mu.Lock()
		now := a.now()
		var due []*Call
		for len(a.calls) > 0 && !a.calls[0].At.After(now) {
			due = append(due, a.calls[0])
			a.calls = a.calls[1:]
		}
		if len(due) > 0 {
			a.changedLocked()
		}
		wait := time.Duration(-1)
		if len(a.calls) > 0 {
			wait = a.calls[0].At.Sub(now)
		}
		changed := a.changed
		a.mu.Unlock()

		for _, c := range due {
			a.running.Go(func() { a.ring(ctx, c) })
		}
		var timer <-chan time.Time
		var t *time.Timer
		if wait >= 0 {
			t = time.NewTimer(wait)
			timer = t.C
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-timer:
		}
		if t != nil {
			t.Stop()
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// next returns the time of a daily call after now: the same time of
// day, in the time zone of the configuration.
func (a *App) next(at time.Time) time.Time {
	now := a.now().In(a.loc)
	at = at.In(a.loc)
	t := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, a.loc)
	if !t.After(now) {
		t = time.Date(now.Year(), now.Month(), now.Day()+1, at.Hour(), at.Minute(), 0, 0, a.loc)
	}
	return t
}

// ring makes one call: it dials, says the text, and reads the keys.
// Then it schedules what comes next: a snooze, a try again, or the
// next day.
func (a *App) ring(ctx context.Context, c *Call) {
	target := c.Target
	if target == "" {
		target = strings.ReplaceAll(a.cfg.Target, "{user}", c.User)
	}
	rctx, cancel := context.WithTimeout(ctx, time.Duration(a.cfg.Ring)*time.Second)
	leg, err := a.sw.Dial(rctx, target, module.DialOptions{
		Caller:  guard.Caller{Authenticated: true, User: a.cfg.Caller},
		From:    a.cfg.Caller,
		Formats: []media.Format{media.G711u20, media.G711a20},
		Mode:    media.ModeVoice,
	})
	cancel()
	if ctx.Err() != nil {
		a.requeue(c) // D-PBX stops: the call stays for the next start
		return
	}
	if err != nil {
		c.Tries++
		a.log.Info("app.wakeup: no answer", "user", c.User, "target", target, "try", c.Tries, "err", err)
		if c.Tries < a.cfg.Tries {
			c.At = a.now().Add(time.Duration(a.cfg.Retry) * time.Minute)
			a.requeue(c)
			return
		}
		a.log.Warn("app.wakeup: the call was not answered", "user", c.User, "target", target)
		a.record(c, ResultNoAnswer)
		a.after(c, false)
		return
	}
	defer leg.Hangup(context.WithoutCancel(ctx), 16)
	a.log.Info("app.wakeup: answered", "user", c.User, "target", target)
	reminder := c.Text != "" || c.Appointment
	switch {
	case reminder && a.cfg.AMD != nil && a.machine(ctx, leg, c):
		a.record(c, ResultMachine)
		a.after(c, false)
	case c.Appointment:
		a.record(c, a.appointment(ctx, leg, c))
		a.after(c, false)
	default:
		snooze := a.talk(ctx, leg, c)
		a.record(c, ResultHeard)
		a.after(c, snooze)
	}
}

// machine runs answering machine detection. On a machine, it leaves
// the message of the configuration, or else the text of the reminder,
// after the beep. It tells if a machine answered.
func (a *App) machine(ctx context.Context, leg module.Leg, c *Call) bool {
	o := *a.cfg.AMD
	res, why, err := amd.Detect(ctx, leg.Media(), o.Config)
	a.log.Info("app.wakeup: answering machine detection", "user", c.User, "result", res, "reason", why, "err", err)
	if !o.IsMachine(res) {
		return false
	}
	msg := tone.Source(nil)
	if o.Sound != "" {
		if src, err := prompt.LoadWAV(o.Sound); err == nil {
			msg = src
		}
	}
	if msg == nil {
		msg = a.sound(ctx, cmp.Or(o.Message, c.Text))
	}
	if err := amd.LeaveMessage(ctx, leg.Media(), msg, o.Threshold); err != nil {
		a.log.Warn("app.wakeup: message on the machine", "user", c.User, "err", err)
	}
	return true
}

// appointment says the text of an appointment reminder up to three
// times and reads the key: 1 confirms, 2 cancels, and 3 sends the
// person to Config.Reschedule. It returns the result.
func (a *App) appointment(ctx context.Context, leg module.Leg, c *Call) string {
	text := fmt.Sprintf(textAppointment, c.Text)
	newTime := a.cfg.Reschedule != "" && a.router != nil
	if newTime {
		text += textNewTime
	}
	p := tone.NewPlayer(leg.Media())
	keys := dtmf.NewReader(ctx, leg.Media())
	say := func(t string) { p.Play(ctx, a.sound(ctx, t), 0) }
	for range 3 {
		got, err := prompt.Ask(ctx, p, keys, a.sound(ctx, text), prompt.Entry{Max: 1, Wait: 5 * time.Second})
		switch {
		case got == "1":
			say(textConfirmed)
			keys.Stop()
			return ResultConfirmed
		case got == "2":
			say(textCanceledApp)
			keys.Stop()
			return ResultCanceled
		case got == "3" && newTime:
			say(textConnect)
			keys.Stop()
			caller := guard.Caller{Authenticated: true, User: a.cfg.Caller}
			if err := a.router.Route(ctx, core.AnsweredCall(leg, caller), a.cfg.Reschedule); err != nil {
				a.log.Warn("app.wakeup: the route to the new time", "number", a.cfg.Reschedule, "err", err)
			}
			return ResultReschedule
		case err != nil && !errors.Is(err, dtmf.ErrTimeout):
			keys.Stop()
			return ResultNoKey // the person hung up
		}
	}
	keys.Stop()
	return ResultNoKey
}

// talk says the text up to three times and reads the keys. It tells
// if the user pressed 1 (snooze).
func (a *App) talk(ctx context.Context, leg module.Leg, c *Call) bool {
	text := fmt.Sprintf(textWake, a.cfg.Snooze)
	if c.Text != "" {
		text = fmt.Sprintf(textReminder, c.Text, a.cfg.Snooze)
	}
	if a.cfg.Text != "" && c.Text == "" {
		text = a.cfg.Text
	}
	p := tone.NewPlayer(leg.Media())
	keys := dtmf.NewReader(ctx, leg.Media())
	defer keys.Stop()
	for range 3 {
		got, err := prompt.Ask(ctx, p, keys, a.sound(ctx, text), prompt.Entry{Max: 1, Wait: 5 * time.Second})
		switch {
		case got == "1":
			return true
		case got == "2":
			return false
		case err != nil && !errors.Is(err, dtmf.ErrTimeout):
			return false // the user hung up
		}
	}
	return false
}

// sound returns the speech of a text, or a beep.
func (a *App) sound(ctx context.Context, text string) tone.Source {
	if a.speaker == nil {
		return tone.Beep.Source()
	}
	src, err := prompt.SpeakOrBeep(ctx, a.speaker, text, a.log)
	if err != nil || src == nil {
		return tone.Beep.Source()
	}
	return src
}

// after schedules what comes after a call: a snooze, and the next day
// of a daily call.
func (a *App) after(c *Call, snooze bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if snooze {
		s := *c
		s.ID, s.Daily, s.Tries = c.ID+"-snooze", false, 0
		s.At = a.now().Add(time.Duration(a.cfg.Snooze) * time.Minute)
		a.calls = append(a.calls, &s)
	}
	if c.Daily {
		c.At, c.Tries = a.next(c.At), 0
		a.calls = append(a.calls, c)
	}
	a.changedLocked()
}

// requeue puts a call back in the schedule.
func (a *App) requeue(c *Call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, c)
	a.changedLocked()
}

// Run is app.wakeup on a call from a phone: it sets or cancels the
// wake-up calls of a user.
//
//   - args: "user=N" sets the calls of user N, for example from the
//     front desk of a hotel; the default is the caller, who must log
//     in. "time=HHMM" sets the time with no questions; "daily" repeats
//     it each day. "cancel" cancels the wake-up calls of the user.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	user, at, daily, cancelAll := "", "", false, false
	for _, arg := range args {
		switch k, v, _ := strings.Cut(arg, "="); k {
		case "user":
			user = v
		case "time":
			at = v
		case "daily":
			daily = true
		case "cancel":
			cancelAll = true
		}
	}
	if user == "" {
		if c := call.Caller(); c.Authenticated {
			user = c.User
		}
	}
	if user == "" {
		return call.Hangup(ctx, 21) // call rejected: no user
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	p := tone.NewPlayer(call.Media())
	keys := dtmf.NewReader(ctx, call.Media())
	defer keys.Stop()
	say := func(text string) error { return p.Play(ctx, a.sound(ctx, text), 0) }
	if cancelAll {
		a.cancelUser(user)
		say(textCanceled)
		return call.Hangup(ctx, 16)
	}
	if at == "" {
		for range 3 {
			// Four digits end the time; "*" (the end key) with no digits
			// cancels.
			got, err := prompt.Ask(ctx, p, keys, a.sound(ctx, textAsk), prompt.Entry{Max: 4, End: '*', Wait: 10 * time.Second, Between: 5 * time.Second})
			if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
				return err
			}
			if got == "" && err == nil {
				a.cancelUser(user)
				say(textCanceled)
				return call.Hangup(ctx, 16)
			}
			if _, _, ok := parseHHMM(got); ok {
				at = got
				break
			}
			if got != "" {
				say(textBadTime)
			}
		}
		if at == "" {
			return call.Hangup(ctx, 16)
		}
		k, err := prompt.Ask(ctx, p, keys, a.sound(ctx, textDaily), prompt.Entry{Max: 1, Wait: 5 * time.Second})
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		daily = k == "2"
	}
	h, m, ok := parseHHMM(at)
	if !ok {
		return fmt.Errorf("app.wakeup: time=%q is not HHMM", at)
	}
	when := a.next(time.Date(2000, 1, 1, h, m, 0, 0, a.loc))
	if _, err := a.Add(Call{User: user, At: when, Daily: daily}); err != nil {
		return err
	}
	a.log.Info("app.wakeup: set", "user", user, "at", when, "daily", daily)
	spoken := fmt.Sprintf("%d %02d", h, m)
	if daily {
		say(fmt.Sprintf(textSetDaily, spoken))
	} else {
		say(fmt.Sprintf(textSet, spoken))
	}
	return call.Hangup(ctx, 16)
}

// parseHHMM reads a time of four digits, for example "0630".
func parseHHMM(s string) (h, m int, ok bool) {
	if len(s) != 4 || strings.Trim(s, "0123456789") != "" {
		return 0, 0, false
	}
	h, m = int(s[0]-'0')*10+int(s[1]-'0'), int(s[2]-'0')*10+int(s[3]-'0')
	return h, m, h < 24 && m < 60
}
