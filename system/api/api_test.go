package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/phonectl"
)

const token = "test-token"

// fakeVM is a voicemail with one box.
type fakeVM struct{ module.Voicemail }

func (fakeVM) HasMailbox(b string) bool { return b == "201" }
func (fakeVM) Counts(string) (int, int) { return 2, 5 }

// newTest makes a server with fake deps.
func newTest(t *testing.T) (*httptest.Server, *Hub, *[]string) {
	t.Helper()
	hub := NewHub()
	var log []string
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{
		Calls: func() []core.CallInfo {
			return []core.CallInfo{{ID: "c1", From: "201", Dest: "600", App: "app.echo", Context: "local", Start: time.Unix(0, 0)}}
		},
		EndCall: func(id string) bool { log = append(log, "end "+id); return id == "c1" },
		Redirect: func(id, context, exten string) bool {
			log = append(log, "redirect "+id+" "+context+" "+exten)
			return id == "c1"
		},
		Originate: func(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
			log = append(log, "originate "+target+" "+dest+" "+c.User+" "+c.Context+" "+ring.String())
			if target == "sip:busy" {
				return "", nil, &module.DialError{Cause: 17, Text: "busy"}
			}
			return "o1", nil, nil
		},
		Registrations: func() []Registration {
			return []Registration{{User: "202"}, {User: "201"}}
		},
		Voicemail:   fakeVM{},
		Conferences: func() []Conference { return []Conference{{Name: "staff", Members: 3}} },
		Schedules:   func() []Schedule { return []Schedule{{Name: "office", Open: true, Override: "auto"}} },
		SetSchedule: func(name, mode string) error {
			if mode == "maybe" {
				return errors.New("bad mode")
			}
			log = append(log, "schedule "+name+" "+mode)
			return nil
		},
		Queues: func() []Queue {
			return []Queue{{Name: "sales", Waiting: 2, Members: []QueueMember{{Target: "sip:201", Calls: 4}}}}
		},
		Reminders: func() []Reminder { return []Reminder{{ID: "r1", User: "201", Text: "Meeting"}} },
		AddReminder: func(r Reminder) (string, error) {
			log = append(log, "remind "+r.User+r.Target+" "+r.At.UTC().Format(time.RFC3339)+" "+r.Text)
			return "r2", nil
		},
		DeleteReminder: func(id string) bool { return id == "r1" },
		ReminderResults: func() []ReminderResult {
			return []ReminderResult{{ID: "r0", User: "+15555550100", Appointment: true, Result: "confirmed", Tries: 1}}
		},
		AIServers: func() []AIServer { return []AIServer{{URL: "http://gpu1:8000", Up: true, Requests: 4}} },
		Campaigns: func() []Campaign { return []Campaign{{Name: "renewals", Queue: "sales", Pending: 2}} },
		CampaignNumbers: func(string) ([]CampaignNumber, error) {
			return []CampaignNumber{{Number: "+15551234567", State: "connected", Tries: 1, Agent: "sip:201"}}, nil
		},
		AddNumbers: func(name string, numbers []string) (int, error) {
			if numbers[0] == "bad" {
				return 0, errors.New("bad number")
			}
			log = append(log, "add "+name+" "+strings.Join(numbers, ","))
			return len(numbers), nil
		},
		ClearNumbers: func(name string) error { log = append(log, "clear "+name); return nil },
		SetCampaign: func(name string, run bool) error {
			log = append(log, fmt.Sprint("run ", name, " ", run))
			return nil
		},
		SetPaused: func(target string, paused bool) error {
			if target != "sip:201" {
				return errors.New("not a member")
			}
			log = append(log, fmt.Sprint("pause ", target, " ", paused))
			return nil
		},
		Doors: func() []string { return []string{"front", "gate"} },
		OpenDoor: func(_ context.Context, name string) error {
			if name == "gate" {
				return errors.New("the station answered 500")
			}
			log = append(log, "open "+name)
			return nil
		},
		Phones:    &fakePhones{log: &log},
		HotDesks:  func() []HotDesk { return []HotDesk{{Desk: "desk1", User: "201"}} },
		HotLogout: func(desk string) bool { return desk == "desk1" },
		Cluster:   func() []ClusterNode { return []ClusterNode{{Name: "pbx1", Self: true, Up: true, Active: true}} },
		Reload:    func(context.Context) error { log = append(log, "reload"); return errors.New("bad file") },
		Events:    hub,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return ts, hub, &log
}

// do sends a request with the token and returns the status and body.
func do(t *testing.T, ts *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b strings.Builder
	bufio.NewReader(res.Body).WriteTo(&b)
	return res.StatusCode, b.String()
}

// TestEndpoints checks each endpoint with fake deps.
func TestEndpoints(t *testing.T) {
	ts, _, log := newTest(t)
	for _, c := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"GET", "/api/v1/calls", "", 200, `"id":"c1"`},
		{"DELETE", "/api/v1/calls/c1", "", 204, ""},
		{"DELETE", "/api/v1/calls/nope", "", 404, "no such call"},
		{"POST", "/api/v1/calls/c1/redirect", `{"exten":"701"}`, 204, ""},
		{"POST", "/api/v1/calls/nope/redirect", `{"exten":"701","context":"local"}`, 404, "no such call"},
		{"POST", "/api/v1/calls/c1/redirect", `{}`, 400, "necessary"},
		{"POST", "/api/v1/originate", `{"target":"sip:201","exten":"15551234567"}`, 201, `"id":"o1"`},
		{"POST", "/api/v1/originate", `{"target":"sip:busy","exten":"1","ring":900}`, 502, `"cause":17`},
		{"POST", "/api/v1/originate", `{"exten":"1"}`, 400, "necessary"},
		{"POST", "/api/v1/originate", `{`, 400, "bad JSON"},
		{"GET", "/api/v1/registrations", "", 200, `[{"user":"201"`},
		{"GET", "/api/v1/voicemail/201", "", 200, `"new":2,"old":5`},
		{"GET", "/api/v1/voicemail/999", "", 404, "no such box"},
		{"GET", "/api/v1/conferences", "", 200, `[{"name":"staff","members":3}]`},
		{"GET", "/api/v1/queues", "", 200, `"waiting":2`},
		{"GET", "/api/v1/schedules", "", 200, `"override":"auto"`},
		{"PUT", "/api/v1/schedules/office", `{"override":"closed"}`, 204, ""},
		{"PUT", "/api/v1/schedules/office", `{"override":"maybe"}`, 400, "bad mode"},
		{"POST", "/api/v1/reload", "", 500, "bad file"},
	} {
		status, body := do(t, ts, c.method, c.path, c.body)
		if status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s", c.method, c.path, status, body)
		}
	}
	want := []string{"end c1", "end nope", "redirect c1  701", "redirect nope local 701", "originate sip:201 15551234567 api local 30s", "originate sip:busy 1 api local 5m0s", "schedule office closed", "reload"}
	if strings.Join(*log, "|") != strings.Join(want, "|") {
		t.Errorf("calls: %q", *log)
	}
}

