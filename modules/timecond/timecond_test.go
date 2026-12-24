package timecond

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// at returns a time in UTC: 2026-12-21 is a Monday.
func at(day int, hhmm string) time.Time {
	t, _ := time.Parse("2006-01-02 15:04", "2026-12-"+string(rune('0'+day/10))+string(rune('0'+day%10))+" "+hhmm)
	return t
}

// TestOpen checks spans, days, midnight and holidays.
func TestOpen(t *testing.T) {
	s, err := Parse([]string{"mon-fri 09:00-17:00", "sat 10:00-12:00", "fri-sat 22:00-02:00"}, []string{"12-25", "2026-12-23"}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		day  int
		hhmm string
		want bool
	}{
		{21, "08:59", false}, // Monday
		{21, "09:00", true},
		{21, "16:59", true},
		{21, "17:00", false},
		{23, "12:00", false}, // a holiday of one year
		{25, "12:00", false}, // a holiday of each year (Friday)
		{26, "11:00", true},  // Saturday
		{26, "01:00", true},  // Saturday, from Friday 22:00
		{26, "23:00", true},  // Saturday 22:00 to Sunday 02:00
		{27, "01:59", true},  // Sunday, from Saturday
		{27, "02:00", false},
		{27, "11:00", false},
		{24, "23:00", false}, // Thursday: no night span
	} {
		if got := s.Open(at(c.day, c.hhmm)); got != c.want {
			t.Errorf("Dec %d %s: open %v, want %v", c.day, c.hhmm, got, c.want)
		}
	}
	// A wrap of days: sat-mon.
	s, _ = Parse([]string{"sat-mon 00:00-24:00"}, nil, time.UTC)
	if !s.Open(at(21, "12:00")) || !s.Open(at(27, "12:00")) || s.Open(at(22, "12:00")) {
		t.Error("sat-mon does not wrap the week")
	}
	// Each day, no days given; and a time zone.
	ny, _ := time.LoadLocation("America/New_York")
	s, _ = Parse([]string{"09:00-17:00"}, nil, ny)
	if !s.Open(at(27, "15:00")) || s.Open(at(27, "13:00")) { // 10:00 and 08:00 in New York
		t.Error("the time zone is not used")
	}
}

// TestParseErrors checks bad rules.
func TestParseErrors(t *testing.T) {
	for _, h := range []string{"09:00", "mon 9-17", "moon 09:00-17:00", "09:00-09:00", "25:00-26:00", "mon tue 09:00-10:00"} {
		if _, err := Parse([]string{h}, nil, time.UTC); err == nil {
			t.Errorf("no error for hours %q", h)
		}
	}
	for _, d := range []string{"13-01", "12", "x-1", "2026-02-32"} {
		if _, err := Parse(nil, []string{d}, time.UTC); err == nil {
			t.Errorf("no error for holiday %q", d)
		}
	}
}

// newApp makes an app with one schedule "office" at a fixed time.
func newApp(t *testing.T, now time.Time) *App {
	t.Helper()
	a := new(App)
	err := a.load(Config{Zone: "UTC", Schedules: map[string]ScheduleConfig{"office": {Hours: []string{"mon-fri 09:00-17:00"}}}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return now }
	return a
}

// TestRun checks the routes of open and closed, and the overrides.
func TestRun(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, at(21, "10:00")) // open
	goto_ := func(args ...string) *module.Goto {
		t.Helper()
		g, ok := errors.AsType[*module.Goto](a.Run(ctx, &moduletest.Call{}, args))
		if !ok {
			t.Fatalf("%v: no goto", args)
		}
		return g
	}
	if g := goto_("office", "100", "voicemail,200"); g.Exten != "100" || g.Context != "" {
		t.Errorf("open: %+v", g)
	}
	a.now = func() time.Time { return at(21, "18:00") }
	if g := goto_("office", "100", "voicemail,200"); g.Exten != "200" || g.Context != "voicemail" {
		t.Errorf("closed: %+v", g)
	}
	c := &moduletest.Call{}
	if err := a.Run(ctx, c, []string{"office", "100"}); err != nil || c.Cause != 16 {
		t.Errorf("closed with no number: %v, cause %d", err, c.Cause)
	}

	// Overrides from a phone.
	mc := moduletest.NewMediaCall()
	if err := a.Run(ctx, mc, []string{"office", "set", "toggle"}); err != nil || mc.Cause != 16 {
		t.Fatalf("toggle: %v", err)
	}
	if open, _ := a.IsOpen("office"); !open {
		t.Error("toggle of a closed schedule is not open")
	}
	if o, _ := a.Set("office", "toggle"); o != Auto {
		t.Errorf("toggle of an override: %v", o)
	}
	a.Set("office", "closed")
	a.now = func() time.Time { return at(21, "10:00") }
	if open, _ := a.IsOpen("office"); open {
		t.Error("closed override is open")
	}
	if st := a.States(); len(st) != 1 || st[0].Open || st[0].Override != Closed {
		t.Errorf("states %+v", st)
	}
	if _, err := a.Set("office", "maybe"); err == nil {
		t.Error("no error for a bad mode")
	}
	if err := a.Run(ctx, &moduletest.Call{}, []string{"nope", "1"}); err == nil {
		t.Error("no error for an unknown schedule")
	}
}

// BenchmarkOpen measures one check of a schedule with four spans and
// ten holidays.
func BenchmarkOpen(b *testing.B) {
	s, _ := Parse([]string{"mon-fri 09:00-12:00", "mon-fri 13:00-17:00", "sat 10:00-14:00", "fri 22:00-02:00"},
		[]string{"01-01", "07-04", "12-24", "12-25", "12-26", "12-31", "2026-11-26", "2026-09-07", "2026-05-25", "2026-01-19"}, time.UTC)
	t := at(22, "15:30")
	b.ReportAllocs()
	for b.Loop() {
		s.Open(t)
	}
}

// fakeCalendars is busy from 12:00 to 13:00 on each day.
type fakeCalendars struct{}

func (fakeCalendars) Busy(name string, t time.Time) (bool, error) {
	if name != "lunch" {
		return false, errors.New("no calendar")
	}
	return t.Hour() == 12, nil
}

// TestCalendar closes a schedule during a busy event, and opens an
// on-call schedule only during a busy event.
func TestCalendar(t *testing.T) {
	a := &App{calendars: fakeCalendars{}}
	err := a.load(Config{Zone: "UTC", Schedules: map[string]ScheduleConfig{
		"office":  {Hours: []string{"mon-fri 09:00-17:00"}, Calendar: "lunch"},
		"on-call": {Calendar: "lunch", CalendarMode: "open"},
	}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, hhmm string
		want       bool
	}{
		{"office", "10:00", true}, {"office", "12:30", false}, {"office", "18:00", false},
		{"on-call", "10:00", false}, {"on-call", "12:30", true},
	} {
		a.now = func() time.Time { return at(21, c.hhmm) }
		if open, _ := a.IsOpen(c.name); open != c.want {
			t.Errorf("%s at %s: open %v, want %v", c.name, c.hhmm, open, c.want)
		}
	}
	for _, bad := range []ScheduleConfig{{Calendar: "dinner"}, {Calendar: "lunch", CalendarMode: "maybe"}} {
		if err := a.load(Config{Schedules: map[string]ScheduleConfig{"x": bad}}, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	if err := new(App).load(Config{Schedules: map[string]ScheduleConfig{"x": {Calendar: "lunch"}}}, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("a calendar with no calendars: no error")
	}
}
