// Package ldapdir reads the users of D-PBX from an LDAP directory, for
// example Active Directory or OpenLDAP. Each user with a phone number
// becomes an extension: its name goes to the phonebook, its email to its
// voicemail box, and a SIP password from the directory, if it has one,
// to its device. The members of an admin group can log in to the web
// GUI and the console with their directory password.
package ldapdir

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/go-ldap/ldap/v3"
)

// Config is the "ldap" object of the configuration file.
type Config struct {
	// URL is the server: ldap://host, ldaps://host or ldap://host:port.
	URL string `json:"url"`
	// StartTLS starts TLS on an ldap:// connection.
	StartTLS bool `json:"starttls"`
	// CA is a PEM file of the certificate authority of the server.
	// Empty: the CAs of the system.
	CA string `json:"ca"`
	// BindDN and BindPassword are the service account that reads the
	// users. Empty: an anonymous search.
	BindDN       string `json:"bind_dn"`
	BindPassword string `json:"bind_password"`
	// BaseDN is where the search for users starts.
	BaseDN string `json:"base_dn"`
	// Filter selects the users; default "(objectClass=person)". For
	// Active Directory, add
	// "(!(userAccountControl:1.2.840.113556.1.4.803:=2))" to leave out
	// the disabled accounts.
	Filter string `json:"filter"`
	// LoginAttribute is the log-in name; default "uid". Active
	// Directory: "sAMAccountName".
	LoginAttribute string `json:"login_attribute"`
	// NumberAttribute holds the phone number; default
	// "telephoneNumber". Active Directory often uses "ipPhone".
	NumberAttribute string `json:"number_attribute"`
	// ExtensionDigits takes the last digits of the number as the
	// extension, for example 4 makes "+1 555 123 4567" extension
	// "4567". 0: all the digits.
	ExtensionDigits int `json:"extension_digits"`
	// NameAttribute is the name; default "displayName", else "cn".
	NameAttribute string `json:"name_attribute"`
	// EmailAttribute is the email address; default "mail".
	EmailAttribute string `json:"email_attribute"`
	// SIPSecretAttribute holds the SIP password of the device of the
	// user. Empty: the SIP password comes from the file or the store.
	SIPSecretAttribute string `json:"sip_secret_attribute"`
	// AdminGroup is the DN of the group whose members can log in to the
	// web GUI and the console. Empty: no directory user can.
	AdminGroup string `json:"admin_group"`
	// Voicemail gives each user with an email address a voicemail box
	// that sends its messages, and its faxes, to that address.
	Voicemail bool `json:"voicemail"`
	// Refresh is the time in minutes between two reads of the users;
	// default 15.
	Refresh int `json:"refresh"`
	// Timeout is the time limit of one request in seconds; default 10.
	Timeout int `json:"timeout"`
}

// User is one user of the directory.
type User struct {
	DN        string
	Login     string
	Number    string // the extension; empty if the user has no number
	Name      string
	Email     string
	SIPSecret string
}

// ErrDenied tells that a log-in has a wrong password, or that the user
// is not in the admin group.
var ErrDenied = errors.New("ldap: access denied")

// conn is the part of an LDAP connection that the directory uses.
// *ldap.Conn has it; tests use a fake.
type conn interface {
	Bind(user, password string) error
	Search(req *ldap.SearchRequest) (*ldap.SearchResult, error)
	Close() error
}

// Directory reads users from one LDAP server.
type Directory struct {
	cfg  Config
	dial func(ctx context.Context) (conn, error)
}

