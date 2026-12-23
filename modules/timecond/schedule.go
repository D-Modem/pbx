package timecond

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// span is one rule of open hours: some days of the week, and a time of
// day. A span whose end is before its start goes past midnight, and
// its days are the days that it starts.
type span struct {
	days       [7]bool // by time.Weekday
	start, end int     // minutes after midnight; end is exclusive
}

// date is a closed day: a holiday. A year of 0 is each year.
type date struct {
	year  int
	month time.Month
	day   int
}

// Schedule is a parsed set of open hours and closed days.
type Schedule struct {
	spans    []span
	holidays []date
	loc      *time.Location
}

// dayNames are the day names of a span, by time.Weekday.
var dayNames = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// Parse reads a schedule.
//
//   - hours: the open hours, for example "mon-fri 09:00-17:00" or
//     "sat,sun 10:00-14:00". With no days, the span is each day. A
//     time range that ends before it starts goes past midnight.
//   - holidays: the closed days, "MM-DD" for each year or
//     "YYYY-MM-DD" for one day.
//   - loc: the time zone of the hours and the days.
func Parse(hours, holidays []string, loc *time.Location) (*Schedule, error) {
	s := &Schedule{loc: loc}
	for _, h := range hours {
		sp, err := parseSpan(h)
		if err != nil {
			return nil, err
		}
		s.spans = append(s.spans, sp)
	}
	for _, h := range holidays {
		d, err := parseDate(h)
		if err != nil {
			return nil, err
		}
		s.holidays = append(s.holidays, d)
	}
	return s, nil
}

// parseSpan reads one rule of open hours.
func parseSpan(s string) (span, error) {
	var sp span
	fields := strings.Fields(strings.ToLower(s))
	var days, hours string
	switch len(fields) {
	case 1:
		hours = fields[0]
		sp.days = [7]bool{true, true, true, true, true, true, true}
	case 2:
		days, hours = fields[0], fields[1]
		for part := range strings.SplitSeq(days, ",") {
			from, to, isRange := strings.Cut(part, "-")
			a, ok1 := dayNames[from]
			b, ok2 := dayNames[to]
			if !ok1 || isRange && !ok2 {
				return sp, fmt.Errorf("timecond: %q: bad days %q", s, part)
			}
			if !isRange {
				b = a
			}
			for d := a; ; d = (d + 1) % 7 {
				sp.days[d] = true
				if d == b {
					break
				}
			}
		}
	default:
		return sp, fmt.Errorf("timecond: %q: use \"days HH:MM-HH:MM\"", s)
	}
	from, to, ok := strings.Cut(hours, "-")
	if !ok {
		return sp, fmt.Errorf("timecond: %q: no time range", s)
	}
	var err1, err2 error
	sp.start, err1 = parseClock(from)
	sp.end, err2 = parseClock(to)
	if err1 != nil || err2 != nil || sp.start == sp.end {
		return sp, fmt.Errorf("timecond: %q: bad time range %q", s, hours)
	}
	return sp, nil
}

// parseClock reads "HH:MM" as minutes after midnight. "24:00" is the
// end of the day.
func parseClock(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || mm < 0 || mm > 59 || hh > 24 || hh == 24 && mm != 0 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	return hh*60 + mm, nil
}

// parseDate reads "MM-DD" or "YYYY-MM-DD".
func parseDate(s string) (date, error) {
	parts := strings.Split(s, "-")
	n := make([]int, len(parts))
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil {
			return date{}, fmt.Errorf("timecond: bad holiday %q", s)
		}
		n[i] = v
	}
	var d date
	switch len(n) {
	case 2:
		d = date{month: time.Month(n[0]), day: n[1]}
	case 3:
		d = date{year: n[0], month: time.Month(n[1]), day: n[2]}
	default:
		return d, fmt.Errorf("timecond: bad holiday %q: use MM-DD or YYYY-MM-DD", s)
	}
	if d.month < 1 || d.month > 12 || d.day < 1 || d.day > 31 {
		return d, fmt.Errorf("timecond: bad holiday %q", s)
	}
	return d, nil
}

// Open tells if the schedule is open at a time: the time is in a span,
// and the day is not a holiday. A schedule with no hours is open each
// day that is not a holiday.
func (s *Schedule) Open(t time.Time) bool {
	t = t.In(s.loc)
	y, mo, d := t.Date()
	for _, h := range s.holidays {
		if h.month == mo && h.day == d && (h.year == 0 || h.year == y) {
			return false
		}
	}
	if len(s.spans) == 0 {
		return true
	}
	min := t.Hour()*60 + t.Minute()
	wd := t.Weekday()
	yesterday := (wd + 6) % 7
	for _, sp := range s.spans {
		if sp.start < sp.end {
			if sp.days[wd] && min >= sp.start && min < sp.end {
				return true
			}
			continue
		}
		// Past midnight: the part of today, or the part that started
		// yesterday.
		if sp.days[wd] && min >= sp.start || sp.days[yesterday] && min < sp.end {
			return true
		}
	}
	return false
}
