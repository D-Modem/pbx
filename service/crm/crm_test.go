package crm

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

var quiet = slog.New(slog.DiscardHandler)

// fakeServer records the requests and answers with h.
type fakeServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string // "METHOD path?query body"
}

func serve(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body string)) *fakeServer {
	f := &fakeServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		f.mu.Unlock()
		h(w, r, string(b))
	}))
	t.Cleanup(f.Close)
	return f
}

// find returns the first request that starts with prefix.
func (f *fakeServer) find(prefix string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if strings.HasPrefix(r, prefix) {
			return r
		}
	}
	return ""
}

var started = time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)

// call is an answered inbound call of 65 s.
var call = Call{ID: "c1", Inbound: true, Number: "+15551234567", User: "201", Result: "answered", Started: started, Talk: 65 * time.Second}

func TestHubSpot(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if r.Header.Get("Authorization") != "Bearer pat" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/crm/v3/objects/contacts/search" {
			io.WriteString(w, `{"results":[
				{"id":"1","properties":{"firstname":"Other","phone":"999","company":""}},
				{"id":"2","properties":{"firstname":"Ada","lastname":"Lovelace","company":"Acme","mobilephone":"(555) 123-4567"}}]}`)
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"9"}`)
	})
	c, err := newHubSpot(HubSpotConfig{Token: "pat", URL: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.Lookup(context.Background(), "+1 555 123 4567")
	if err != nil || ct == nil || ct.ID != "2" || ct.Display() != "Ada Lovelace (Acme)" {
		t.Fatalf("lookup %+v %v", ct, err)
	}
	if err := c.(CallLogger).LogCall(context.Background(), call, ct); err != nil {
		t.Fatal(err)
	}
	r := s.find("POST /crm/v3/objects/calls")
	for _, want := range []string{`"hs_call_direction":"INBOUND"`, `"hs_call_duration":"65000"`, `"hs_call_status":"COMPLETED"`, `"associationTypeId":194`, `"id":"2"`, `"hs_timestamp":"2027-01-05T09:00:00.000Z"`} {
		if !strings.Contains(r, want) {
			t.Errorf("call has no %s: %s", want, r)
		}
	}
	if err := c.(NoteWriter).AddNote(context.Background(), sample(), ct); err != nil {
		t.Fatal(err)
	}
	r = s.find("POST /crm/v3/objects/notes")
	for _, want := range []string{`"associationTypeId":202`, `"id":"2"`, `"hs_note_body":"\u003cp\u003eSummary:`, `"hs_timestamp":"2027-01-05T09:00:00.000Z"`} {
		if !strings.Contains(r, want) {
			t.Errorf("note has no %s: %s", want, r)
		}
	}
}

