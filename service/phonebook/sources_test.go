package phonebook

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// vcards are two vCards as Nextcloud sends them: a folded line, a
// group on TEL, N with no FN, CATEGORIES and a SIP address.
const vcards = "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Ada Love\r\n lace\r\nORG:Acme\\, Inc.;R&D\r\nitem1.TEL;TYPE=CELL:+1 (555) 123-4567\r\nTEL:sip:ada@example.com\r\nCATEGORIES:Suppliers,VIP\r\nEND:VCARD\r\n" +
	"BEGIN:VCARD\r\nVERSION:4.0\r\nN:Hopper;Grace;;;\r\nTEL;VALUE=uri:tel:+44-20-7946-0000\r\nEND:VCARD\r\n"

func TestVCards(t *testing.T) {
	got := contactsOf(parseVCards(vcards), "Friends")
	want := []module.Contact{
		{Name: "Ada Lovelace", Number: "+15551234567", Group: "Suppliers"},
		{Name: "Grace Hopper", Number: "+442079460000", Group: "Friends"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("contacts\n got %+v\nwant %+v", got, want)
	}
	for in, want := range map[string]string{"+1 (555) 123-4567": "+15551234567", "*72 201": "*72201", "12": "", "555-1234 ext. 5": "", "1+2": ""} {
		if got := CleanNumber(in); got != want {
			t.Errorf("CleanNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCardDAV(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if u, p, _ := r.BasicAuth(); r.Method != "REPORT" || r.Header.Get("Depth") != "1" || u != "pbx" || p != "secret" || !strings.Contains(string(body), "addressbook-query") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav">
<d:response><d:href>/a/1.vcf</d:href><d:propstat><d:prop><card:address-data>`+xmlEscape(vcards)+`</card:address-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`)
	}))
	defer srv.Close()
	src := SourceConfig{Type: "carddav", URL: srv.URL + "/a/", Username: "pbx", Password: "secret"}
	if err := src.validate(); err != nil {
		t.Fatal(err)
	}
	got, err := src.fetch(context.Background(), srv.Client())
	if err != nil || len(got) != 2 || got[0].Name != "Ada Lovelace" {
		t.Fatalf("carddav %+v %v", got, err)
	}
	src.Password = "bad"
	if _, err := src.fetch(context.Background(), srv.Client()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("a bad password: %v", err)
	}
}

// xmlEscape escapes a text for an XML element.
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func TestGoogle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			r.ParseForm()
			if r.PostForm.Get("refresh_token") != "rt" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"access_token":"at","expires_in":3600}`)
		case r.Header.Get("Authorization") != "Bearer at":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Query().Get("pageToken") == "":
			io.WriteString(w, `{"connections":[{"names":[{"displayName":"Ada Lovelace"}],"phoneNumbers":[{"value":"(555) 123-4567","canonicalForm":"+15551234567"},{"value":"555 000 1111"}]}],"nextPageToken":"p2"}`)
		default:
			io.WriteString(w, `{"connections":[{"organizations":[{"name":"Acme"}],"phoneNumbers":[{"value":"+44 20 7946 0000"}]},{"names":[{"displayName":"No phone"}]}]}`)
		}
	}))
	defer srv.Close()
	src := SourceConfig{Type: "google", ClientID: "c", ClientSecret: "s", RefreshToken: "rt", TokenURL: srv.URL + "/token", PeopleURL: srv.URL}
	if err := src.validate(); err != nil {
		t.Fatal(err)
	}
	got, err := src.fetch(context.Background(), srv.Client())
	want := []module.Contact{{Name: "Ada Lovelace", Number: "+15551234567"}, {Name: "Ada Lovelace", Number: "5550001111"}, {Name: "Acme", Number: "+442079460000"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("google %+v %v", got, err)
	}
}

func TestSyncerAndMerge(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<multistatus xmlns="DAV:"><response><propstat><prop><address-data xmlns="urn:ietf:params:xml:ns:carddav">`+xmlEscape(vcards)+`</address-data></prop></propstat></response></multistatus>`)
	}))
	defer srv.Close()
	cfg := &Config{Sources: []SourceConfig{{Type: "carddav", URL: srv.URL}}}
	if _, err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	var got []module.Contact
	s := NewSyncer(cfg, func(c []module.Contact) { got = c }, slog.New(slog.DiscardHandler))
	s.Sync(context.Background())
	if len(got) != 2 {
		t.Fatalf("first read: %+v", got)
	}
	fail.Store(true)
	s.Sync(context.Background())
	if len(got) != 2 {
		t.Fatalf("a failed read must keep the contacts: %+v", got)
	}
	// The file wins over a source with the same number.
	merged := Merge([]module.Contact{{Name: "Front desk", Number: "+15551234567"}}, got)
	b, err := New(merged)
	if err != nil {
		t.Fatal(err)
	}
	if name, _ := b.Name("+15551234567"); name != "Front desk" {
		t.Errorf("merge: %q", name)
	}
	// The last 10 digits find a number in another form.
	if name, _ := b.Name("00442079460000"); name != "Grace Hopper" {
		t.Errorf("the 00 form: %q", name)
	}
	if name, ok := b.Name("5559999999"); ok {
		t.Errorf("another number matched: %q", name)
	}
	if name, _ := b.Name("15551234567"); name != "Front desk" {
		t.Errorf("key match: %q", name)
	}
	if name, _ := b.Name("442079460000"); name != "Grace Hopper" {
		t.Errorf("plus match: %q", name)
	}
	if _, err := (&Config{Sources: []SourceConfig{{Type: "ldap"}}}).Validate(); err == nil {
		t.Error("an unknown source type has no error")
	}
}

func TestSyncerDuplicates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		two := "BEGIN:VCARD\nFN:A\nTEL:5551234567\nEND:VCARD\nBEGIN:VCARD\nFN:B\nTEL:5551234567\nEND:VCARD\n"
		io.WriteString(w, `<multistatus xmlns="DAV:"><response><propstat><prop><address-data xmlns="urn:ietf:params:xml:ns:carddav">`+two+`</address-data></prop></propstat></response></multistatus>`)
	}))
	defer srv.Close()
	cfg := &Config{Sources: []SourceConfig{{Type: "carddav", URL: srv.URL}, {Type: "carddav", URL: srv.URL}}}
	if _, err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	var got []module.Contact
	NewSyncer(cfg, func(c []module.Contact) { got = c }, slog.New(slog.DiscardHandler)).Sync(context.Background())
	if len(got) != 1 || got[0].Name != "A" {
		t.Errorf("duplicates: %+v", got)
	}
	if _, err := New(got); err != nil {
		t.Error(err)
	}
}