// New checks a configuration and returns its directory. It does not
// connect yet.
//
//   - cfg: the configuration.
func New(cfg Config) (*Directory, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.Host == "" {
		return nil, fmt.Errorf("ldap: url %q must be ldap://host or ldaps://host", cfg.URL)
	}
	if cfg.BaseDN == "" {
		return nil, errors.New("ldap: base_dn is missing")
	}
	if (cfg.BindDN == "") != (cfg.BindPassword == "") {
		return nil, errors.New("ldap: set bind_dn and bind_password together")
	}
	if cfg.ExtensionDigits < 0 {
		return nil, errors.New("ldap: extension_digits must be 0 or more")
	}
	defaults(&cfg)
	tc := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	if cfg.CA != "" {
		pem, err := os.ReadFile(cfg.CA)
		if err != nil {
			return nil, fmt.Errorf("ldap: ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("ldap: ca: %s has no PEM certificate", cfg.CA)
		}
		tc.RootCAs = pool
	}
	d := &Directory{cfg: cfg}
	timeout := time.Duration(cfg.Timeout) * time.Second
	d.dial = func(ctx context.Context) (conn, error) {
		dialer := &net.Dialer{Timeout: timeout}
		c, err := ldap.DialURL(cfg.URL, ldap.DialWithDialer(dialer), ldap.DialWithTLSConfig(tc))
		if err != nil {
			return nil, err
		}
		c.SetTimeout(timeout)
		if cfg.StartTLS && u.Scheme == "ldap" {
			if err := c.StartTLS(tc); err != nil {
				c.Close()
				return nil, err
			}
		}
		return c, nil
	}
	return d, nil
}

// defaults fills the empty settings.
//
//   - cfg: the configuration to change.
func defaults(cfg *Config) {
	set := func(p *string, v string) {
		if *p == "" {
			*p = v
		}
	}
	set(&cfg.Filter, "(objectClass=person)")
	set(&cfg.LoginAttribute, "uid")
	set(&cfg.NumberAttribute, "telephoneNumber")
	set(&cfg.NameAttribute, "displayName")
	set(&cfg.EmailAttribute, "mail")
	if cfg.Refresh <= 0 {
		cfg.Refresh = 15
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10
	}
}

// RefreshEvery returns the time between two reads of the users.
func (d *Directory) RefreshEvery() time.Duration { return time.Duration(d.cfg.Refresh) * time.Minute }

// Voicemail reports whether the users get voicemail boxes.
func (d *Directory) Voicemail() bool { return d.cfg.Voicemail }

// open connects and binds as the service account.
//
//   - ctx: the life of the request.
func (d *Directory) open(ctx context.Context) (conn, error) {
	c, err := d.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("ldap: %w", err)
	}
	if d.cfg.BindDN != "" {
		if err := c.Bind(d.cfg.BindDN, d.cfg.BindPassword); err != nil {
			c.Close()
			return nil, fmt.Errorf("ldap: bind as the service account: %w", err)
		}
	}
	return c, nil
}

// attributes returns the attributes that a search reads.
func (d *Directory) attributes() []string {
	a := []string{d.cfg.LoginAttribute, d.cfg.NumberAttribute, d.cfg.NameAttribute, "cn", d.cfg.EmailAttribute}
	if d.cfg.SIPSecretAttribute != "" {
		a = append(a, d.cfg.SIPSecretAttribute)
	}
	return a
}

// user makes a User from an entry.
//
//   - e: the entry.
func (d *Directory) user(e *ldap.Entry) User {
	u := User{
		DN:     e.DN,
		Login:  e.GetAttributeValue(d.cfg.LoginAttribute),
		Number: Extension(e.GetAttributeValue(d.cfg.NumberAttribute), d.cfg.ExtensionDigits),
		Name:   e.GetAttributeValue(d.cfg.NameAttribute),
		Email:  e.GetAttributeValue(d.cfg.EmailAttribute),
	}
	if u.Name == "" {
		u.Name = e.GetAttributeValue("cn")
	}
	if d.cfg.SIPSecretAttribute != "" {
		u.SIPSecret = e.GetAttributeValue(d.cfg.SIPSecretAttribute)
	}
	return u
}