func TestSalesforce(t *testing.T) {
	tokens := 0
	s := serve(t, func(w http.ResponseWriter, r *http.Request, body string) {
		switch {
		case r.URL.Path == "/services/oauth2/token":
			tokens++
			if !strings.Contains(body, "grant_type=client_credentials") {
				w.WriteHeader(400)
				return
			}
			io.WriteString(w, `{"access_token":"t`+string(rune('0'+tokens))+`","instance_url":"`+"http://"+r.Host+`"}`)
		case r.Header.Get("Authorization") == "Bearer t1":
			w.WriteHeader(401) // the first token expired
		case strings.HasPrefix(r.URL.Path, "/services/data/v62.0/search/"):
			io.WriteString(w, `{"searchRecords":[
				{"attributes":{"type":"Account"},"Id":"001","Name":"Acme"},
				{"attributes":{"type":"Contact"},"Id":"003","Name":"Ada Lovelace","Account":{"Name":"Acme"}}]}`)
		default:
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"00T","success":true}`)
		}
	})
	c, err := newSalesforce(SalesforceConfig{URL: s.URL, ClientID: "id", ClientSecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.Lookup(context.Background(), "+15551234567")
	if err != nil || ct == nil || ct.ID != "003" || ct.Kind != "Contact" || ct.Company != "Acme" || tokens != 2 {
		t.Fatalf("lookup %+v %v, %d tokens", ct, err, tokens)
	}
	if q := s.find("GET /services/data/v62.0/search/"); !strings.Contains(q, "FIND+%7B5551234567%7D+IN+PHONE+FIELDS") {
		t.Errorf("query %s", q)
	}
	if err := c.(CallLogger).LogCall(context.Background(), call, ct); err != nil {
		t.Fatal(err)
	}
	r := s.find("POST /services/data/v62.0/sobjects/Task/")
	for _, want := range []string{`"WhoId":"003"`, `"CallType":"Inbound"`, `"CallDurationInSeconds":65`, `"TaskSubtype":"Call"`} {
		if !strings.Contains(r, want) {
			t.Errorf("task has no %s: %s", want, r)
		}
	}
	if err := c.(NoteWriter).AddNote(context.Background(), sample(), &Contact{ID: "001", Kind: "Account"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	r = s.reqs[len(s.reqs)-1]
	s.mu.Unlock()
	for _, want := range []string{`"WhatId":"001"`, `"Subject":"Call notes: Inbound call from +15551234567"`, `Summary:\nAda wants to cancel.`} {
		if !strings.Contains(r, want) {
			t.Errorf("note task has no %s: %s", want, r)
		}
	}
}

func TestZoho(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request, body string) {
		switch {
		case r.URL.Path == "/oauth/v2/token":
			io.WriteString(w, `{"access_token":"zt","expires_in":3600}`)
		case r.Header.Get("Authorization") != "Zoho-oauthtoken zt":
			w.WriteHeader(401)
		case r.URL.Path == "/crm/v8/Contacts/search" && r.URL.Query().Get("phone") == "5551234567":
			io.WriteString(w, `{"data":[{"id":"77","Full_Name":"Ada Lovelace","Account_Name":{"name":"Acme","id":"5"}}]}`)
		case r.URL.Path == "/crm/v8/Contacts/search":
			w.WriteHeader(204)
		default:
			w.WriteHeader(201)
			io.WriteString(w, `{"data":[{"code":"SUCCESS","status":"success","message":"record added"}]}`)
		}
	})
	c, err := newZoho(ZohoConfig{ClientID: "id", ClientSecret: "s", RefreshToken: "r", Accounts: s.URL, URL: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.Lookup(context.Background(), "+15551234567")
	if err != nil || ct == nil || ct.Display() != "Ada Lovelace (Acme)" {
		t.Fatalf("lookup %+v %v", ct, err)
	}
	if ct, err := c.Lookup(context.Background(), "+15550000000"); err != nil || ct != nil {
		t.Fatalf("no match: %+v %v", ct, err)
	}
	if err := c.(CallLogger).LogCall(context.Background(), call, ct); err != nil {
		t.Fatal(err)
	}
	r := s.find("POST /crm/v8/Calls")
	for _, want := range []string{`"Call_Duration":"01:05"`, `"Call_Type":"Inbound"`, `"Who_Id":{"id":"77"}`, `"Call_Start_Time":"2027-01-05T09:00:00+00:00"`} {
		if !strings.Contains(r, want) {
			t.Errorf("call has no %s: %s", want, r)
		}
	}
	if err := c.(NoteWriter).AddNote(context.Background(), sample(), ct); err != nil {
		t.Fatal(err)
	}
	r = s.find("POST /crm/v8/Notes")
	for _, want := range []string{`"Parent_Id":{"id":"77","module":{"api_name":"Contacts"}}`, `"Note_Title":"Call notes: Inbound call from +15551234567"`} {
		if !strings.Contains(r, want) {
			t.Errorf("note has no %s: %s", want, r)
		}
	}
}

func TestMicrosoft(t *testing.T) {
	var s *fakeServer
	s = serve(t, func(w http.ResponseWriter, r *http.Request, body string) {
		switch {
		case r.URL.Path == "/tenant1/oauth2/v2.0/token":
			io.WriteString(w, `{"access_token":"mt","expires_in":3600}`)
		case r.URL.Query().Get("$skip") == "":
			json.NewEncoder(w).Encode(map[string]any{
				"value":           []any{map[string]any{"id": "a", "displayName": "Ada Lovelace", "companyName": "Acme", "businessPhones": []string{"+1 555-123-4567"}}},
				"@odata.nextLink": s.URL + r.URL.Path + "?$skip=1",
			})
		default:
			io.WriteString(w, `{"value":[{"id":"b","displayName":"Grace Hopper","mobilePhone":"555 987 6543"}]}`)
		}
	})
	c, err := newMicrosoft(MicrosoftConfig{Tenant: "tenant1", ClientID: "id", ClientSecret: "s", Mailboxes: []string{"reception@acme.com"}, Login: s.URL, Graph: s.URL}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for number, want := range map[string]string{"5551234567": "Ada Lovelace (Acme)", "+15559876543": "Grace Hopper"} {
		ct, err := c.Lookup(context.Background(), number)
		if err != nil || ct == nil || ct.Display() != want {
			t.Errorf("lookup %s: %+v %v", number, ct, err)
		}
	}
	if s.find("GET /v1.0/users/reception@acme.com/contacts") == "" {
		t.Errorf("requests %q", s.reqs)
	}
	if _, ok := c.(CallLogger); ok {
		t.Error("microsoft365 writes no calls")
	}
}

// fakeConn is a connector in memory.
type fakeConn struct {
	mu      sync.Mutex
	lookups int
	logged  []Call
	err     error
}

func (f *fakeConn) Name() string { return "fake" }
func (f *fakeConn) Lookup(_ context.Context, n string) (*Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if f.err != nil {
		return nil, f.err
	}
	if Key(n) == "5551234567" {
		return &Contact{ID: "1", Name: "Ada"}, nil
	}
	return nil, nil
}
func (f *fakeConn) LogCall(_ context.Context, c Call, ct *Contact) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logged = append(f.logged, c)
	return nil
}

func TestCRM(t *testing.T) {
	f := &fakeConn{}
	c := newCRM(Config{}, []Connector{f}, quiet)
	if n, ok := c.CallerName(context.Background(), "+15551234567"); !ok || n != "Ada" {
		t.Errorf("name %q %v", n, ok)
	}
	c.CallerName(context.Background(), "5551234567") // from the cache
	c.CallerName(context.Background(), "+15550000000")
	c.CallerName(context.Background(), "+15550000000") // "no contact" is in the cache too
	c.CallerName(context.Background(), "201")          // an extension: no lookup
	if f.lookups != 2 {
		t.Errorf("%d lookups", f.lookups)
	}
	c.RecordCall(module.CallRecord{ID: "in", Src: "+15551234567", Trunk: "pstn", Peer: "sip:201", Disposition: "answered", Started: started, Answered: started, Ended: started.Add(time.Minute)})
	c.RecordCall(module.CallRecord{ID: "out", Src: "201", Authenticated: true, Dst: "15559876543", Disposition: "no-answer"})
	c.RecordCall(module.CallRecord{ID: "local", Src: "201", Authenticated: true, Dst: "202", Peer: "sip:202"})
	c.Close()
	if len(f.logged) != 2 || !f.logged[0].Inbound || f.logged[0].User != "201" || f.logged[0].Talk != time.Minute ||
		f.logged[1].Inbound || f.logged[1].Number != "15559876543" || f.logged[1].User != "201" {
		t.Errorf("logged %+v", f.logged)
	}
}

// TestLookupError: an error is not in the cache, so that the next call
// tries again.
func TestLookupError(t *testing.T) {
	f := &fakeConn{err: &StatusError{Code: 503}}
	c := newCRM(Config{NoLog: true}, []Connector{f}, quiet)
	defer c.Close()
	c.CallerName(context.Background(), "+15551234567")
	f.err = nil
	if n, ok := c.CallerName(context.Background(), "+15551234567"); !ok || n != "Ada" {
		t.Errorf("name %q %v", n, ok)
	}
}

func TestKey(t *testing.T) {
	for in, want := range map[string]string{"+1 (555) 123-4567": "5551234567", "201": "201", "": "", "0044 20 7946 0958": "2079460958"} {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}
