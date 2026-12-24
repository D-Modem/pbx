package helpdesk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/api"
)

// request is a request that the fake helpdesk got.
type request struct {
	path, user string
	body       map[string]any
}

// TestOpen opens the ticket of a missed call in a fake helpdesk of
// each type.
func TestOpen(t *testing.T) {
	got := make(chan request, 8)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		user, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Basic "))
		got <- request{path: r.URL.Path, user: string(user), body: body}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	cfgs := []Config{
		{Type: "zendesk", URL: srv.URL + "/z/", User: "agent@example.com", Token: "zt", Group: "360001"},
		{Type: "freshdesk", URL: srv.URL + "/f", Token: "fk", Numbers: []string{"201"}},
		{Type: "servicenow", URL: srv.URL + "/s", User: "dpbx", Token: "pw", Group: "Service Desk", Prefix: "[HQ]"},
		{Type: "jira", URL: srv.URL + "/j", User: "agent@example.com", Token: "jt", Project: "SUP"},
		{Type: "jira", URL: srv.URL + "/x", User: "a", Token: "b", Project: "P", Numbers: []string{"999"}}, // no ticket
	}
	for _, c := range cfgs {
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	hub := api.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	wait := start(ctx, hub, cfgs, slog.New(slog.NewTextHandler(io.Discard, nil)), srv.Client())
	at := time.Date(2026, 12, 24, 14, 5, 0, 0, time.Local)
	hub.RecordCall(module.CallRecord{ID: "1", Src: "+15550001111", Dst: "201", Trunk: "pstn", Mode: "voice", Started: at, Ended: at})
	reqs := map[string]request{}
	for range 4 {
		select {
		case r := <-got:
			reqs[r.path] = r
		case <-time.After(5 * time.Second):
			t.Fatalf("got %d tickets, want 4", len(reqs))
		}
	}
	select {
	case r := <-got:
		t.Errorf("a ticket for a number that is not in numbers: %s", r.path)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	wait()

	const subject = "Missed call from +15550001111 to 201 at 14:05"
	z := reqs["/z/api/v2/tickets.json"]
	tk, _ := z.body["ticket"].(map[string]any)
	if z.user != "agent@example.com/token:zt" || tk["subject"] != subject || tk["group_id"] != 360001.0 {
		t.Errorf("zendesk %+v", z)
	}
	f := reqs["/f/api/v2/tickets"]
	if f.user != "fk:X" || f.body["phone"] != "+15550001111" || f.body["source"] != 3.0 || !strings.Contains(f.body["description"].(string), "<br>") {
		t.Errorf("freshdesk %+v", f)
	}
	s := reqs["/s/api/now/table/incident"]
	if s.user != "dpbx:pw" || s.body["short_description"] != "[HQ] "+subject || s.body["assignment_group"] != "Service Desk" {
		t.Errorf("servicenow %+v", s)
	}
	j := reqs["/j/rest/api/3/issue"]
	raw, _ := json.Marshal(j.body)
	if !strings.Contains(string(raw), `"project":{"key":"SUP"}`) || !strings.Contains(string(raw), `"text":"Caller: +15550001111"`) ||
		!strings.Contains(string(raw), `"issuetype":{"name":"Task"}`) {
		t.Errorf("jira %s", raw)
	}
}

// TestValidate checks the configuration.
func TestValidate(t *testing.T) {
	for _, bad := range []Config{
		{Type: "rt", URL: "https://x", User: "a", Token: "b"},
		{Type: "zendesk", URL: "http://x", User: "a", Token: "b"},
		{Type: "zendesk", URL: "https://x", Token: "b"},
		{Type: "jira", URL: "https://x", User: "a", Token: "b"},
		{Type: "freshdesk", URL: "https://x", Token: "b", Notices: []string{"all"}},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	if err := (Config{Type: "freshdesk", URL: "https://x.freshdesk.com", Token: "k"}).Validate(); err != nil {
		t.Error(err)
	}
}
