package core

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// hotDesks holds the users that are logged in at shared phones
// (module.HotDesks). Its zero value is ready to use. An expired log-in
// is removed when a lookup finds it.
type hotDesks struct {
	mu     sync.Mutex
	byDesk map[string]module.HotDesk
	byUser map[string]string // user to desk
	now    func() time.Time  // nil: time.Now
}

// clock returns the current time.
func (h *hotDesks) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// liveLocked returns the log-in at a desk if it did not expire, and
// removes it if it expired. The caller holds h.mu.
func (h *hotDesks) liveLocked(desk string) (module.HotDesk, bool) {
	d, ok := h.byDesk[desk]
	if !ok {
		return d, false
	}
	if !d.Until.IsZero() && !h.clock().Before(d.Until) {
		h.removeLocked(desk)
		return d, false
	}
	return d, true
}

// removeLocked removes the log-in at a desk. The caller holds h.mu.
func (h *hotDesks) removeLocked(desk string) {
	if d, ok := h.byDesk[desk]; ok {
		delete(h.byUser, d.User)
		delete(h.byDesk, desk)
	}
}

// HotLogin logs a user in at a desk (module.HotDesks). It logs out the
// user that was at the desk and moves the user from another desk.
func (s *Switch) HotLogin(d module.HotDesk) {
	h := &s.hotDesks
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byDesk == nil {
		h.byDesk, h.byUser = make(map[string]module.HotDesk), make(map[string]string)
	}
	h.removeLocked(d.Desk)
	if old, ok := h.byUser[d.User]; ok {
		h.removeLocked(old)
	}
	if d.Since.IsZero() {
		d.Since = h.clock()
	}
	h.byDesk[d.Desk], h.byUser[d.User] = d, d.Desk
}

// HotLogout logs out the user of a desk (module.HotDesks).
func (s *Switch) HotLogout(desk string) (string, bool) {
	h := &s.hotDesks
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.liveLocked(desk)
	if ok {
		h.removeLocked(desk)
	}
	return d.User, ok
}

// DeskUser returns the user that is logged in at a desk
// (module.HotDesks).
func (s *Switch) DeskUser(desk string) (string, bool) {
	h := &s.hotDesks
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.liveLocked(desk)
	return d.User, ok
}

// UserDesk returns the desk that a user is logged in at
// (module.HotDesks).
func (s *Switch) UserDesk(user string) (string, bool) {
	h := &s.hotDesks
	h.mu.Lock()
	defer h.mu.Unlock()
	desk, ok := h.byUser[user]
	if !ok {
		return "", false
	}
	_, ok = h.liveLocked(desk)
	return desk, ok
}

// HotDesks returns the log-ins that did not expire, sorted by desk
// (module.HotDesks).
func (s *Switch) HotDesks() []module.HotDesk {
	h := &s.hotDesks
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]module.HotDesk, 0, len(h.byDesk))
	for desk := range h.byDesk {
		if d, ok := h.liveLocked(desk); ok {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b module.HotDesk) int { return strings.Compare(a.Desk, b.Desk) })
	return out
}

// HotLogin logs a user in at a desk (module.HotDesks).
func (h *host) HotLogin(d module.HotDesk) { h.sw.HotLogin(d) }

// HotLogout logs out the user of a desk (module.HotDesks).
func (h *host) HotLogout(desk string) (string, bool) { return h.sw.HotLogout(desk) }

// DeskUser returns the user at a desk (module.HotDesks).
func (h *host) DeskUser(desk string) (string, bool) { return h.sw.DeskUser(desk) }

// UserDesk returns the desk of a user (module.HotDesks).
func (h *host) UserDesk(user string) (string, bool) { return h.sw.UserDesk(user) }

// HotDesks returns the log-ins (module.HotDesks).
func (h *host) HotDesks() []module.HotDesk { return h.sw.HotDesks() }

// SetHotDesks sets where the dialplan finds the users at shared phones.
// A call from a desk with a user then has the user as its caller, with
// Desk set to the desk.
//
//   - h: the log-ins, usually the Switch; nil for none.
func (d *Dialplan) SetHotDesks(h module.HotDesks) { d.hotDesks.Store(&h) }

// atDesk returns the caller of a call from a desk with a user: the
// user, with the name from the phonebook. For other calls, ok is
// false.
func (d *Dialplan) atDesk(c guard.Caller) (guard.Caller, bool) {
	p := d.hotDesks.Load()
	if p == nil || *p == nil || !c.Authenticated || c.Trunk != "" || c.Desk != "" {
		return c, false
	}
	user, ok := (*p).DeskUser(c.User)
	if !ok {
		return c, false
	}
	c.Desk, c.User, c.Name = c.User, user, ""
	if b := d.phonebook.Load(); b != nil && *b != nil {
		c.Name, _ = (*b).Name(user)
	}
	return c, true
}
