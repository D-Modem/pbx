package crm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// connectorCase is a test of one connector against a fake CRM: a
// lookup of +1 555 123 4567, then a call log.
type connectorCase struct {
	name string
	// make makes the connector for the address of the fake CRM.
	make func(addr string) (Connector, error)
	// answer answers a request of the connector.
	answer func(w http.ResponseWriter, r *http.Request, body string)
	// wantID and wantName are the contact that the lookup must find.
	wantID, wantName string
	// wantLog is a part of the request that writes the call.
	wantLog []string
}

// run runs the case.
func (tc connectorCase) run(t *testing.T) {
	s := serve(t, tc.answer)
	c, err := tc.make(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.Lookup(context.Background(), "+1 555 123 4567")
	if err != nil || ct == nil || ct.ID != tc.wantID || ct.Display() != tc.wantName {
		t.Fatalf("lookup %+v %v; requests %q", ct, err, s.reqs)
	}
	if err := c.(CallLogger).LogCall(context.Background(), call, ct); err != nil {
		t.Fatalf("log: %v; requests %q", err, s.reqs)
	}
	last := s.reqs[len(s.reqs)-1]
	for _, w := range tc.wantLog {
		if !strings.Contains(last, w) {
			t.Errorf("the call log %q has no %q", last, w)
		}
	}
}

// tokenAnswer answers a request for an OAuth token; it returns false
// for another request.
func tokenAnswer(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasSuffix(r.URL.Path, "/token") || strings.HasSuffix(r.URL.Path, "/access_token") {
		io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
		return true
	}
	return false
}

func TestMoreConnectors(t *testing.T) {
	cases := []connectorCase{{
		name: "pipedrive",
		make: func(a string) (Connector, error) { return newPipedrive(PipedriveConfig{Token: "pd", URL: a}) },
		answer: func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.URL.Query().Get("api_token") != "pd" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/api/v1/persons/search" {
				io.WriteString(w, `{"data":{"items":[{"item":{"id":7,"name":"Other","phones":["999"]}},
					{"item":{"id":8,"name":"Ada Lovelace","phones":["+1 (555) 123-4567"],"organization":{"name":"Acme"}}}]}}`)
				return
			}
			io.WriteString(w, `{"success":true}`)
		},
		wantID: "8", wantName: "Ada Lovelace (Acme)",
		wantLog: []string{"POST /api/v1/callLogs?api_token=pd", `"outcome":"connected"`, `"person_id":8`, `"start_time":"2027-01-05 09:00:00"`, `"end_time":"2027-01-05 09:01:05"`, `"duration":"65"`},
	}, {
		name: "zoho_desk",
		make: func(a string) (Connector, error) {
			return newZohoDesk(ZohoDeskConfig{ClientID: "i", ClientSecret: "s", RefreshToken: "r", OrgID: "42", DepartmentID: "9", Accounts: a, URL: a})
		},
		answer: func(w http.ResponseWriter, r *http.Request, _ string) {
			if tokenAnswer(w, r) {
				return
			}
			if r.Header.Get("Authorization") != "Zoho-oauthtoken tok" || r.Header.Get("orgId") != "42" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/api/v1/search" {
				io.WriteString(w, `{"data":[{"id":"5","firstName":"Ada","lastName":"Lovelace","mobile":"555.123.4567","account":{"accountName":"Acme"}}]}`)
				return
			}
			io.WriteString(w, `{"id":"c"}`)
		},
		wantID: "5", wantName: "Ada Lovelace (Acme)",
		wantLog: []string{"POST /api/v1/calls", `"contactId":"5"`, `"departmentId":"9"`, `"direction":"inbound"`, `"duration":"65"`},
	}, {
		name: "dynamics365",
		make: func(a string) (Connector, error) {
			return newDynamics(DynamicsConfig{Tenant: "t", ClientID: "i", ClientSecret: "s", URL: a, Login: a})
		},
		answer: func(w http.ResponseWriter, r *http.Request, body string) {
			if tokenAnswer(w, r) {
				if !strings.Contains(body, "scope=http") || !strings.Contains(body, "%2F.default") {
					t.Errorf("token form %q", body)
				}
				return
			}
			if r.URL.Path == "/api/data/v9.2/contacts" {
				if !strings.Contains(r.URL.Query().Get("$filter"), "contains(mobilephone,'4567')") {
					t.Errorf("filter %q", r.URL.Query().Get("$filter"))
				}
				io.WriteString(w, `{"value":[{"contactid":"aa-bb","fullname":"Ada Lovelace","telephone1":"555-123-4567","parentcustomerid_account":{"name":"Acme"}}]}`)
				return
			}
			w.WriteHeader(204)
		},
		wantID: "aa-bb", wantName: "Ada Lovelace (Acme)",
		wantLog: []string{"POST /api/data/v9.2/phonecalls", `"regardingobjectid_contact@odata.bind":"/contacts(aa-bb)"`, `"directioncode":false`, `"actualdurationminutes":2`},
	}, {
		name: "odoo",
		make: func(a string) (Connector, error) {
			return newOdoo(OdooConfig{URL: a, Database: "db", Login: "pbx@acme.com", APIKey: "k"})
		},
		answer: func(w http.ResponseWriter, r *http.Request, body string) {
			switch {
			case strings.Contains(body, `"authenticate"`):
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":6}`)
			case strings.Contains(body, `"search_read"`):
				if !strings.Contains(body, `["|",["phone","ilike","4567"],["mobile","ilike","4567"]]`) {
					t.Errorf("domain %q", body)
				}
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":[{"id":3,"name":"Ada Lovelace","parent_id":[1,"Acme"],"phone":false,"mobile":"+15551234567"}]}`)
			default:
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":99}`)
			}
		},
		wantID: "3", wantName: "Ada Lovelace (Acme)",
		wantLog: []string{`"message_post"`, `[3]`, `"subtype_xmlid":"mail.mt_note"`, `Inbound call from +15551234567`},
	}, {
		name: "suitecrm",
		make: func(a string) (Connector, error) {
			return newSuiteCRM(SuiteCRMConfig{URL: a, ClientID: "i", ClientSecret: "s"})
		},
		answer: func(w http.ResponseWriter, r *http.Request, _ string) {
			if tokenAnswer(w, r) {
				return
			}
			if r.URL.Path == "/Api/V8/module/Contacts" {
				if r.URL.Query().Get("filter[phone_work][like]") != "" { // no match on the work phone
					io.WriteString(w, `{"data":[]}`)
					return
				}
				io.WriteString(w, `{"data":[{"id":"u1","attributes":{"first_name":"Ada","last_name":"Lovelace","account_name":"Acme","phone_mobile":"555 123 4567"}}]}`)
				return
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"data":{"id":"x"}}`)
		},
		wantID: "u1", wantName: "Ada Lovelace (Acme)",
		wantLog: []string{"POST /Api/V8/module", `"type":"Calls"`, `"parent_id":"u1"`, `"duration_minutes":2`, `"status":"Held"`},
	}, {
		name: "vtiger",
		make: func(a string) (Connector, error) {
			return newVtiger(VtigerConfig{URL: a, Username: "pbx", AccessKey: "key"})
		},
		answer: func(w http.ResponseWriter, r *http.Request, _ string) {
			if u, p, ok := r.BasicAuth(); !ok || u != "pbx" || p != "key" {
				w.WriteHeader(401)
				return
			}
			switch r.URL.Path {
			case "/restapi/v1/vtiger/default/query":
				if !strings.Contains(r.URL.Query().Get("query"), "mobile LIKE '%4567'") {
					t.Errorf("query %q", r.URL.Query().Get("query"))
				}
				io.WriteString(w, `{"success":true,"result":[{"id":"12x4","firstname":"Ada","lastname":"Lovelace","mobile":"5551234567"}]}`)
			case "/restapi/v1/vtiger/default/me":
				io.WriteString(w, `{"success":true,"result":{"id":"19x1"}}`)
			default:
				io.WriteString(w, `{"success":true,"result":{"id":"18x5"}}`)
			}
		},
		wantID: "12x4", wantName: "Ada Lovelace",
		wantLog: []string{"POST /restapi/v1/vtiger/default/create", "elementType=Events", "assigned_user_id%22%3A%2219x1", "contact_id%22%3A%2212x4"},
	}}
	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

func TestMoreConfigs(t *testing.T) {
	for name, err := range map[string]error{
		"pipedrive":   second(newPipedrive(PipedriveConfig{})),
		"zoho_desk":   second(newZohoDesk(ZohoDeskConfig{ClientID: "i", ClientSecret: "s", RefreshToken: "r"})),
		"dynamics365": second(newDynamics(DynamicsConfig{Tenant: "t", ClientID: "i", ClientSecret: "s"})),
		"odoo":        second(newOdoo(OdooConfig{URL: "https://o", Database: "d", Login: "l"})),
		"suitecrm":    second(newSuiteCRM(SuiteCRMConfig{URL: "ftp://x", ClientID: "i", ClientSecret: "s"})),
		"vtiger":      second(newVtiger(VtigerConfig{URL: "https://v", Username: "u"})),
	} {
		if err == nil {
			t.Errorf("%s: a bad configuration has no error", name)
		}
	}
}

// second returns the error of a constructor.
func second(_ Connector, err error) error { return err }

func TestPhoneHelpers(t *testing.T) {
	if tail("+1 (555) 123-4567", 4) != "4567" || tail("12", 4) != "12" {
		t.Error("tail")
	}
	if !samePhone("+15551234567", "", "x", "555.123.4567") || samePhone("+15551234567", "5551234568") {
		t.Error("samePhone")
	}
}

// linkConn is a connector with one contact and a contact page.
type linkConn struct{}

func (linkConn) Name() string { return "fake" }

// Lookup finds Ada for 5551234567.
func (linkConn) Lookup(_ context.Context, number string) (*Contact, error) {
	if Key(number) == "5551234567" {
		return &Contact{ID: "7", Name: "Ada Lovelace", Company: "Acme"}, nil
	}
	return nil, nil
}

// ContactURL returns the page of a contact.
func (linkConn) ContactURL(c *Contact) string { return "https://crm.example/c/" + c.ID }

func TestScreenPop(t *testing.T) {
	c := newCRM(Config{}, []Connector{linkConn{}}, quiet)
	defer c.Close()
	if name, link := c.ScreenPop(context.Background(), "+15551234567"); name != "Ada Lovelace (Acme)" || link != "https://crm.example/c/7" {
		t.Errorf("contact page: %q %q", name, link)
	}
	if name, link := c.ScreenPop(context.Background(), "+15559999999"); name != "" || link != "" {
		t.Errorf("no contact: %q %q", name, link)
	}
	tpl := newCRM(Config{ScreenPop: "https://desk.example/find?q={number}&id={id}&n={name}"}, []Connector{linkConn{}}, quiet)
	defer tpl.Close()
	if _, link := tpl.ScreenPop(context.Background(), "+15551234567"); link != "https://desk.example/find?q=%2B15551234567&id=7&n=Ada+Lovelace" {
		t.Errorf("template: %q", link)
	}
	if _, err := New(Config{ScreenPop: "https://x/{number}"}, quiet); err != nil {
		t.Errorf("screen_pop with no connector: %v", err)
	}
	// The contact pages of the connectors.
	for _, tc := range []struct {
		conn Connector
		c    Contact
		want string
	}{
		{&hubSpot{cfg: HubSpotConfig{Portal: "123"}}, Contact{ID: "9"}, "https://app.hubspot.com/contacts/123/record/0-1/9"},
		{&salesforce{cfg: SalesforceConfig{URL: "https://acme.my.salesforce.com"}}, Contact{ID: "003x", Kind: "Contact"}, "https://acme.my.salesforce.com/lightning/r/Contact/003x/view"},
		{&zoho{cfg: ZohoConfig{URL: "https://www.zohoapis.eu"}}, Contact{ID: "5"}, "https://crm.zoho.eu/crm/tab/Contacts/5"},
		{&pipedrive{cfg: PipedriveConfig{Company: "acme"}}, Contact{ID: "8"}, "https://acme.pipedrive.com/person/8"},
		{&dynamics{cfg: DynamicsConfig{URL: "https://acme.crm.dynamics.com"}}, Contact{ID: "aa-bb"}, "https://acme.crm.dynamics.com/main.aspx?pagetype=entityrecord&etn=contact&id=aa-bb"},
		{&odoo{cfg: OdooConfig{URL: "https://acme.odoo.com"}}, Contact{ID: "3"}, "https://acme.odoo.com/web#model=res.partner&view_type=form&id=3"},
		{&suiteCRM{cfg: SuiteCRMConfig{URL: "https://crm.acme.com/legacy"}}, Contact{ID: "u1"}, "https://crm.acme.com/#/contacts/record/u1"},
		{&suiteCRM{cfg: SuiteCRMConfig{URL: "https://crm.acme.com"}}, Contact{ID: "u1"}, "https://crm.acme.com/index.php?module=Contacts&action=DetailView&record=u1"},
		{&vtiger{cfg: VtigerConfig{URL: "https://v.acme.com"}}, Contact{ID: "12x4"}, "https://v.acme.com/index.php?module=Contacts&view=Detail&record=4"},
	} {
		if got := tc.conn.(Linker).ContactURL(&tc.c); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.conn.Name(), got, tc.want)
		}
	}
}
