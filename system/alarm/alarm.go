// Package alarm keeps the alarms of D-PBX in the style of a telephone
// exchange: each alarm has a severity, it is raised, it can change, an
// operator acknowledges it, and it clears when the fault goes away.
//
// The severities are the levels of Telcordia GR-474 and ITU-T X.733:
// critical, major and minor, and warning for a fault that can come.
// The board keeps the active alarms and a history of the cleared
// ones, and tells a function about each change, for the event hub,
// the chat rooms and email.
package alarm

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Severity is the level of an alarm. A higher value is more severe.
type Severity int

// The severities, from the lowest.
const (
	Cleared  Severity = iota // no fault, or the fault went away
	Warning                  // a fault can come; service is not affected
	Minor                    // a fault that does not affect service; correct it to stop a worse fault
	Major                    // service is degraded; correct it soon
	Critical                 // service is lost; correct it now
)

// level is the name, the short code and the color of a severity.
type level struct {
	name  string // the name in the configuration and the API
	code  string // the code of telephone exchanges, for example "CR"
	color string // the color in the GUI and on the console
}

// levels are the names, codes and colors of the severities, by value.
// The colors are the usual colors of network management systems.
var levels = [...]level{
	Cleared:  {"cleared", "CL", "white"},
	Warning:  {"warning", "WN", "blue"},
	Minor:    {"minor", "MN", "yellow"},
	Major:    {"major", "MJ", "orange"},
	Critical: {"critical", "CR", "red"},
}

// Severities are the severities of a fault, from the most severe.
var Severities = []Severity{Critical, Major, Minor, Warning}

// valid tells if s is one of the severities.
func (s Severity) valid() bool { return s >= Cleared && s <= Critical }

// String returns the name of the severity, for example "critical".
func (s Severity) String() string {
	if !s.valid() {
		return fmt.Sprintf("severity(%d)", int(s))
	}
	return levels[s].name
}

// Code returns the short code of the severity, for example "CR".
func (s Severity) Code() string {
	if !s.valid() {
		return "??"
	}
	return levels[s].code
}

// Color returns the color of the severity, for example "red".
func (s Severity) Color() string {
	if !s.valid() {
		return "white"
	}
	return levels[s].color
}

// Title returns the name of the severity for a person, for example
// "Critical". Cleared is "Normal": no alarm.
func (s Severity) Title() string {
	if s == Cleared {
		return "Normal"
	}
	n := s.String()
	return strings.ToUpper(n[:1]) + n[1:]
}

// ParseSeverity returns the severity of a name or a code, in any case.
func ParseSeverity(name string) (Severity, error) {
	for s, l := range levels {
		if strings.EqualFold(name, l.name) || strings.EqualFold(name, l.code) {
			return Severity(s), nil
		}
	}
	return Cleared, fmt.Errorf("alarm: severity %q is not critical, major, minor, warning or cleared", name)
}

// MarshalText writes the name of the severity, for JSON.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText reads the name or the code of a severity, for JSON.
func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	if err == nil {
		*s = v
	}
	return err
}

// Alarm is one alarm. Source and Object name the fault: for example
// the source "trunk" and the object "telnyx".
type Alarm struct {
	ID       int64     `json:"id"`               // a number that does not repeat while D-PBX runs
	Source   string    `json:"source"`           // the check or the part of D-PBX, for example "disk"
	Object   string    `json:"object,omitempty"` // the item, for example "/var"; empty for the whole source
	Severity Severity  `json:"severity"`
	Text     string    `json:"text"`    // what is wrong, for example "92% used"
	Raised   time.Time `json:"raised"`  // when the alarm started
	Changed  time.Time `json:"changed"` // the last change of the severity or the text
	Cleared  time.Time `json:"cleared,omitzero"`
	// Acked tells that an operator saw the alarm. A higher severity
	// removes the acknowledgement, so that the alarm is seen again.
	Acked   bool      `json:"acked"`
	AckedBy string    `json:"acked_by,omitempty"`
	AckedAt time.Time `json:"acked_at,omitzero"`
	// Severest is the highest severity of the alarm while it was
	// active, for the history.
	Severest Severity `json:"severest"`
}

