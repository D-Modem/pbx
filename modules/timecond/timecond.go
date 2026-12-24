// Package timecond is the app.timecond module: it sends a call to one
// number when a schedule is open, and to another number when it is
// closed, for example to voicemail after office hours. A phone can
// force a schedule open or closed (day and night mode).
package timecond

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.timecond", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.timecond.
type Config struct {
	Zone      string                    `json:"zone"`      // the IANA time zone, for example "America/New_York"; default the zone of the server
	Schedules map[string]ScheduleConfig `json:"schedules"` // the schedules, by name
}

// ScheduleConfig is the configuration of one schedule.
type ScheduleConfig struct {
	Hours    []string `json:"hours"`    // the open hours, for example "mon-fri 09:00-17:00"
	Holidays []string `json:"holidays"` // the closed days, "MM-DD" or "YYYY-MM-DD"
	Zone     string   `json:"zone"`     // the time zone of this schedule; default Config.Zone
	// Calendar is the name of a calendar in "calendars" → "sources".
	// Empty: none. A busy event of the calendar closes the schedule,
	// or with CalendarMode "open", the schedule is open only during a
	// busy event (and in its hours).
	Calendar     string `json:"calendar"`
	CalendarMode string `json:"calendar_mode"` // "closed" (default) or "open"
}

// Override is the state that a phone set for a schedule.
type Override int

// The overrides.
const (
	Auto   Override = iota // the schedule decides
	Open                   // open until a phone sets it again
	Closed                 // closed until a phone sets it again
)

// String returns the name of the override.
func (o Override) String() string { return [...]string{"auto", "open", "closed"}[o] }

// errArgs tells that the arguments of a route are wrong.
var errArgs = errors.New(`app.timecond: use ["schedule", "open number", "closed number"] or ["schedule", "set", "open|closed|auto|toggle"]`)

