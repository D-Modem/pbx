// Package calendar reads the busy times of calendars: an iCalendar URL,
// a CalDAV calendar, a Google calendar or a Microsoft 365 calendar.
// D-PBX uses them to set the presence of a user while a meeting runs,
// and to open or close a schedule of app.timecond, for example on the
// holidays of a holiday calendar.
//
// A Set reads each calendar again at a fixed interval and keeps the
// events of the next two days in memory. A question such as "is the
// calendar busy now" does not wait for the network.
package calendar

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// Event is one busy or free time of a calendar. A recurring event
// gives one Event for each time.
type Event struct {
	Start, End time.Time
	Summary    string
	Free       bool // the event does not block the time: transparent, or "free" in Microsoft 365
}

// Source reads the events of a calendar.
type Source interface {
	// Events returns the events that overlap the time from start to
	// end, with the cancelled events left out.
	Events(ctx context.Context, start, end time.Time) ([]Event, error)
}

// sources are the types of calendars.
var sources = typed.NewRegistry[Source]("calendar")

// Register adds a type of calendar. Call it in init.
func Register(name string, f func(json.RawMessage) (Source, error)) { sources.Register(name, f) }

// Types returns the types of calendars.
func Types() []string { return sources.Names() }

// Open makes a calendar from its configuration object, which has
// "type".
func Open(raw json.RawMessage) (Source, error) { return sources.Open(raw) }

// client is the HTTP client of all sources. Tests replace it.
var client = &http.Client{Timeout: 30 * time.Second}

// Config is the "calendars" object of the configuration file.
type Config struct {
	// Sources are the calendars, by a name that the other settings use.
	Sources map[string]json.RawMessage `json:"sources"`
	// Refresh is the time in seconds between two reads of a calendar;
	// default 300.
	Refresh int `json:"refresh"`
	// Presence are the users whose presence follows a calendar.
	Presence []Presence `json:"presence"`
}

// window is the time after now whose events a Set keeps.
const window = 48 * time.Hour

// entry is one calendar with the events that it read last.
type entry struct {
	name string
	src  Source

	mu     sync.Mutex
	events []Event   // in order of Start, from now-1h to now+window
	read   time.Time // the time of the last good read; zero: none yet
	err    error     // the error of the last read
}

// Set are the configured calendars.
type Set struct {
	cals    map[string]*entry
	refresh time.Duration
	log     *slog.Logger
	now     func() time.Time // tests replace it
}

// New opens the calendars of a configuration.
func New(cfg Config, log *slog.Logger) (*Set, error) {
	s := &Set{cals: map[string]*entry{}, log: log, now: time.Now,
		refresh: time.Duration(cmp.Or(cfg.Refresh, 300)) * time.Second}
	for name, raw := range cfg.Sources {
		src, err := Open(raw)
		if err != nil {
			return nil, fmt.Errorf("calendars.sources.%s: %w", name, err)
		}
		s.cals[name] = &entry{name: name, src: src}
	}
	return s, nil
}

// Has tells if a calendar with a name is configured.
func (s *Set) Has(name string) bool { _, ok := s.cals[name]; return ok }

// Names returns the names of the calendars, in order.
func (s *Set) Names() []string {
	out := make([]string, 0, len(s.cals))
	for n := range s.cals {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Read reads all calendars once. A calendar that fails keeps the
// events of its last good read.
func (s *Set) Read(ctx context.Context) {
	now := s.now()
	for _, e := range s.cals {
		events, err := e.src.Events(ctx, now.Add(-time.Hour), now.Add(window))
		slices.SortFunc(events, func(a, b Event) int { return a.Start.Compare(b.Start) })
		e.mu.Lock()
		e.err = err
		if err == nil {
			e.events, e.read = events, now
		}
		e.mu.Unlock()
		if err != nil {
			s.log.Warn("calendar: read failed", "calendar", e.name, "err", err)
		}
	}
}

// Run reads the calendars now and then at each refresh, until ctx
// ends.
func (s *Set) Run(ctx context.Context) {
	t := time.NewTicker(s.refresh)
	defer t.Stop()
	for {
		s.Read(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// At returns the busy event of a calendar at a time: of the events that
// are not free, the one that ends last. ok is false if no busy event
// runs then, or if the calendar is not known.
func (s *Set) At(name string, t time.Time) (ev Event, ok bool) {
	e := s.cals[name]
	if e == nil {
		return Event{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, x := range e.events {
		if x.Start.After(t) {
			break // the events are in order of Start
		}
		if !x.Free && x.End.After(t) && (!ok || x.End.After(ev.End)) {
			ev, ok = x, true
		}
	}
	return ev, ok
}

// Busy tells if a calendar has a busy event at a time
// (module.Calendars).
func (s *Set) Busy(name string, t time.Time) (bool, error) {
	if !s.Has(name) {
		return false, fmt.Errorf("calendar: no calendar %q", name)
	}
	_, ok := s.At(name, t)
	return ok, nil
}
