package sip

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// tenantConfig has one user 201 with no tenant, and user 201 in each
// of the tenants acme and beta, each with its own password.
func tenantConfig() Config {
	return Config{
		Users: map[string]string{"201": "global"},
		Tenants: map[string]TenantConfig{
			"acme": {Domain: "acme.test", Users: map[string]string{"201": "acme-pw"}, Trunks: []string{"pstn"}},
			"beta": {Domain: "Beta.Test", Users: map[string]string{"201": "beta-pw"}, Context: "beta-local"},
		},
		Trunks: map[string]TrunkConfig{"pstn": {Host: "127.0.0.1:9", Context: "incoming"}},
	}
}

// registerDomain sends REGISTER for the phone's user at a domain.
func (p *phone) registerDomain(ctx context.Context, ch *Channel, domain, password string) (*sip.Response, error) {
	req := sip.NewRequest(sip.REGISTER, sip.Uri{Scheme: "sip", User: p.user, Host: domain})
	req.SetDestination(ch.LocalAddr().String())
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: p.user, Host: domain}})
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", p.user, p.port)))
	req.AppendHeader(sip.NewHeader("Expires", "300"))
	res, err := p.cli.Do(ctx, req)
	if err != nil || res.StatusCode != 401 {
		return res, err
	}
	return p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: p.user, Password: password})
}

// TestTenantRegister checks that the same user name in two tenants
// and with no tenant are three users with their own passwords.
func TestTenantRegister(t *testing.T) {
	ch := startPBX(t, tenantConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, c := range []struct {
		domain, password string
		code             int
	}{
		{"acme.test", "acme-pw", 200},
		{"beta.test", "acme-pw", 403}, // the password of another tenant
		{"beta.test", "beta-pw", 200},
		{"127.0.0.1", "global", 200},
		{"other.test", "acme-pw", 403}, // not a tenant domain: the user with no tenant
	} {
		res, err := newPhone(t, "201", nil).registerDomain(ctx, ch, c.domain, c.password)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != c.code {
			t.Errorf("%s with %s: %d, want %d", c.domain, c.password, res.StatusCode, c.code)
		}
	}
	for _, u := range []string{"201", "201@acme", "201@beta"} {
		if _, ok := ch.Registered(u); !ok {
			t.Errorf("%s is not registered", u)
		}
	}
}

// TestTenantWalls checks the targets and the walls between tenants.
func TestTenantWalls(t *testing.T) {
	ch := startPBX(t, tenantConfig())
	for target, want := range map[string]string{
		"sip:201": "201", "sip:201@acme": "201@acme", "sip:5551234@pstn": "", "sip:201@nope": "", "iax:201": "",
	} {
		if got, _ := ch.LocalUser(target); got != want {
			t.Errorf("LocalUser(%s) = %q, want %q", target, got, want)
		}
	}
	acme := guard.Caller{Authenticated: true, User: "202@acme", Tenant: "acme"}
	beta := guard.Caller{Authenticated: true, User: "202@beta", Tenant: "beta"}
	for _, c := range []struct {
		caller      guard.Caller
		user, trunk string
		ok          bool
		what        string
	}{
		{acme, "201@acme", "", true, "own tenant"},
		{acme, "201@beta", "", false, "other tenant"},
		{acme, "201", "", false, "user with no tenant"},
		{acme, "", "pstn", true, "own trunk"},
		{beta, "", "pstn", false, "trunk of another tenant"},
		{guard.Caller{User: "201"}, "201@beta", "", true, "administrator"},
	} {
		if err := ch.checkTenant(c.caller, c.user, c.trunk); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	_, err := ch.Dial(context.Background(), "sip:201@beta", module.DialOptions{Caller: acme})
	if de, ok := errors.AsType[*module.DialError](err); !ok || de.Cause != 21 {
		t.Errorf("dial to another tenant: %v", err)
	}
}

// TestTenantConfig checks the errors of the tenants.
func TestTenantConfig(t *testing.T) {
	trunks := map[string]TrunkConfig{"pstn": {}}
	for _, c := range []map[string]TenantConfig{
		{"pstn": {Domain: "a"}}, // the name of a trunk
		{"a@b": {Domain: "a"}},  // a bad name
		{"a": {}},               // no domain
		{"a": {Domain: "x.test"}, "b": {Domain: "X.test"}}, // the same domain
		{"a": {Domain: "a", Trunks: []string{"nope"}}},     // an unknown trunk
	} {
		if _, err := parseTenants(c, trunks); err == nil {
			t.Errorf("no error for %v", c)
		}
	}
	tn, err := parseTenants(map[string]TenantConfig{"a": {Domain: "A.test"}}, trunks)
	if err != nil || tn.ofHost("a.TEST") != "a" || tn.byName["a"].Context != "a" {
		t.Errorf("parse: %v %+v", err, tn)
	}
}
