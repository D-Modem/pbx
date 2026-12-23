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
type registrar struct {
	mu       sync.RWMutex
	bindings map[string]Binding
	now      func() time.Time
}

// newRegistrar makes an empty registrar.
func newRegistrar() *registrar {
	return &registrar{bindings: make(map[string]Binding), now: time.Now}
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
	if !b.Expires.After(r.now()) {
		delete(r.bindings, user)
		return
	}
	r.bindings[user] = b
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