// Name returns the source and the object, for a text.
func (a Alarm) Name() string {
	if a.Object == "" {
		return a.Source
	}
	return a.Source + " " + a.Object
}

// The kinds of events.
const (
	Raise  = "raise"  // a new alarm
	Change = "change" // the severity or the text of an alarm changed
	Clear  = "clear"  // an alarm cleared
	Ack    = "ack"    // an operator acknowledged an alarm
)

// Event is one change of the board.
type Event struct {
	Time  time.Time
	Kind  string // Raise, Change, Clear or Ack
	Alarm Alarm  // the alarm after the change
	From  Severity
}

// Level returns the higher severity of the alarm before and after the
// event, so that a person who gets an alarm also gets its clear.
func (e Event) Level() Severity { return max(e.Alarm.Severity, e.From) }

// Text returns one line about the event, for example "CRITICAL alarm:
// trunk telnyx: registration failed".
func (e Event) Text() string {
	up := strings.ToUpper
	a := e.Alarm
	switch e.Kind {
	case Clear:
		return fmt.Sprintf("Cleared %s alarm: %s", up(e.From.String()), a.Name())
	case Change:
		return fmt.Sprintf("%s alarm (was %s): %s: %s", up(a.Severity.String()), up(e.From.String()), a.Name(), a.Text)
	case Ack:
		return fmt.Sprintf("%s alarm acknowledged by %s: %s", up(a.Severity.String()), a.AckedBy, a.Name())
	}
	return fmt.Sprintf("%s alarm: %s: %s", up(a.Severity.String()), a.Name(), a.Text)
}

// Board keeps the active alarms and the last cleared alarms. It is safe
// for concurrent use.
type Board struct {
	mu      sync.Mutex
	active  map[key]*Alarm
	history []Alarm // the cleared alarms, the oldest first
	keep    int     // the size of the history
	log     []Event // the last events, the oldest first, for the status log
	next    int64   // the last ID
	notify  []func(Event)
	now     func() time.Time
}

// key names an alarm on the board.
type key struct{ source, object string }

// New makes an empty board.
//
//   - keep: the number of cleared alarms in the history; 0 for 500.
func New(keep int) *Board {
	return &Board{active: map[key]*Alarm{}, keep: cmp.Or(keep, 500), now: time.Now}
}

// Notify adds a function that gets each event of the board. The
// function runs in the goroutine of the change, after the board is
// unlocked, so it must not block for a long time. Add the functions
// before the first alarm.
func (b *Board) Notify(f func(Event)) {
	b.mu.Lock()
	b.notify = append(b.notify, f)
	b.mu.Unlock()
}

// logSize is the number of events of the status log.
const logSize = 1000

// send keeps the events in the status log and gives them to the
// functions. The caller does not hold the lock.
func (b *Board) send(events ...Event) {
	b.mu.Lock()
	fs := b.notify
	b.log = append(b.log, events...)
	if over := len(b.log) - logSize; over > 0 {
		b.log = slices.Delete(b.log, 0, over)
	}
	b.mu.Unlock()
	for _, e := range events {
		for _, f := range fs {
			f(e)
		}
	}
}

// Set raises an alarm, changes it, or clears it if sev is Cleared.
// Setting the same severity and text again changes nothing.
//
//   - source, object: the name of the fault.
//   - sev: the severity.
//   - text: what is wrong.
func (b *Board) Set(source, object string, sev Severity, text string) {
	if sev <= Cleared {
		b.Clear(source, object)
		return
	}
	sev = min(sev, Critical)
	k := key{source, object}
	b.mu.Lock()
	now := b.now()
	a, ok := b.active[k]
	var e Event
	switch {
	case !ok:
		b.next++
		a = &Alarm{ID: b.next, Source: source, Object: object, Severity: sev, Severest: sev, Text: text, Raised: now, Changed: now}
		b.active[k] = a
		e = Event{Time: now, Kind: Raise, Alarm: *a}
	case a.Severity == sev && a.Text == text:
		b.mu.Unlock()
		return
	default:
		e.From = a.Severity
		if sev > a.Severity {
			a.Acked, a.AckedBy, a.AckedAt = false, "", time.Time{}
		}
		a.Severity, a.Text, a.Changed = sev, text, now
		a.Severest = max(a.Severest, sev)
		e.Time, e.Kind, e.Alarm = now, Change, *a
	}
	b.mu.Unlock()
	b.send(e)
}

