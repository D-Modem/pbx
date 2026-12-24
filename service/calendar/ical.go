package calendar

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"github.com/D-Modem/pbx/internal/typed"
)

func init() {
	Register("ical", func(raw json.RawMessage) (Source, error) {
		var c icalSource
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.URL == "" {
			return nil, errors.New("calendar: ical needs url")
		}
		var err error
		if c.loc, err = loadZone(c.Zone); err != nil {
			return nil, err
		}
		return &c, nil
	})
}

// maxEvents is the most events that one read gives, so that a rule with
// no end cannot fill the memory.
const maxEvents = 5000

// icalSource is an iCalendar file at a URL: the secret address of a
// Google calendar, a published Outlook calendar, or any .ics file.
type icalSource struct {
	URL      string `json:"url"`
	User     string `json:"user"`     // for basic authentication; empty for none
	Password string `json:"password"` // for basic authentication
	Zone     string `json:"zone"`     // the time zone of times with no zone; default the zone of the server
	loc      *time.Location
}

// loadZone returns a time zone by its IANA name; empty gives the zone
// of the server.
func loadZone(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	return time.LoadLocation(name)
}

// Events gets the file and expands its events.
func (c *icalSource) Events(ctx context.Context, start, end time.Time) ([]Event, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return nil, err
	}
	if c.User != "" {
		req.SetBasicAuth(c.User, c.Password)
	}
	body, err := do(req)
	if err != nil {
		return nil, err
	}
	return parseICS(strings.NewReader(string(body)), c.loc, start, end)
}

// do sends a request and returns the body of a 2xx response. A 401 or
// 403 is permanent: the error says so.
func do(req *http.Request) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(body[:min(len(body), 200)]))
		return nil, fmt.Errorf("calendar: %s %s: %s %s", req.Method, req.URL.Redacted(), res.Status, msg)
	}
	return body, nil
}

// parseICS reads one or more iCalendar objects and returns the events
// that overlap the time from start to end. It expands recurring
// events, and an event with a RECURRENCE-ID replaces the time of the
// series that it changes.
//
//   - loc: the time zone of times with no zone, and of times whose
//     TZID Go does not know (for example a Windows zone name).
func parseICS(r io.Reader, loc *time.Location, start, end time.Time) ([]Event, error) {
	dec := ical.NewDecoder(r)
	var out []Event
	for {
		cal, err := dec.Decode()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		events, err := expand(cal.Events(), loc, start, end)
		if err != nil {
			return nil, err
		}
		out = append(out, events...)
	}
	return out, nil
}

// times returns the start and the end of an event.
func times(e *ical.Event, loc *time.Location) (time.Time, time.Time, error) {
	fixZone(e.Props.Get(ical.PropDateTimeStart))
	fixZone(e.Props.Get(ical.PropDateTimeEnd))
	for i := range e.Props[ical.PropExceptionDates] {
		fixZone(&e.Props[ical.PropExceptionDates][i])
	}
	s, err := e.DateTimeStart(loc)
	if err != nil {
		return s, s, err
	}
	en, err := e.DateTimeEnd(loc)
	if err != nil || en.IsZero() {
		en = s
	}
	return s, en, err
}

// fixZone removes a TZID that Go cannot load, so that the time uses
// the default zone.
func fixZone(p *ical.Prop) {
	if p == nil {
		return
	}
	if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			p.Params.Del(ical.PropTimezoneID)
		}
	}
}

// expand returns the times of a list of VEVENTs that overlap the time
// from start to end.
func expand(vevents []ical.Event, loc *time.Location, start, end time.Time) ([]Event, error) {
	// The changed times of a series: UID and the original start.
	changed := map[string]bool{}
	for i := range vevents {
		if rid := vevents[i].Props.Get(ical.PropRecurrenceID); rid != nil {
			fixZone(rid)
			if t, err := rid.DateTime(loc); err == nil {
				changed[uid(&vevents[i])+"/"+t.UTC().Format(time.RFC3339)] = true
			}
		}
	}
	var out []Event
	for i := range vevents {
		v := &vevents[i]
		if st, err := v.Status(); err == nil && st == ical.EventCancelled {
			continue
		}
		s, e, err := times(v, loc)
		if err != nil {
			return nil, fmt.Errorf("calendar: event %s: %w", uid(v), err)
		}
		ev := Event{Summary: text(v, ical.PropSummary), Free: strings.EqualFold(text(v, ical.PropTransparency), "TRANSPARENT")}
		set, err := v.RecurrenceSet(loc)
		if err != nil {
			return nil, fmt.Errorf("calendar: event %s: %w", uid(v), err)
		}
		if set == nil || v.Props.Get(ical.PropRecurrenceID) != nil {
			if s.Before(end) && e.After(start) {
				ev.Start, ev.End = s, e
				out = append(out, ev)
			}
			continue
		}
		// The times that start before the window can still overlap it.
		d := e.Sub(s)
		for _, t := range set.Between(start.Add(-d), end, true) {
			if changed[uid(v)+"/"+t.UTC().Format(time.RFC3339)] || !t.Add(d).After(start) {
				continue
			}
			ev.Start, ev.End = t, t.Add(d)
			out = append(out, ev)
			if len(out) >= maxEvents {
				return out, nil
			}
		}
	}
	slices.SortFunc(out, func(a, b Event) int { return a.Start.Compare(b.Start) })
	return out, nil
}

// text returns a text property of an event, or "".
func text(e *ical.Event, name string) string {
	v, _ := e.Props.Text(name)
	return v
}

// uid returns the UID of an event.
func uid(e *ical.Event) string { return cmp.Or(text(e, ical.PropUID), "?") }
