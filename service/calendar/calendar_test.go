package calendar

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testICS has a weekly meeting with one time removed and one time
// moved, a cancelled event, a free event, an all-day holiday, and an
// event with a Windows zone name.
const testICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\n" +
	"BEGIN:VEVENT\r\nUID:weekly\r\nDTSTAMP:20261201T000000Z\r\nSUMMARY:Standup\r\nDTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\nRRULE:FREQ=WEEKLY;BYDAY=TU\r\nEXDATE:20261215T090000Z\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:weekly\r\nDTSTAMP:20261201T000000Z\r\nSUMMARY:Standup (moved)\r\nRECURRENCE-ID:20261222T090000Z\r\nDTSTART:20261222T110000Z\r\nDTEND:20261222T113000Z\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:gone\r\nDTSTAMP:20261201T000000Z\r\nSTATUS:CANCELLED\r\nDTSTART:20261222T130000Z\r\nDTEND:20261222T140000Z\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:free\r\nDTSTAMP:20261201T000000Z\r\nTRANSP:TRANSPARENT\r\nSUMMARY:Focus\r\nDTSTART:20261222T150000Z\r\nDTEND:20261222T160000Z\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:xmas\r\nDTSTAMP:20261201T000000Z\r\nSUMMARY:Holiday\r\nDTSTART;VALUE=DATE:20261225\r\nDTEND;VALUE=DATE:20261226\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:win\r\nDTSTAMP:20261201T000000Z\r\nSUMMARY:Review\r\nDTSTART;TZID=Pacific Standard Time:20261223T100000\r\nDTEND;TZID=Pacific Standard Time:20261223T110000\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseICS(t *testing.T) {
	events, err := parseICS(strings.NewReader(testICS), time.UTC, utc("2026-12-07T00:00:00Z"), utc("2026-12-27T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		got = append(got, fmt.Sprintf("%s %s-%s free=%v", e.Summary, e.Start.UTC().Format("01-02T15:04"), e.End.UTC().Format("15:04"), e.Free))
	}
	want := []string{
		"Standup 12-08T09:00-09:30 free=false",
		// 12-15 is removed; 12-22 is moved.
		"Standup (moved) 12-22T11:00-11:30 free=false",
		"Focus 12-22T15:00-16:00 free=true",
		"Review 12-23T10:00-11:00 free=false", // the unknown zone uses the default zone
		"Holiday 12-25T00:00-00:00 free=false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("events\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// fakeSource gives fixed events.
type fakeSource []Event

func (f fakeSource) Events(context.Context, time.Time, time.Time) ([]Event, error) { return f, nil }

func testSet(events ...Event) *Set {
	s := &Set{cals: map[string]*entry{"ann": {name: "ann", src: fakeSource(events)}}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.now = func() time.Time { return utc("2026-12-24T10:00:00Z") }
	s.Read(context.Background())
	return s
}

func TestAt(t *testing.T) {
	s := testSet(
		Event{Start: utc("2026-12-24T09:00:00Z"), End: utc("2026-12-24T11:00:00Z"), Summary: "long"},
		Event{Start: utc("2026-12-24T09:30:00Z"), End: utc("2026-12-24T12:00:00Z"), Summary: "longer"},
		Event{Start: utc("2026-12-24T13:00:00Z"), End: utc("2026-12-24T14:00:00Z"), Free: true},
	)
	if ev, ok := s.At("ann", utc("2026-12-24T10:00:00Z")); !ok || ev.Summary != "longer" {
		t.Errorf("at 10:00: %+v %v, want the event that ends last", ev, ok)
	}
	if _, ok := s.At("ann", utc("2026-12-24T13:30:00Z")); ok {
		t.Error("a free event is busy")
	}
	if busy, err := s.Busy("ann", utc("2026-12-24T12:00:00Z")); busy || err != nil {
		t.Errorf("at the end of the event: %v %v", busy, err)
	}
	if _, err := s.Busy("bob", time.Now()); err == nil {
		t.Error("an unknown calendar: no error")
	}
}

// fakeStatus keeps the last status of each user.
type fakeStatus map[string]string

func (f fakeStatus) SetStatus(user, basic, note string, d time.Duration) {
	f[user] = fmt.Sprintf("%s %q %s", basic, note, d)
}

func TestFollower(t *testing.T) {
	s := testSet(Event{Start: utc("2026-12-24T09:30:00Z"), End: utc("2026-12-24T10:30:00Z"), Summary: "Budget"})
	st := fakeStatus{}
	f, err := NewFollower(s, []Presence{{User: "201", Calendar: "ann", Summary: true}}, st)
	if err != nil {
		t.Fatal(err)
	}
	f.Sync(utc("2026-12-24T10:00:00Z"))
	want := fmt.Sprintf("open %q 30m0s", "In a meeting: Budget until "+utc("2026-12-24T10:30:00Z").Local().Format("15:04"))
	if st["201"] != want {
		t.Errorf("status %s, want %s", st["201"], want)
	}
	delete(st, "201")
	f.Sync(utc("2026-12-24T10:01:00Z"))
	if _, ok := st["201"]; ok {
		t.Error("the same event set the status again")
	}
	// The event goes away before its end.
	s.cals["ann"].src = fakeSource(nil)
	s.Read(context.Background())
	f.Sync(utc("2026-12-24T10:02:00Z"))
	if st["201"] != `open "" 0s` {
		t.Errorf("after the event went away: %s", st["201"])
	}
	if _, err := NewFollower(s, []Presence{{User: "201", Calendar: "bob"}}, st); err == nil {
		t.Error("an unknown calendar: no error")
	}
}

// TestSources reads each type of calendar from a fake server.
func TestSources(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	googleToken, googleAPI = srv.URL+"/google/token", srv.URL+"/google"
	microsoftLogin, microsoftGraph = srv.URL+"/ms", srv.URL+"/graph"

	mux.HandleFunc("GET /ics", func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "ann" || p != "pw" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		io.WriteString(w, testICS)
	})
	mux.HandleFunc("REPORT /dav/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Depth") != "1" || !strings.Contains(string(body), `time-range start="20261221T000000Z"`) {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprintf(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav"><d:response><d:href>/dav/1.ics</d:href><d:propstat><d:prop><cal:calendar-data>%s</cal:calendar-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`,
			strings.ReplaceAll(testICS, "&", "&amp;"))
	})
	token := func(grant string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.PostFormValue("grant_type") != grant {
				http.Error(w, "bad grant", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + grant, "expires_in": 3600})
		}
	}
	mux.HandleFunc("POST /google/token", token("refresh_token"))
	mux.HandleFunc("POST /ms/contoso/oauth2/v2.0/token", token("client_credentials"))
	mux.HandleFunc("GET /google/calendars/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-refresh_token" || r.PathValue("id") != "ann@example.net" || r.URL.Query().Get("singleEvents") != "true" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("pageToken") == "" {
			io.WriteString(w, `{"items":[{"summary":"Call","start":{"dateTime":"2026-12-22T10:00:00-05:00"},"end":{"dateTime":"2026-12-22T11:00:00-05:00"}},
				{"status":"cancelled","start":{"dateTime":"2026-12-22T12:00:00Z"},"end":{"dateTime":"2026-12-22T13:00:00Z"}}],"nextPageToken":"p2"}`)
			return
		}
		io.WriteString(w, `{"items":[{"summary":"Holiday","transparency":"transparent","start":{"date":"2026-12-25","timeZone":"UTC"},"end":{"date":"2026-12-26","timeZone":"UTC"}}]}`)
	})
	mux.HandleFunc("GET /graph/users/{user}/calendarView", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-client_credentials" || r.Header.Get("Prefer") != `outlook.timezone="UTC"` {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		io.WriteString(w, `{"value":[{"subject":"1:1","showAs":"busy","start":{"dateTime":"2026-12-22T15:00:00.0000000"},"end":{"dateTime":"2026-12-22T15:30:00.0000000"}},
			{"subject":"Lunch","showAs":"free","start":{"dateTime":"2026-12-22T12:00:00.0000000"},"end":{"dateTime":"2026-12-22T13:00:00.0000000"}},
			{"subject":"Old","isCancelled":true,"start":{"dateTime":"2026-12-22T16:00:00.0000000"},"end":{"dateTime":"2026-12-22T17:00:00.0000000"}}]}`)
	})

	cfgs := map[string]string{
		"ical":      `{"type":"ical","url":"` + srv.URL + `/ics","user":"ann","password":"pw","zone":"UTC"}`,
		"caldav":    `{"type":"caldav","url":"` + srv.URL + `/dav/","zone":"UTC"}`,
		"google":    `{"type":"google","calendar":"ann@example.net","client_id":"c","client_secret":"s","refresh_token":"r"}`,
		"microsoft": `{"type":"microsoft","tenant":"contoso","client_id":"c","client_secret":"s","user":"ann@example.net"}`,
	}
	want := map[string]string{
		"ical":      "Standup (moved) 11:00, Focus 15:00 free, Review 10:00, Holiday 00:00",
		"caldav":    "Standup (moved) 11:00, Focus 15:00 free, Review 10:00, Holiday 00:00",
		"google":    "Call 15:00, Holiday 00:00 free",
		"microsoft": "1:1 15:00, Lunch 12:00 free",
	}
	for name, raw := range cfgs {
		src, err := Open(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		events, err := src.Events(context.Background(), utc("2026-12-21T00:00:00Z"), utc("2026-12-27T00:00:00Z"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []string
		for _, e := range events {
			s := e.Summary + " " + e.Start.UTC().Format("15:04")
			if e.Free {
				s += " free"
			}
			got = append(got, s)
		}
		if g := strings.Join(got, ", "); g != want[name] {
			t.Errorf("%s: %s, want %s", name, g, want[name])
		}
	}
	for _, bad := range []string{`{"type":"ical"}`, `{"type":"caldav"}`, `{"type":"google"}`, `{"type":"microsoft","tenant":"t"}`, `{"type":"exchange"}`} {
		if _, err := Open(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
