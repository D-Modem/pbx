package core

import (
	"fmt"
	"maps"

	"github.com/D-Modem/pbx/service/guard"
)

// Restrictor gives a different context to the calls of some local
// users. For example, the phone of a hotel room can call only inside
// the hotel until the guest checks in (class of service).
type Restrictor interface {
	// UserContext returns the context of the calls of a user, and false
	// to keep the context of the user.
	//
	//   - user: the authenticated local user, for example "101".
	UserContext(user string) (context string, ok bool)
}

// SetRestrictor sets the restrictor of the local calls; nil turns it
// off. It is safe while calls run.
func (d *Dialplan) SetRestrictor(r Restrictor) {
	if r == nil {
		d.restrictor.Store(nil)
		return
	}
	d.restrictor.Store(&r)
}

// SetUserContexts sets the context of the calls of some local users,
// for example "payphone" for the payphones (a line class). Each
// context must exist. The restrictor comes first: a hotel room keeps
// the context of its class of service. It is safe while calls run.
//
//   - m: the user to the context; nil or empty for none.
func (d *Dialplan) SetUserContexts(m map[string]string) error {
	contexts := *d.contexts.Load()
	for user, name := range m {
		if _, ok := contexts[name]; !ok {
			return fmt.Errorf("core: user %s: no context %q", user, name)
		}
	}
	m = maps.Clone(m)
	d.userCtx.Store(&m)
	return nil
}

// restrict returns the caller with the context of the restrictor or of
// the user, and false if neither changes the caller. Only an
// authenticated local caller has a restriction.
func (d *Dialplan) restrict(c guard.Caller) (guard.Caller, bool) {
	if !c.Authenticated || c.Trunk != "" {
		return c, false
	}
	name, ok := "", false
	if p := d.restrictor.Load(); p != nil {
		name, ok = (*p).UserContext(c.User)
	}
	if m := d.userCtx.Load(); !ok && m != nil {
		name, ok = (*m)[c.User]
	}
	if !ok || name == c.Context {
		return c, false
	}
	c.Context = name
	return c, true
}
