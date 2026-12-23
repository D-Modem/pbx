package ldapdir

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-ldap/ldap/v3"
)

// fakeConn is a directory of three users and an admin group, with two
// pages of results.
type fakeConn struct {
	bound    string // the DN of the last bind
	searches int
}

// The entries of the fake directory.
var (
	ann = ldap.NewEntry("uid=ann,ou=people,dc=example,dc=com", map[string][]string{
		"uid": {"ann"}, "telephoneNumber": {"+1 555 123 4201"}, "displayName": {"Ann Lee"}, "mail": {"ann@example.com"}, "pbxSecret": {"s1"}})
	bob = ldap.NewEntry("uid=bob,ou=people,dc=example,dc=com", map[string][]string{
		"uid": {"bob"}, "telephoneNumber": {"4202"}, "cn": {"Bob Roe"}})
	cid = ldap.NewEntry("uid=cid,ou=people,dc=example,dc=com", map[string][]string{"uid": {"cid"}, "cn": {"Cid"}})
	pws = map[string]string{"cn=svc,dc=example,dc=com": "svcpw", ann.DN: "annpw", bob.DN: "bobpw"}
)

const group = "cn=pbx-admins,ou=groups,dc=example,dc=com"

func (f *fakeConn) Bind(user, pw string) error {
	if pws[user] != pw {
		return ldap.NewError(ldap.LDAPResultInvalidCredentials, errors.New("invalid credentials"))
	}
	f.bound = user
	return nil
}

func (f *fakeConn) Close() error { return nil }

func (f *fakeConn) Search(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
	f.searches++
	if f.bound != "cn=svc,dc=example,dc=com" {
		return nil, errors.New("search as " + f.bound)
	}
	if r.BaseDN == group {
		// Only ann is a member.
		if strings.Contains(r.Filter, "(member="+ldap.EscapeFilter(ann.DN)+")") {
			return &ldap.SearchResult{Entries: []*ldap.Entry{ldap.NewEntry(group, nil)}}, nil
		}
		return &ldap.SearchResult{}, nil
	}
	if i := strings.Index(r.Filter, "(uid="); i >= 0 {
		login := strings.TrimSuffix(r.Filter[i+5:], "))")
		for _, e := range []*ldap.Entry{ann, bob, cid} {
			if e.GetAttributeValue("uid") == login {
				return &ldap.SearchResult{Entries: []*ldap.Entry{e}}, nil
			}
		}
		return &ldap.SearchResult{}, nil
	}
	// Two pages: ann and bob, then cid.
	pc, _ := ldap.FindControl(r.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging)
	if pc == nil || len(pc.Cookie) == 0 {
		return &ldap.SearchResult{Entries: []*ldap.Entry{ann, bob},
			Controls: []ldap.Control{&ldap.ControlPaging{PagingSize: 500, Cookie: []byte("next")}}}, nil
	}
	return &ldap.SearchResult{Entries: []*ldap.Entry{cid}, Controls: []ldap.Control{&ldap.ControlPaging{}}}, nil
}

// newFake returns a directory on the fake connection.
func newFake(t *testing.T, cfg Config) *Directory {
	t.Helper()
	cfg.URL, cfg.BaseDN = "ldap://ldap.example.com", "ou=people,dc=example,dc=com"
	cfg.BindDN, cfg.BindPassword = "cn=svc,dc=example,dc=com", "svcpw"
	d, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.dial = func(context.Context) (conn, error) { return &fakeConn{}, nil }
	return d
}

// TestUsers checks the two pages, the extension digits, the name
// fallback to cn and the SIP secret attribute.
func TestUsers(t *testing.T) {
	d := newFake(t, Config{ExtensionDigits: 4, SIPSecretAttribute: "pbxSecret"})
	us, err := d.Users(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(us) != 3 {
		t.Fatalf("%d users", len(us))
	}
	if u := us[0]; u.Number != "4201" || u.Name != "Ann Lee" || u.Email != "ann@example.com" || u.SIPSecret != "s1" || u.Login != "ann" {
		t.Errorf("ann: %+v", u)
	}
	if u := us[1]; u.Number != "4202" || u.Name != "Bob Roe" {
		t.Errorf("bob: %+v", u)
	}
	if us[2].Number != "" {
		t.Errorf("cid has a number: %+v", us[2])
	}
}

// TestLogin checks the admin group, a wrong password, an empty
// password and an unknown user.
func TestLogin(t *testing.T) {
	d := newFake(t, Config{AdminGroup: group})
	ctx := context.Background()
	if u, err := d.Login(ctx, "ann", "annpw"); err != nil || u.Login != "ann" {
		t.Fatalf("ann: %v %+v", err, u)
	}
	for _, c := range []struct{ user, pw string }{{"ann", "bad"}, {"ann", ""}, {"bob", "bobpw"}, {"zed", "x"}, {"ann)(uid=*", "x"}} {
		if _, err := d.Login(ctx, c.user, c.pw); !errors.Is(err, ErrDenied) {
			t.Errorf("%q %q: %v, want ErrDenied", c.user, c.pw, err)
		}
	}
	if _, err := newFake(t, Config{}).Login(ctx, "ann", "annpw"); !errors.Is(err, ErrDenied) {
		t.Errorf("no admin group: %v", err)
	}
}

// TestConfig checks the errors of New.
func TestConfig(t *testing.T) {
	for _, c := range []Config{
		{URL: "http://x", BaseDN: "dc=x"},
		{URL: "ldap://x"},
		{URL: "ldap://x", BaseDN: "dc=x", BindDN: "cn=a"},
		{URL: "ldap://x", BaseDN: "dc=x", ExtensionDigits: -1},
		{URL: "ldaps://x", BaseDN: "dc=x", CA: "/nonexistent.pem"},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("%+v: no error", c)
		}
	}
}

// TestExtension checks the digits of numbers.
func TestExtension(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"+1 (555) 123-4567 x201", 0, "15551234567201"}, {"+1 555 123 4567", 4, "4567"}, {"201", 4, "201"}, {"", 3, ""}, {"٣٤", 0, ""}} {
		if got := Extension(c.in, c.n); got != c.want {
			t.Errorf("%q %d: %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