// App is the time condition application.
type App struct {
	schedules map[string]*Schedule
	cals      map[string]calendarRule // the calendar of each schedule that has one
	calendars module.Calendars        // nil: no calendars
	log       *slog.Logger
	now       func() time.Time

	mu        sync.Mutex
	overrides map[string]Override
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// calendarRule is the calendar of one schedule.
type calendarRule struct {
	name  string
	opens bool // a busy event opens the schedule; else it closes it
}

// Provision reads and parses the schedules.
func (a *App) Provision(host module.Host) error {
	var cfg Config
	if err := host.Decode(&cfg); err != nil {
		return err
	}
	if c, ok := host.(module.Calendars); ok {
		a.calendars = c
	}
	return a.load(cfg, host.Logger())
}

// load parses the schedules of a configuration.
func (a *App) load(cfg Config, log *slog.Logger) error {
	zone, err := loadZone(cfg.Zone, time.Local)
	if err != nil {
		return err
	}
	a.schedules, a.overrides, a.log, a.now = map[string]*Schedule{}, map[string]Override{}, log, time.Now
	a.cals = map[string]calendarRule{}
	for name, sc := range cfg.Schedules {
		if sc.Calendar != "" {
			if !slices.Contains([]string{"", "closed", "open"}, sc.CalendarMode) {
				return fmt.Errorf("schedule %q: calendar_mode %q is not closed or open", name, sc.CalendarMode)
			}
			if a.calendars == nil {
				return fmt.Errorf("schedule %q: calendar %q: no calendars", name, sc.Calendar)
			}
			if _, err := a.calendars.Busy(sc.Calendar, time.Now()); err != nil {
				return fmt.Errorf("schedule %q: %w", name, err)
			}
			a.cals[name] = calendarRule{name: sc.Calendar, opens: sc.CalendarMode == "open"}
		}
		loc, err := loadZone(sc.Zone, zone)
		if err != nil {
			return fmt.Errorf("schedule %q: %w", name, err)
		}
		s, err := Parse(sc.Hours, sc.Holidays, loc)
		if err != nil {
			return fmt.Errorf("schedule %q: %w", name, err)
		}
		a.schedules[name] = s
	}
	return nil
}

// loadZone returns a time zone by name, or def for an empty name.
func loadZone(name string, def *time.Location) (*time.Location, error) {
	if name == "" {
		return def, nil
	}
	return time.LoadLocation(name)
}

// IsOpen tells if a schedule is open now, with its override.
func (a *App) IsOpen(name string) (open, ok bool) {
	s, ok := a.schedules[name]
	if !ok {
		return false, false
	}
	a.mu.Lock()
	o := a.overrides[name]
	a.mu.Unlock()
	switch o {
	case Open:
		return true, true
	case Closed:
		return false, true
	}
	return a.auto(name, s), true
}

// auto tells if a schedule is open now with no override: in its hours,
// and with the state of its calendar.
func (a *App) auto(name string, s *Schedule) bool {
	now := a.now()
	open := s.Open(now)
	rule, ok := a.cals[name]
	if !ok || !open {
		return open
	}
	busy, err := a.calendars.Busy(rule.name, now)
	if err != nil {
		a.log.Warn("app.timecond: calendar", "schedule", name, "err", err)
		return open
	}
	return busy == rule.opens
}

// State is the state of one schedule, for the control API.
type State struct {
	Name     string
	Open     bool
	Override Override
}

// States returns the state of each schedule, sorted by name.
func (a *App) States() []State {
	out := make([]State, 0, len(a.schedules))
	for name := range a.schedules {
		open, _ := a.IsOpen(name)
		a.mu.Lock()
		o := a.overrides[name]
		a.mu.Unlock()
		out = append(out, State{Name: name, Open: open, Override: o})
	}
	slices.SortFunc(out, func(x, y State) int { return cmp.Compare(x.Name, y.Name) })
	return out
}

// Set sets the override of a schedule. "toggle" forces the state that
// is not the current state, or goes back to auto from a forced state.
//
//   - mode: "open", "closed", "auto" or "toggle".
func (a *App) Set(name, mode string) (Override, error) {
	if _, ok := a.schedules[name]; !ok {
		return Auto, fmt.Errorf("app.timecond: no schedule %q", name)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var o Override
	switch mode {
	case "open":
		o = Open
	case "closed":
		o = Closed
	case "auto":
		o = Auto
	case "toggle":
		switch {
		case a.overrides[name] != Auto:
			o = Auto
		case a.auto(name, a.schedules[name]):
			o = Closed
		default:
			o = Open
		}
	default:
		return Auto, errArgs
	}
	a.overrides[name] = o
	return o, nil
}

// Run sends the call to the open or the closed number of a schedule,
// or sets the override of a schedule.
//
//   - args: ["schedule", "open number", "closed number"]. A number can
//     be "context,number" to change the context too. An empty closed
//     number hangs up when the schedule is closed.
//     ["schedule", "set", "mode"] sets the override (mode is "open",
//     "closed", "auto" or "toggle") and plays a tone: three short
//     tones for open, two beeps for closed, one beep for auto.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) < 2 {
		return errArgs
	}
	name := args[0]
	if args[1] == "set" {
		if len(args) < 3 {
			return errArgs
		}
		return a.set(ctx, call, name, args[2])
	}
	open, ok := a.IsOpen(name)
	if !ok {
		return fmt.Errorf("app.timecond: no schedule %q", name)
	}
	dest := args[1]
	if !open {
		dest = ""
		if len(args) > 2 {
			dest = args[2]
		}
	}
	if dest == "" {
		return call.Hangup(ctx, 16)
	}
	g := &module.Goto{Exten: dest}
	if c, e, ok := strings.Cut(dest, ","); ok {
		g.Context, g.Exten = c, e
	}
	return g
}

// set changes the override of a schedule from a phone.
func (a *App) set(ctx context.Context, call module.Call, name, mode string) error {
	o, err := a.Set(name, mode)
	if err != nil {
		return errors.Join(err, call.Hangup(ctx, 21))
	}
	a.log.Info("timecond: override", "schedule", name, "state", o.String(), "by", call.Caller().User)
	if err := call.Answer(ctx); err != nil {
		return err
	}
	t := tone.Beep
	switch o {
	case Open:
		t = tone.Accept
	case Closed:
		t.Count = 2
	}
	if err := tone.NewPlayer(call.Media()).Play(ctx, t.Source(), 0); err != nil {
		return err
	}
	return call.Hangup(ctx, 16)
}
