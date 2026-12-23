package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/service/ldapdir"
)

// fakeSetup is a SetupDeps that records the result.
type fakeSetup struct {
	spans    []Span
	firmware int
	result   *SetupResult
	fail     error
}

func (f *fakeSetup) Spans(context.Context) ([]Span, error) { return f.spans, nil }
func (f *fakeSetup) FetchFirmware(context.Context) (string, error) {
	f.firmware++
	return "Downloading dahdi-fw-oct6114-064.bin ... done", nil
}
func (f *fakeSetup) TestDatabase(_ context.Context, db, dsn string) error {
	if dsn == "bad" {
		return errors.New("connection refused")
	}
	return nil
}
func (f *fakeSetup) TestDirectory(context.Context, ldapdir.Config) (string, error) {
	return "The directory has 12 users.", nil
}
func (f *fakeSetup) Finish(_ context.Context, r SetupResult) error {
	if f.fail != nil {
		err := f.fail
		f.fail = nil
		return err
	}
	f.result = &r
	return nil
}

// wizardClient is a browser for the wizard: it keeps the cookie and
// sends the CSRF token of the last page.
type wizardClient struct {
	t    *testing.T
	c    *http.Client
	base string
	body string
}

// csrfField finds the CSRF token in a page.
var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// post sends a form to a path and keeps the page of the answer.
func (w *wizardClient) post(path string, form url.Values) string {
	if m := csrfField.FindStringSubmatch(w.body); m != nil {
		form.Set("csrf", m[1])
	}
	res, err := w.c.PostForm(w.base+path, form)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	w.body = string(b)
	return w.body
}

