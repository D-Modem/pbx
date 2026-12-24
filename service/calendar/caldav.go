package calendar

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

func init() {
	Register("caldav", func(raw json.RawMessage) (Source, error) {
		var c caldavSource
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.URL == "" {
			return nil, errors.New("calendar: caldav needs url (the address of the calendar collection)")
		}
		var err error
		if c.loc, err = loadZone(c.Zone); err != nil {
			return nil, err
		}
		return &c, nil
	})
}

// caldavSource is a calendar collection on a CalDAV server (RFC 4791),
// for example Nextcloud, Radicale, iCloud or Fastmail.
type caldavSource struct {
	URL      string `json:"url"`      // the collection, for example "https://cloud.example.net/remote.php/dav/calendars/ann/personal/"
	User     string `json:"user"`     // for basic authentication
	Password string `json:"password"` // an app password, if the server has them
	Zone     string `json:"zone"`     // the time zone of times with no zone; default the zone of the server
	loc      *time.Location
}

// caldavTime is the time format of CalDAV time ranges.
const caldavTime = "20060102T150405Z"

// calendarQuery is the REPORT body: the events in a time range,
// expanded by the server.
const calendarQuery = `<?xml version="1.0" encoding="utf-8"?>
<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
<d:prop><c:calendar-data><c:expand start="%[1]s" end="%[2]s"/></c:calendar-data></d:prop>
<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"><c:time-range start="%[1]s" end="%[2]s"/></c:comp-filter></c:comp-filter></c:filter>
</c:calendar-query>`

// multistatus is the part of a REPORT answer that Events reads. The
// names have no name space, so that any prefix matches.
type multistatus struct {
	Data []string `xml:"response>propstat>prop>calendar-data"`
}

// Events sends a calendar-query REPORT and reads the calendar data of
// each answer. A server that does not expand gives the series, which
// parseICS expands.
func (c *caldavSource) Events(ctx context.Context, start, end time.Time) ([]Event, error) {
	body := fmt.Sprintf(calendarQuery, start.UTC().Format(caldavTime), end.UTC().Format(caldavTime))
	req, err := http.NewRequestWithContext(ctx, "REPORT", c.URL, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("Depth", "1")
	if c.User != "" {
		req.SetBasicAuth(c.User, c.Password)
	}
	res, err := do(req)
	if err != nil {
		return nil, err
	}
	var ms multistatus
	if err := xml.Unmarshal(res, &ms); err != nil {
		return nil, fmt.Errorf("calendar: caldav answer: %w", err)
	}
	var out []Event
	for _, d := range ms.Data {
		events, err := parseICS(bytes.NewReader([]byte(d)), c.loc, start, end)
		if err != nil {
			return nil, err
		}
		out = append(out, events...)
	}
	return out, nil
}