// Users reads all users of the filter. A user with no number is in the
// result with an empty Number. It reads in pages of 500, so that a
// server with a size limit (Active Directory: 1000) returns all users.
//
//   - ctx: the life of the request.
func (d *Directory) Users(ctx context.Context) ([]User, error) {
	c, err := d.open(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	req := ldap.NewSearchRequest(d.cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, d.cfg.Timeout, false,
		d.cfg.Filter, d.attributes(), []ldap.Control{ldap.NewControlPaging(500)})
	var out []User
	for {
		res, err := c.Search(req)
		if err != nil {
			return nil, fmt.Errorf("ldap: search: %w", err)
		}
		for _, e := range res.Entries {
			out = append(out, d.user(e))
		}
		// The paging control of the result has the cookie of the next
		// page; an empty cookie is the last page.
		pc, _ := ldap.FindControl(res.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging)
		if pc == nil || len(pc.Cookie) == 0 {
			return out, nil
		}
		req.Controls = []ldap.Control{&ldap.ControlPaging{PagingSize: 500, Cookie: pc.Cookie}}
	}
}

// Login checks the password of a user and that the user is in the admin
// group. It finds the entry of the log-in name with the service
// account, then binds as that entry with the password.
//
//   - ctx: the life of the request.
//   - login: the log-in name.
//   - password: the password; an empty password is refused, because
//     LDAP takes a bind with no password as an anonymous bind.
func (d *Directory) Login(ctx context.Context, login, password string) (User, error) {
	if d.cfg.AdminGroup == "" || login == "" || password == "" {
		return User{}, ErrDenied
	}
	c, err := d.open(ctx)
	if err != nil {
		return User{}, err
	}
	defer c.Close()
	filter := fmt.Sprintf("(&%s(%s=%s))", d.cfg.Filter, d.cfg.LoginAttribute, ldap.EscapeFilter(login))
	res, err := c.Search(ldap.NewSearchRequest(d.cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, d.cfg.Timeout, false,
		filter, d.attributes(), nil))
	if err != nil {
		return User{}, fmt.Errorf("ldap: search: %w", err)
	}
	if len(res.Entries) != 1 {
		return User{}, ErrDenied
	}
	u := d.user(res.Entries[0])
	// The group check runs as the service account, before the bind as
	// the user changes the identity of the connection.
	ok, err := d.member(c, u)
	if err != nil {
		return User{}, err
	}
	if err := c.Bind(u.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return User{}, ErrDenied
		}
		return User{}, fmt.Errorf("ldap: bind: %w", err)
	}
	if !ok {
		return User{}, ErrDenied
	}
	return u, nil
}

// member reports whether a user is in the admin group. It reads the
// group entry with a filter on the three usual member attributes:
// member and uniqueMember hold DNs, memberUid holds log-in names.
//
//   - c: a connection of the service account.
//   - u: the user.
func (d *Directory) member(c conn, u User) (bool, error) {
	filter := fmt.Sprintf("(|(member=%s)(uniqueMember=%s)(memberUid=%s))",
		ldap.EscapeFilter(u.DN), ldap.EscapeFilter(u.DN), ldap.EscapeFilter(u.Login))
	res, err := c.Search(ldap.NewSearchRequest(d.cfg.AdminGroup, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, d.cfg.Timeout, false,
		filter, []string{"dn"}, nil))
	if ldap.IsErrorWithCode(err, ldap.LDAPResultNoSuchObject) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ldap: admin group: %w", err)
	}
	return len(res.Entries) == 1, nil
}

// Extension returns the extension of a phone number: its digits, or the
// last n digits. "+1 (555) 123-4567 x201" with n 0 gives
// "15551234567201".
//
//   - number: the number as the directory holds it.
//   - n: the number of digits to keep; 0 keeps all.
func Extension(number string, n int) string {
	var b strings.Builder
	for _, r := range number {
		if unicode.IsDigit(r) && r < 0x80 {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if n > 0 && len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}
