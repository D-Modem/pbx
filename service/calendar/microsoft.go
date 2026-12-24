package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// The addresses of Microsoft Entra ID and Microsoft Graph. Tests
// replace them.
var (
	microsoftLogin = "https://login.microsoftonline.com"
	microsoftGraph = "https://graph.microsoft.com/v1.0"
)

func init() {
	Register("microsoft", func(raw json.RawMessage) (Source, error) {
		var c microsoftSource
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.Tenant == "" || c.ClientID == "" || c.ClientSecret == "" || c.User == "" {
			return nil, errors.New("calendar: microsoft needs tenant, client_id, client_secret and user")
		}
		c.tok = &token{url: microsoftLogin + "/" + url.PathEscape(c.Tenant) + "/oauth2/v2.0/token", form: url.Values{
			"grant_type": {"client_credentials"}, "client_id": {c.ClientID},
			"client_secret": {c.ClientSecret}, "scope": {"https://graph.microsoft.com/.default"},
		}}
		return &c, nil
	})
}

// microsoftSource is the calendar of a Microsoft 365 user, read with
// Microsoft Graph. The app registration needs the application
// permission Calendars.Read (or Calendars.ReadBasic).
type microsoftSource struct {
	Tenant       string `json:"tenant"` // the tenant ID or domain
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	User         string `json:"user"` // the user ID or user principal name, for example "ann@example.net"
	tok          *token
}

// graphTime is the time format of Graph with the UTC zone: no offset.
const graphTime = "2006-01-02T15:04:05.9999999"

// utcHeader asks Graph for all times in UTC.
var utcHeader = http.Header{"Prefer": {`outlook.timezone="UTC"`}}

// Events reads the calendar view, in which Graph expands the series.
// "free" and "workingElsewhere" do not block the time.
func (c *microsoftSource) Events(ctx context.Context, start, end time.Time) ([]Event, error) {
	q := url.Values{"startDateTime": {start.UTC().Format(time.RFC3339)}, "endDateTime": {end.UTC().Format(time.RFC3339)},
		"$select": {"subject,start,end,showAs,isCancelled"}, "$top": {"500"}}
	u := microsoftGraph + "/users/" + url.PathEscape(c.User) + "/calendarView?" + q.Encode()
	var out []Event
	for u != "" {
		var res struct {
			Value []struct {
				Subject     string `json:"subject"`
				ShowAs      string `json:"showAs"`
				IsCancelled bool   `json:"isCancelled"`
				Start       struct {
					DateTime string `json:"dateTime"`
				} `json:"start"`
				End struct {
					DateTime string `json:"dateTime"`
				} `json:"end"`
			} `json:"value"`
			Next string `json:"@odata.nextLink"`
		}
		if err := getJSON(ctx, c.tok, u, utcHeader, &res); err != nil {
			return nil, err
		}
		for _, v := range res.Value {
			if v.IsCancelled {
				continue
			}
			s, err1 := time.ParseInLocation(graphTime, v.Start.DateTime, time.UTC)
			e, err2 := time.ParseInLocation(graphTime, v.End.DateTime, time.UTC)
			if err := errors.Join(err1, err2); err != nil {
				return nil, err
			}
			out = append(out, Event{Start: s, End: e, Summary: v.Subject, Free: v.ShowAs == "free" || v.ShowAs == "workingElsewhere"})
		}
		if u = res.Next; len(out) >= maxEvents {
			break
		}
	}
	return out, nil
}
