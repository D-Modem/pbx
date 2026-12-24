package core

import "github.com/D-Modem/pbx/service/guard"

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

// restrict returns the caller with the context of the restrictor, and
// false if the restrictor does not change the caller. Only an
// authenticated local caller has a restriction.
func (d *Dialplan) restrict(c guard.Caller) (guard.Caller, bool) {
	p := d.restrictor.Load()
	if p == nil || !c.Authenticated || c.Trunk != "" {
		return c, false
	}
	name, ok := (*p).UserContext(c.User)
	if !ok || name == c.Context {
		return c, false
	}
	c.Context = name
	return c, true
}
