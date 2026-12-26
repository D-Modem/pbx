package lookup

import (
	"context"
	"crypto/tls"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// ldapSource reads one entry of a directory. It cannot store.
type ldapSource struct {
	cfg SourceConfig
}

// newLDAP returns an LDAP source. It connects at each lookup, so that a
// restart of the directory needs nothing; the cache of Set keeps the
// load low.
func newLDAP(c SourceConfig) *ldapSource { return &ldapSource{cfg: c} }

// get searches the filter with the escaped key and returns the first
// entry. The attributes are the fields, with lower-case names.
func (l *ldapSource) get(ctx context.Context, key string) (Record, error) {
	c := l.cfg.LDAP
	conn, err := ldap.DialURL(c.URL, ldap.DialWithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}),
		ldap.DialWithDialer(&net.Dialer{Timeout: time.Duration(l.cfg.Timeout) * time.Second}))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetTimeout(time.Until(dl))
	}
	if c.StartTLS {
		if err := conn.StartTLS(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: hostOf(c.URL)}); err != nil {
			return nil, err
		}
	}
	if c.BindDN != "" {
		if err := conn.Bind(c.BindDN, c.BindPassword); err != nil {
			return nil, err
		}
	}
	var attrs []string
	for _, a := range l.cfg.Fields {
		attrs = append(attrs, a)
	}
	slices.Sort(attrs)
	filter := strings.ReplaceAll(c.Filter, "{key}", ldap.EscapeFilter(key))
	res, err := conn.Search(ldap.NewSearchRequest(c.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		1, 0, false, filter, attrs, nil))
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, err
	}
	if res == nil || len(res.Entries) == 0 {
		return nil, nil
	}
	rec := Record{}
	for _, a := range res.Entries[0].Attributes {
		if len(a.Values) > 0 {
			rec[a.Name] = a.Values[0]
		}
	}
	return rec, nil
}

// put tells that LDAP sources cannot store.
func (l *ldapSource) put(context.Context, Record) error { return ErrNoStore }

// close does nothing: each lookup closes its connection.
func (l *ldapSource) close() error { return nil }

// hostOf returns the host name of an LDAP URL, for the certificate
// check of StartTLS.
func hostOf(u string) string {
	_, rest, _ := strings.Cut(u, "://")
	host, _, _ := strings.Cut(rest, "/")
	if i := strings.LastIndexByte(host, ':'); i > 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}
