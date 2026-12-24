package sip

import (
	"sync"
	"time"
)

// Binding is the current address of a registered user.
type Binding struct {
	Contact string    `json:"contact"`           // the Contact URI from the REGISTER
	Source  string    `json:"source"`            // the address that the REGISTER came from, for NAT
	Expires time.Time `json:"expires"`           // when the binding ends
	Network string    `json:"network,omitempty"` // the network that the REGISTER came on; "" with no networks
}

// registrar keeps one binding for each user. A new REGISTER replaces
// the old binding. A phone or ATA has one line for each user, so one
// binding is enough for the test hardware.
//
// A shared line (sca.go) is the exception: each phone that registers
// the user keeps its own binding, by Contact, so that a call rings all
// of them. bindings then holds the newest one.
type registrar struct {
	mu       sync.RWMutex
	bindings map[string]Binding
	shared   map[string]map[string]Binding // a shared user, then Contact
	isShared func(user string) bool        // nil: no shared lines
	now      func() time.Time
}

// newRegistrar makes an empty registrar.
//
//   - isShared: tells if a user is a shared line; nil for none.
func newRegistrar(isShared func(user string) bool) *registrar {
	return &registrar{bindings: make(map[string]Binding), shared: make(map[string]map[string]Binding), isShared: isShared, now: time.Now}
}

// set adds or replaces the binding of a user. An expiry of 0 removes it.
// It returns the binding with its Expires, or a zero Expires for a
// removal.
//
//   - user: the SIP user.
//   - b: the binding; Expires is not used.
//   - expires: how long the binding lasts.
func (r *registrar) set(user string, b Binding, expires time.Duration) Binding {
	b.Expires = time.Time{}
	if expires > 0 {
		b.Expires = r.now().Add(expires)
	}
	r.put(user, b)
	return b
}

// put adds or replaces the binding of a user with its Expires. A zero
// or past Expires removes it.
//
//   - user: the SIP user.
//   - b: the binding.
func (r *registrar) put(user string, b Binding) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isShared != nil && r.isShared(user) {
		r.putShared(user, b)
		return
	}
	if !b.Expires.After(r.now()) {
		delete(r.bindings, user)
		return
	}
	r.bindings[user] = b
}

// putShared adds, replaces or removes the binding of one phone of a
// shared line. A removal with no Contact ("Contact: *") removes all
// phones. The caller holds r.mu.
func (r *registrar) putShared(user string, b Binding) {
	phones := r.shared[user]
	switch {
	case b.Expires.After(r.now()):
		if phones == nil {
			phones = map[string]Binding{}
			r.shared[user] = phones
		}
		phones[b.Contact] = b
		r.bindings[user] = b
		return
	case b.Contact == "":
		clear(phones)
	default:
		delete(phones, b.Contact)
	}
	// The newest phone that is left is the binding of the user.
	delete(r.bindings, user)
	for _, p := range phones {
		if old, ok := r.bindings[user]; !ok || p.Expires.After(old.Expires) {
			r.bindings[user] = p
		}
	}
	if len(phones) == 0 {
		delete(r.shared, user)
	}
}

// getAll returns the bindings of all phones of a user that did not
// expire: one for a usual user, one or more for a shared line.
func (r *registrar) getAll(user string) []Binding {
	now := r.now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Binding
	if phones, ok := r.shared[user]; ok {
		for _, b := range phones {
			if b.Expires.After(now) {
				out = append(out, b)
			}
		}
		return out
	}
	if b, ok := r.bindings[user]; ok && b.Expires.After(now) {
		out = append(out, b)
	}
	return out
}

// get returns the binding of a user, if it did not expire.
func (r *registrar) get(user string) (Binding, bool) {
	r.mu.RLock()
	b, ok := r.bindings[user]
	r.mu.RUnlock()
	if !ok || r.now().After(b.Expires) {
		return Binding{}, false
	}
	return b, true
}

// prune removes the expired bindings.
func (r *registrar) prune() {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for u, b := range r.bindings {
		if now.After(b.Expires) {
			delete(r.bindings, u)
		}
	}
	for u, phones := range r.shared {
		for k, b := range phones {
			if now.After(b.Expires) {
				delete(phones, k)
			}
		}
		if len(phones) == 0 {
			delete(r.shared, u)
			continue
		}
		if _, ok := r.bindings[u]; !ok {
			r.putShared(u, Binding{Contact: "-"}) // sets the newest phone that is left
		}
	}
}

// all returns a copy of the bindings that have not expired, by user.
func (r *registrar) all() map[string]Binding {
	now := r.now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]Binding, len(r.bindings))
	for u, b := range r.bindings {
		if b.Expires.After(now) {
			out[u] = b
		}
	}
	return out
}