// TestSetupWizard goes through all the steps, with the errors and the
// test buttons, and checks the result.
func TestSetupWizard(t *testing.T) {
	deps := &fakeSetup{spans: []Span{
		{Number: 1, Description: "Wildcard TE121", Type: "digital-T1", Alarms: "OK", BaseChan: 1, Channels: 24},
		{Number: 2, Description: "Wildcard TDM400P", Type: "analog", BaseChan: 25, Channels: 4, Ports: []string{"1,FXS"}},
	}}
	s, err := NewSetup(false, "ABCD-EF23", deps, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	w := &wizardClient{t: t, c: &http.Client{Jar: jar}, base: srv.URL}

	// No code: the code page, for all paths.
	res, err := w.c.Get(srv.URL + "/setup/finish")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), "Setup code") {
		t.Fatal("no code page")
	}
	if p := w.post("/setup/code", url.Values{"code": {"WRONG"}}); !strings.Contains(p, "not correct") {
		t.Fatal("a wrong code is accepted")
	}
	if p := w.post("/setup/code", url.Values{"code": {"abcd ef23"}}); !strings.Contains(p, "super administrator") {
		t.Fatalf("the code does not open the wizard:\n%s", p)
	}
	// A step after the reached step goes back to the reached step.
	if p := w.post("/setup/finish", url.Values{}); !strings.Contains(p, "super administrator") {
		t.Fatal("the wizard skips a step")
	}
	// Step 1.
	if p := w.post("/setup/admin", url.Values{"user": {"root"}, "password": {"short"}, "password2": {"short"}}); !strings.Contains(p, "10 characters") {
		t.Fatal("a short password is accepted")
	}
	p := w.post("/setup/admin", url.Values{"user": {"sydney"}, "password": {"correct horse"}, "password2": {"correct horse"}})
	if !strings.Contains(p, "Wildcard TE121") || !strings.Contains(p, "Analog ports") {
		t.Fatalf("no cards:\n%s", p)
	}
	// Step 2: download the firmware, then use span 1 on the network side.
	if p := w.post("/setup/hardware", url.Values{"action": {"firmware"}}); !strings.Contains(p, "dahdi-fw-oct6114") || deps.firmware != 1 {
		t.Fatal("no firmware output")
	}
	p = w.post("/setup/hardware", url.Values{"echo": {"mg2"}, "isdn1": {"on"}, "side1": {"network"}})
	if !strings.Contains(p, "Data source name") {
		t.Fatalf("no data step:\n%s", p)
	}
	// Step 3: the test buttons, then a directory.
	if p := w.post("/setup/data", url.Values{"database": {"postgres"}, "dsn": {"bad"}, "action": {"test-db"}}); !strings.Contains(p, "connection refused") {
		t.Fatal("no database error")
	}
	ldap := url.Values{"database": {"sqlite"}, "dsn": {"/tmp/x.db"}, "ldap": {"on"}, "url": {"ldap://dc1"},
		"base_dn": {"dc=example,dc=com"}, "login_attribute": {"uid"}}
	ldap.Set("action", "test-ldap")
	if p := w.post("/setup/data", ldap); !strings.Contains(p, "12 users") {
		t.Fatalf("no directory result:\n%s", p)
	}
	ldap.Set("action", "next")
	if p := w.post("/setup/data", ldap); !strings.Contains(p, "SIP password") {
		t.Fatalf("no user step:\n%s", p)
	}
	// Back to step 3 and forward again keeps the values.
	if p := w.post("/setup/user", url.Values{"action": {"back"}}); !strings.Contains(p, `value="ldap://dc1"`) {
		t.Fatal("back loses the values")
	}
	w.post("/setup/data", ldap)
	// Step 4.
	if p := w.post("/setup/user", url.Values{"add": {"on"}, "number": {"1"}, "secret": {"0123456789"}}); !strings.Contains(p, "2 to 10 digits") {
		t.Fatal("a bad extension is accepted")
	}
	p = w.post("/setup/user", url.Values{"add": {"on"}, "number": {"200"}, "name": {"Ann"}, "secret": {"0123456789ab"}})
	if !strings.Contains(p, "Finish") || !strings.Contains(p, "ldap://dc1") {
		t.Fatalf("no summary:\n%s", p)
	}
	// Step 5: a failure keeps the wizard; the second try finishes.
	deps.fail = errors.New("disk full")
	if p := w.post("/setup/finish", url.Values{}); !strings.Contains(p, "disk full") {
		t.Fatal("no finish error")
	}
	if p := w.post("/setup/finish", url.Values{}); !strings.Contains(p, "setup is complete") {
		t.Fatalf("not complete:\n%s", p)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Done is not closed")
	}
	r := deps.result
	if r == nil || r.AdminUser != "sydney" || r.EchoCanceller != "mg2" || r.Database != "sqlite" ||
		r.LDAP == nil || r.LDAP.URL != "ldap://dc1" || r.User == nil || r.User.Number != "200" || r.User.SIPUser != "200" {
		t.Fatalf("result %+v", r)
	}
	if len(r.ISDN) != 1 || r.ISDN[0] != (SetupSpan{Span: 1, Name: "span1", Type: "pri", Side: "network", Law: "ulaw", Channel: 1}) {
		t.Fatalf("ISDN %+v", r.ISDN)
	}
}

// TestSetupCSRF checks that a post with no CSRF token fails.
func TestSetupCSRF(t *testing.T) {
	s, _ := NewSetup(false, "ABCD-EF23", &fakeSetup{}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	res, err := c.PostForm(srv.URL+"/setup/code", url.Values{"code": {"ABCD-EF23"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res, err = c.PostForm(srv.URL+"/setup/admin", url.Values{"user": {"x"}, "password": {"0123456789"}, "password2": {"0123456789"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
}

// TestSetupCode checks the format of the setup code.
func TestSetupCode(t *testing.T) {
	re := regexp.MustCompile(`^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`)
	seen := map[string]bool{}
	for range 100 {
		c := NewSetupCode()
		if !re.MatchString(c) {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 99 {
		t.Fatal("the codes repeat")
	}
}
