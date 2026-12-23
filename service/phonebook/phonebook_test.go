package phonebook

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// testBook is a phonebook for the tests.
func testBook(t testing.TB) *Book {
	t.Helper()
	b, err := New([]module.Contact{
		{Name: "Ada Lovelace", Number: "201"},
		{Name: "Jasper Kay", Number: "202", Group: "Sales"},
		{Name: "Zoë Müller-Lüdenscheidt", Number: "203"},
		{Name: "Front Desk", Number: "200"},
		{Name: "Supplier & Co <Main>", Number: "+15551234567"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// names returns the names of contacts.
func names(cs []module.Contact) string {
	var n []string
	for _, c := range cs {
		n = append(n, c.Name)
	}
	return strings.Join(n, "|")
}

// TestBook checks the order, the names of numbers, and dial by name.
func TestBook(t *testing.T) {
	b := testBook(t)
	if got := names(b.Contacts()); got != "Ada Lovelace|Front Desk|Jasper Kay|Supplier & Co <Main>|Zoë Müller-Lüdenscheidt" {
		t.Errorf("order: %s", got)
	}
	if n, ok := b.Name("202"); !ok || n != "Jasper Kay" {
		t.Errorf("name of 202: %q %v", n, ok)
	}
	if n, ok := b.Name("15551234567"); !ok || n != "Supplier & Co <Main>" {
		t.Errorf("name with no +: %q", n)
	}
	if _, ok := b.Name("999"); ok {
		t.Error("a name for an unknown number")
	}
	for _, tc := range []struct {
		keys string
		last bool
		want string
	}{
		{"232", false, "Ada Lovelace"},            // ADA
		{"568", false, "Ada Lovelace"},            // LOV
		{"527", false, "Jasper Kay"},              // JAS
		{"529", false, "Jasper Kay"},              // KAY
		{"529", true, "Jasper Kay"},               // KAY, the last name
		{"527", true, ""},                         // JAS is not the last name
		{"963", false, "Zoë Müller-Lüdenscheidt"}, // ZOE: ë is e
		{"583", true, "Zoë Müller-Lüdenscheidt"},  // LÜD after the hyphen
		{"3", false, "Front Desk"},                // D: Desk, F: Front
		{"", false, ""},                           // no keys
		{"7", false, "Supplier & Co <Main>"},      // S
		{"26", false, "Supplier & Co <Main>"},     // CO
		{"6246", false, "Supplier & Co <Main>"},   // MAIN
	} {
		if got := names(b.Match(tc.keys, tc.last)); got != tc.want {
			t.Errorf("Match(%q, %v) = %q, want %q", tc.keys, tc.last, got, tc.want)
		}
	}
	var nilBook *Book
	if nilBook.Contacts() != nil || nilBook.Match("2", false) != nil {
		t.Error("a nil book has contacts")
	}
}

// TestNewErrors checks the contacts that New refuses.
func TestNewErrors(t *testing.T) {
	for _, cs := range [][]module.Contact{
		{{Name: "", Number: "201"}},
		{{Name: "Ada", Number: " "}},
		{{Name: "Ada", Number: "201"}, {Name: "Bob", Number: "201"}},
		{{Name: "Ada", Number: "2<01"}},
	} {
		if _, err := New(cs); err == nil {
			t.Errorf("New(%v): no error", cs)
		}
	}
}

// TestFormats checks that each XML format parses and has the contacts,
// and the escapes of vCard and CSV.
func TestFormats(t *testing.T) {
	b := testBook(t)
	for _, name := range FormatNames() {
		var buf bytes.Buffer
		if err := Formats[name].Write(&buf, b.Contacts(), "Acme"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := buf.String()
		if strings.Contains(Formats[name].ContentType, "xml") {
			var v struct{ XMLName xml.Name }
			if err := xml.Unmarshal(buf.Bytes(), &v); err != nil {
				t.Errorf("%s: %v\n%s", name, err, out)
			}
			if strings.Contains(out, "<Main>") {
				t.Errorf("%s: no escape of <", name)
			}
		}
		if !strings.Contains(out, "+15551234567") || !strings.Contains(out, "Lovelace") {
			t.Errorf("%s: contacts missing:\n%s", name, out)
		}
	}
	check := func(format string, want ...string) {
		t.Helper()
		var buf bytes.Buffer
		Formats[format].Write(&buf, b.Contacts(), "Acme")
		for _, w := range want {
			if !strings.Contains(buf.String(), w) {
				t.Errorf("%s: no %q in\n%s", format, w, buf.String())
			}
		}
	}
	check("grandstream", "<AddressBook>", "<FirstName>Ada</FirstName>", "<LastName>Lovelace</LastName>",
		`<Phone type="Work">`, "<phonenumber>201</phonenumber>", "<accountindex>0</accountindex>")
	check("yealink", "<YealinkIPPhoneDirectory>", "<DirectoryEntry>", "<Name>Ada Lovelace</Name>", "<Telephone>201</Telephone>")
	check("cisco", "<CiscoIPPhoneDirectory>", "<Title>Acme</Title>")
	check("polycom", "<directory>", "<item_list>", "<ln>Lovelace</ln>", "<fn>Ada</fn>", "<ct>201</ct>")
	check("vcard", "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:Ada Lovelace\r\nN:Lovelace;Ada;;;\r\n", "CATEGORIES:Sales")

	// CSV: a name that is a formula stays text.
	var buf bytes.Buffer
	Formats["csv"].Write(&buf, []module.Contact{{Name: "=HYPERLINK(1)", Number: "1"}}, "")
	if !strings.Contains(buf.String(), "'=HYPERLINK") {
		t.Errorf("csv formula: %s", buf.String())
	}
	buf.Reset()
	Formats["vcard"].Write(&buf, []module.Contact{{Name: "A;B,C\nD", Number: "1"}}, "")
	if !strings.Contains(buf.String(), `FN:A\;B\,C\nD`) {
		t.Errorf("vcard escape: %s", buf.String())
	}
}

// TestHandler checks the URLs, the content type and the allowed
// networks.
func TestHandler(t *testing.T) {
	b := testBook(t)
	c := &Config{}
	allow, err := c.Validate()
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(func() *Book { return b }, allow, "")
	get := func(method, url, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		method, url, remote string
		code                int
	}{
		{"GET", "/phonebook/yealink.xml", "192.168.1.20:5060", 200},
		{"GET", "/phonebook/grandstream", "10.1.2.3:1", 200},
		{"HEAD", "/phonebook/vcard.vcf", "[::ffff:172.16.0.9]:1", 200},
		{"GET", "/phonebook/yealink.xml", "203.0.113.5:1", 403},
		{"GET", "/phonebook/nokia.xml", "127.0.0.1:1", 404},
		{"GET", "/other/yealink.xml", "127.0.0.1:1", 404},
		{"POST", "/phonebook/yealink.xml", "127.0.0.1:1", 405},
	} {
		if w := get(tc.method, tc.url, tc.remote); w.Code != tc.code {
			t.Errorf("%s %s from %s: %d, want %d", tc.method, tc.url, tc.remote, w.Code, tc.code)
		}
	}
	w := get("GET", "/phonebook/yealink.xml", "127.0.0.1:1")
	if ct := w.Header().Get("Content-Type"); ct != "application/xml" || !strings.Contains(w.Body.String(), "<Title>Phonebook</Title>") {
		t.Errorf("yealink: %s\n%s", ct, w.Body.String())
	}
	if _, err := (&Config{Allow: []string{"bad"}}).Validate(); err == nil {
		t.Error("a bad network passed")
	}
	if _, err := (&Config{Listen: "8089"}).Validate(); err == nil {
		t.Error("a bad listen address passed")
	}
}

// BenchmarkMatch measures dial by name with 3 keys in a phonebook of
// 10000 contacts.
func BenchmarkMatch(b *testing.B) {
	cs := make([]module.Contact, 10000)
	first := []string{"Ada", "Bob", "Carol", "Dave", "Eve", "Frank", "Grace", "Heidi"}
	last := []string{"Smith", "Jones", "Kay", "Lovelace", "Hopper", "Turing", "Knuth", "Ritchie"}
	for i := range cs {
		cs[i] = module.Contact{Name: fmt.Sprintf("%s %s%d", first[i%8], last[i/8%8], i), Number: fmt.Sprint(1000 + i)}
	}
	book, err := New(cs)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		book.Match("568", true)
	}
}