// TestAuth checks that a bad token is refused, and that a source is
// banned after five bad tokens.
func TestAuth(t *testing.T) {
	ts, _, _ := newTest(t)
	get := func(tok string) int {
		req, _ := http.NewRequest("GET", ts.URL+"/api/v1/calls", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s := get(""); s != 401 {
		t.Fatalf("no token: %d", s)
	}
	for range 5 {
		get("wrong")
	}
	if s := get(token); s != 429 {
		t.Fatalf("after five bad tokens: %d, want 429", s)
	}
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Error("no error with no tokens")
	}
	if _, err := New(Config{Tokens: []string{"abc"}}, Deps{}); err == nil {
		t.Error("no error for a bad hash")
	}
}

// TestEvents reads two events from the stream.
func TestEvents(t *testing.T) {
	ts, hub, _ := newTest(t)
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	r := bufio.NewReader(res.Body)
	r.ReadString('\n') // the first comment
	r.ReadString('\n')
	now := time.Now()
	hub.CallStarted(core.CallInfo{ID: "c9", From: "201", Dest: "600", Start: now})
	hub.RecordCall(module.CallRecord{ID: "c9", Disposition: module.DispAnswered, Answered: now, Ended: now})
	var got []Event
	for len(got) < 2 {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var e Event
			if err := json.Unmarshal([]byte(data), &e); err != nil {
				t.Fatal(err)
			}
			got = append(got, e)
		}
	}
	if got[0].Type != "call.start" || got[0].Call.ID != "c9" || got[1].Type != "call.end" || got[1].Record.Answered == nil {
		t.Fatalf("events: %+v", got)
	}
}