// Clear clears an alarm, if it is active, and puts it in the history.
func (b *Board) Clear(source, object string) {
	k := key{source, object}
	b.mu.Lock()
	a, ok := b.active[k]
	if !ok {
		b.mu.Unlock()
		return
	}
	delete(b.active, k)
	e := Event{Kind: Clear, From: a.Severity}
	a.Cleared = b.now()
	e.Time = a.Cleared
	a.Severity = Cleared
	b.history = append(b.history, *a)
	if over := len(b.history) - b.keep; over > 0 {
		b.history = slices.Delete(b.history, 0, over)
	}
	e.Alarm = *a
	b.mu.Unlock()
	b.send(e)
}

// Ack acknowledges an active alarm by its ID and tells if it was
// found.
//
//   - by: the user that acknowledged it.
func (b *Board) Ack(id int64, by string) bool {
	b.mu.Lock()
	var found *Alarm
	for _, a := range b.active {
		if a.ID == id {
			found = a
			break
		}
	}
	if found == nil {
		b.mu.Unlock()
		return false
	}
	if found.Acked {
		b.mu.Unlock()
		return true
	}
	found.Acked, found.AckedBy, found.AckedAt = true, by, b.now()
	e := Event{Time: found.AckedAt, Kind: Ack, Alarm: *found, From: found.Severity}
	b.mu.Unlock()
	b.send(e)
	return true
}

// Active returns the active alarms: the most severe first, then the
// oldest first.
func (b *Board) Active() []Alarm {
	b.mu.Lock()
	out := make([]Alarm, 0, len(b.active))
	for _, a := range b.active {
		out = append(out, *a)
	}
	b.mu.Unlock()
	slices.SortFunc(out, func(x, y Alarm) int {
		return cmp.Or(cmp.Compare(y.Severity, x.Severity), x.Raised.Compare(y.Raised), cmp.Compare(x.ID, y.ID))
	})
	return out
}

// History returns the last n cleared alarms, the newest first. n <= 0
// returns all of them.
func (b *Board) History(n int) []Alarm {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 || n > len(b.history) {
		n = len(b.history)
	}
	out := slices.Clone(b.history[len(b.history)-n:])
	slices.Reverse(out)
	return out
}

// Log returns the last n events of the status log, the newest first.
// n <= 0 returns all of them, up to 1000.
func (b *Board) Log(n int) []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 || n > len(b.log) {
		n = len(b.log)
	}
	out := slices.Clone(b.log[len(b.log)-n:])
	slices.Reverse(out)
	return out
}

// Counts are the numbers of active alarms of each severity.
type Counts [Critical + 1]int

// Highest returns the highest severity with an alarm, or Cleared.
func (c Counts) Highest() Severity {
	for _, s := range Severities {
		if c[s] > 0 {
			return s
		}
	}
	return Cleared
}

// Total returns the number of active alarms.
func (c Counts) Total() int {
	n := 0
	for _, s := range Severities {
		n += c[s]
	}
	return n
}

// Unacked returns the numbers of the active alarms that no operator
// acknowledged.
func (b *Board) Unacked() Counts {
	return b.count(func(a *Alarm) bool { return !a.Acked })
}

// Counts returns the numbers of active alarms of each severity.
func (b *Board) Counts() Counts { return b.count(func(*Alarm) bool { return true }) }

// count counts the active alarms that pass a filter.
func (b *Board) count(pass func(*Alarm) bool) Counts {
	var c Counts
	b.mu.Lock()
	for _, a := range b.active {
		if pass(a) {
			c[a.Severity]++
		}
	}
	b.mu.Unlock()
	return c
}
