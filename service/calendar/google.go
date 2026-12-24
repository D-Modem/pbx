package calendar

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// The addresses of the Google APIs. Tests replace them.
var (
	googleToken = "https://oauth2.googleapis.com/token"
	googleAPI   = "https://www.googleapis.com/calendar/v3"
)

func init() {
	Register("google", func(raw json.RawMessage) (Source, error) {
		var c googleSource
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.ClientID == "" || c.ClientSecret == "" || c.RefreshToken == "" {
			return nil, errors.New("calendar: google needs client_id, client_secret and refresh_token")
		}
		c.Calendar = cmp.Or(c.Calendar, "primary")
		c.tok = &token{url: googleToken, form: url.Values{
			"grant_type": {"refresh_token"}, "client_id": {c.ClientID},
			"client_secret": {c.ClientSecret}, "refresh_token": {c.RefreshToken},
		}}
		return &c, nil
	})
}

// googleSource is a Google calendar, read with the Calendar API and an
// OAuth refresh token with the scope calendar.readonly (or
// calendar.events.readonly).
type googleSource struct {
	Calendar     string `json:"calendar"` // the calendar ID, for example "ann@example.net"; default "primary"
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	tok          *token
}

// googleTime is a start or an end: dateTime for a timed event, date
// for an all-day event.
type googleTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
	TimeZone string `json:"timeZone"`
}

// parse returns the time. An all-day date is midnight in the zone of
// the event, or else in the zone of the server.
func (g googleTime) parse() (time.Time, error) {
	if g.DateTime != "" {
		return time.Parse(time.RFC3339, g.DateTime)
	}
	loc, err := loadZone(g.TimeZone)
	if err != nil {
		loc = time.Local
	}
	return time.ParseInLocation(time.DateOnly, g.Date, loc)
}

// Events lists the events with singleEvents=true, so that Google
// expands the series.
func (c *googleSource) Events(ctx context.Context, start, end time.Time) ([]Event, error) {
	q := url.Values{"timeMin": {start.UTC().Format(time.RFC3339)}, "timeMax": {end.UTC().Format(time.RFC3339)},
		"singleEvents": {"true"}, "orderBy": {"startTime"}, "maxResults": {"2500"}}
	var out []Event
	for page := ""; ; {
		if page != "" {
			q.Set("pageToken", page)
		}
		var res struct {
			Items []struct {
				Summary      string     `json:"summary"`
				Status       string     `json:"status"`
				Transparency string     `json:"transparency"`
				Start        googleTime `json:"start"`
				End          googleTime `json:"end"`
			} `json:"items"`
			NextPageToken string `json:"nextPageToken"`
		}
		u := googleAPI + "/calendars/" + url.PathEscape(c.Calendar) + "/events?" + q.Encode()
		if err := getJSON(ctx, c.tok, u, nil, &res); err != nil {
			return nil, err
		}
		for _, it := range res.Items {
			if it.Status == "cancelled" {
				continue
			}
			s, err1 := it.Start.parse()
			e, err2 := it.End.parse()
			if err := errors.Join(err1, err2); err != nil {
				return nil, err
			}
			out = append(out, Event{Start: s, End: e, Summary: it.Summary, Free: it.Transparency == "transparent"})
		}
		if page = res.NextPageToken; page == "" || len(out) >= maxEvents {
			return out, nil
		}
	}
}
