package sip

import (
	"fmt"
	"slices"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/service/guard"
)

// TenantConfig is one tenant: a company or a customer that shares
// D-PBX with others. The phones of a tenant register to the domain of
// the tenant, and their users are separate from the users of other
// tenants. Inside D-PBX, a user of a tenant is "user@tenant", for
// example "201@acme".
type TenantConfig struct {
	Domain  string            `json:"domain"`  // the SIP domain of the phones, for example "acme.pbx.example.net"
	Users   map[string]string `json:"users"`   // SIP user name to password
	Context string            `json:"context"` // the dialplan context of the calls of the users; default the tenant name
	Trunks  []string          `json:"trunks"`  // the trunks that the users can call out on; empty for none
}

// tenants are the parsed tenants of the configuration.
type tenants struct {
	byName   map[string]*TenantConfig
	byDomain map[string]string // lower-case domain to tenant name
}

// parseTenants checks the tenants and indexes them by domain.
func parseTenants(cfg map[string]TenantConfig, trunks map[string]TrunkConfig) (tenants, error) {
	t := tenants{byName: map[string]*TenantConfig{}, byDomain: map[string]string{}}
	for name, tc := range cfg {
		if name == "" || strings.ContainsAny(name, "@:/ ") {
			return t, fmt.Errorf("tenant %q: the name cannot hold '@', ':', '/' or a space", name)
		}
		if _, ok := trunks[name]; ok {
			return t, fmt.Errorf("tenant %q: a trunk has the same name", name)
		}
		d := strings.ToLower(tc.Domain)
		if d == "" {
			return t, fmt.Errorf("tenant %q: no domain", name)
		}
		if other, ok := t.byDomain[d]; ok {
			return t, fmt.Errorf("tenant %q: tenant %q has the same domain", name, other)
		}
		for _, tr := range tc.Trunks {
			if _, ok := trunks[tr]; !ok {
				return t, fmt.Errorf("tenant %q: no trunk %q", name, tr)
			}
		}
		if tc.Context == "" {
			tc.Context = name
		}
		t.byDomain[d] = name
		t.byName[name] = &tc
	}
	return t, nil
}

// users adds the users of the tenants to a map of users, as
// "user@tenant".
func (t tenants) users(into map[string]string) {
	for name, tc := range t.byName {
		for u, p := range tc.Users {
			into[u+"@"+name] = p
		}
	}
}

// ofHost returns the tenant of a SIP domain, or "" for none.
func (t tenants) ofHost(host string) string { return t.byDomain[strings.ToLower(host)] }

// qualify returns the user name inside D-PBX: "user@tenant" for a user
// of a tenant, or the user as is.
func qualify(user, tenant string) string {
	if tenant == "" {
		return user
	}
	return user + "@" + tenant
}

// tenantOfUser returns the tenant of a user name inside D-PBX, or "".
func tenantOfUser(user string) string {
	_, t, _ := strings.Cut(user, "@")
	return t
}

// LocalUser returns the user of a target that rings a registered phone
// (module.LocalUsers): "201" for "sip:201" and "201@acme" for
// "sip:201@acme" of tenant acme. A trunk target is not a local user.
func (c *Channel) LocalUser(target string) (string, bool) {
	u, ok := strings.CutPrefix(target, "sip:")
	if !ok || u == "" {
		return "", false
	}
	user, at, has := strings.Cut(u, "@")
	if !has {
		return user, true
	}
	if _, ok := c.tenants.byName[at]; ok && user != "" {
		return u, true
	}
	return "", false
}

// requestTenant returns the tenant of a request from a phone: the
// domain of To for REGISTER and SUBSCRIBE (the address of record), and
// of From for other requests.
func (c *Channel) requestTenant(req *sip.Request) string {
	var h *sip.Uri
	switch req.Method {
	case sip.REGISTER, sip.SUBSCRIBE:
		if to := req.To(); to != nil {
			h = &to.Address
		}
	default:
		if from := req.From(); from != nil {
			h = &from.Address
		}
	}
	if h == nil {
		return ""
	}
	return c.tenants.ofHost(h.Host)
}

// checkTenant enforces the walls between tenants on an outgoing leg.
// A caller of a tenant can call the users of its own tenant and the
// trunks of its tenant. A caller of no tenant (an administrator, a
// trunk, a script) can call all.
//
//   - caller: who makes the call.
//   - user: the local user to call ("201@acme"), or "" for a trunk.
//   - trunk: the trunk name, or "" for a local user.
func (c *Channel) checkTenant(caller guard.Caller, user, trunk string) error {
	if caller.Tenant == "" {
		return nil
	}
	if trunk != "" {
		if tc := c.tenants.byName[caller.Tenant]; tc == nil || !slices.Contains(tc.Trunks, trunk) {
			return fmt.Errorf("tenant %s cannot use trunk %s", caller.Tenant, trunk)
		}
		return nil
	}
	if tenantOfUser(user) != caller.Tenant {
		return fmt.Errorf("tenant %s cannot call %s", caller.Tenant, user)
	}
	return nil
}