// BenchmarkAuth measures the token check of one request.
func BenchmarkAuth(b *testing.B) {
	s, _ := New(Config{Tokens: []string{HashToken(token)}}, Deps{Calls: func() []core.CallInfo { return nil }})
	req := httptest.NewRequest("GET", "/api/v1/calls", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	b.ReportAllocs()
	for b.Loop() {
		s.authorized(httptest.NewRecorder(), req)
	}
}

// TestReminders checks the endpoints of the reminder calls.
func TestReminders(t *testing.T) {
	ts, _, log := newTest(t)
	if code, body := do(t, ts, "GET", "/api/v1/reminders", ""); code != 200 || !strings.Contains(body, `"text":"Meeting"`) {
		t.Errorf("list: %d %s", code, body)
	}
	if code, body := do(t, ts, "POST", "/api/v1/reminders", `{"user":"202","at":"2027-01-05T09:00:00-06:00","text":"Call the bank"}`); code != 201 || !strings.Contains(body, "r2") {
		t.Errorf("add: %d %s", code, body)
	}
	for _, bad := range []string{`{"at":"2027-01-05T09:00:00Z"}`, `{"user":"202"}`, `{"target":"201","at":"2027-01-05T09:00:00Z"}`, `{`} {
		if code, _ := do(t, ts, "POST", "/api/v1/reminders", bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, body := do(t, ts, "GET", "/api/v1/reminders/results", ""); code != 200 || !strings.Contains(body, `"result":"confirmed"`) {
		t.Errorf("results: %d %s", code, body)
	}
	if code, body := do(t, ts, "GET", "/api/v1/ai", ""); code != 200 || !strings.Contains(body, `"url":"http://gpu1:8000","up":true`) {
		t.Errorf("ai: %d %s", code, body)
	}
	if code, _ := do(t, ts, "DELETE", "/api/v1/reminders/r1", ""); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if code, _ := do(t, ts, "DELETE", "/api/v1/reminders/nope", ""); code != 404 {
		t.Errorf("delete unknown: %d", code)
	}
	if got := (*log)[len(*log)-1]; got != "remind 202 2027-01-05T15:00:00Z Call the bank" {
		t.Errorf("log %q", got)
	}
}

// TestCampaigns checks the endpoints of the outbound campaigns.
func TestCampaigns(t *testing.T) {
	ts, _, log := newTest(t)
	for _, c := range []struct {
		method, path, body string
		code               int
		has, log           string
	}{
		{"GET", "/api/v1/campaigns", "", 200, `"pending":2`, ""},
		{"GET", "/api/v1/campaigns/renewals/numbers", "", 200, `"agent":"sip:201"`, ""},
		{"GET", "/api/v1/campaigns/nope/numbers", "", 404, "", ""},
		{"POST", "/api/v1/campaigns/renewals/numbers", `{"numbers":["+1555","+1666"]}`, 200, `"added":2`, "add renewals +1555,+1666"},
		{"POST", "/api/v1/campaigns/renewals/numbers", `{"numbers":["bad"]}`, 400, "", ""},
		{"POST", "/api/v1/campaigns/renewals/numbers", `{"numbers":[]}`, 400, "", ""},
		{"PUT", "/api/v1/campaigns/renewals", `{"running":true}`, 204, "", "run renewals true"},
		{"PUT", "/api/v1/campaigns/renewals", `{}`, 400, "", ""},
		{"PUT", "/api/v1/queues/members/sip:201", `{"paused":true}`, 204, "", "pause sip:201 true"},
		{"PUT", "/api/v1/queues/members/sip:299", `{"paused":true}`, 404, "", ""},
		{"PUT", "/api/v1/queues/members/sip:201", `{}`, 400, "", ""},
		{"PUT", "/api/v1/campaigns/nope", `{"running":true}`, 404, "", ""},
		{"DELETE", "/api/v1/campaigns/renewals/numbers", "", 204, "", "clear renewals"},
	} {
		n := len(*log)
		code, body := do(t, ts, c.method, c.path, c.body)
		if code != c.code || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
		if c.log != "" && (len(*log) == n || (*log)[len(*log)-1] != c.log) {
			t.Errorf("%s %s: log %q", c.method, c.path, *log)
		}
	}
}

// TestDoors checks the list of doors and the open endpoint.
func TestDoors(t *testing.T) {
	ts, _, log := newTest(t)
	if code, body := do(t, ts, "GET", "/api/v1/doors", ""); code != 200 || body != `["front","gate"]`+"\n" {
		t.Errorf("list: %d %q", code, body)
	}
	for path, want := range map[string]int{"front": 204, "gate": 502, "back": 404} {
		if code, _ := do(t, ts, "POST", "/api/v1/doors/"+path+"/open", ""); code != want {
			t.Errorf("open %s: %d, want %d", path, code, want)
		}
	}
	if got := (*log)[len(*log)-1]; got != "open front" {
		t.Errorf("log %q", got)
	}
}

// fakePhones keeps the phone actions in the log of the test.
type fakePhones struct{ log *[]string }

// Do keeps the action; phone 299 is not registered and 202 cannot hang up.
func (f *fakePhones) Do(_ context.Context, user, action string) error {
	switch {
	case user == "299":
		return errors.New("not registered")
	case user == "202" && action == "hangup":
		return phonectl.ErrNotSupported
	}
	*f.log = append(*f.log, action+" "+user)
	return nil
}

// Text keeps the text.
func (f *fakePhones) Text(_ context.Context, user, text string) error {
	*f.log = append(*f.log, "text "+user+" "+text)
	return nil
}

// TestPhones checks the control of the desk phones.
func TestPhones(t *testing.T) {
	ts, _, log := newTest(t)
	for _, c := range []struct {
		path, body string
		code       int
		log        string
	}{
		{"/api/v1/phones/201/answer", "", 204, "answer 201"},
		{"/api/v1/phones/201/hold", "", 204, "hold 201"},
		{"/api/v1/phones/201/text", `{"text":"Call from ACME"}`, 204, "text 201 Call from ACME"},
		{"/api/v1/phones/201/text", `{}`, 400, ""},
		{"/api/v1/phones/201/dance", "", 404, ""},
		{"/api/v1/phones/299/answer", "", 502, ""},
		{"/api/v1/phones/202/hangup", "", 422, ""},
	} {
		n := len(*log)
		if code, body := do(t, ts, "POST", c.path, c.body); code != c.code {
			t.Errorf("%s: %d %s", c.path, code, body)
		}
		if c.log != "" && (len(*log) == n || (*log)[len(*log)-1] != c.log) {
			t.Errorf("%s: log %q", c.path, *log)
		}
	}
}

// TestHotDesks checks the list of hot-desk log-ins and a logout.
func TestHotDesks(t *testing.T) {
	ts, _, _ := newTest(t)
	if code, body := do(t, ts, "GET", "/api/v1/hotdesks", ""); code != 200 || !strings.Contains(body, `"desk":"desk1"`) || strings.Contains(body, "until") {
		t.Errorf("list: %d %s", code, body)
	}
	if code, _ := do(t, ts, "DELETE", "/api/v1/hotdesks/desk1", ""); code != 204 {
		t.Errorf("logout: %d", code)
	}
	if code, _ := do(t, ts, "DELETE", "/api/v1/hotdesks/desk9", ""); code != 404 {
		t.Errorf("logout of a free desk: %d", code)
	}
}

// TestCluster checks the list of the nodes of the cluster.
func TestCluster(t *testing.T) {
	ts, _, _ := newTest(t)
	if code, body := do(t, ts, "GET", "/api/v1/cluster", ""); code != 200 || !strings.Contains(body, `"name":"pbx1","self":true,"up":true,"active":true`) {
		t.Errorf("GET /cluster: %d %s", code, body)
	}
}
