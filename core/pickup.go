package core

import (
	"slices"
	"sync"

	"github.com/D-Modem/pbx/module"
)

// ringing is one call that rings some users, for call pickup.
type ringing struct {
	users []string
	picks chan module.Handoff
}

// pickups holds the calls that ring now, the oldest first. Its zero
// value is ready to use.
type pickups struct {
	mu   sync.Mutex
	list []*ringing
}

// Ringing records that a call rings users (module.Pickup). Call done
// when the users stop ringing; then release each handoff that is still
// on picks.
//
//   - users: the numbers of the users.
func (s *Switch) Ringing(users ...string) (<-chan module.Handoff, func()) {
	r := &ringing{users: slices.Clone(users), picks: make(chan module.Handoff, 1)}
	p := &s.pickups
	p.mu.Lock()
	p.list = append(p.list, r)
	p.mu.Unlock()
	return r.picks, func() {
		p.mu.Lock()
		p.list = slices.DeleteFunc(p.list, func(x *ringing) bool { return x == r })
		p.mu.Unlock()
	}
}

// Pick gives a call to the oldest call that rings a user
// (module.Pickup). It tells if a ringing call took it.
//
//   - user: the user; "" takes the oldest ringing call of all.
//   - h: the call that picks up.
func (s *Switch) Pick(user string, h module.Handoff) bool {
	p := &s.pickups
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.list {
		if user != "" && !slices.Contains(r.users, user) {
			continue
		}
		select {
		case r.picks <- h:
			return true
		default: // another call picked it up first
		}
	}
	return false
}

// SetFeatures sets where the hosts keep the settings of the users.
//
//   - f: the settings; nil for none.
func (s *Switch) SetFeatures(f module.Features) { s.features.Store(&f) }

// userFeatures returns the settings store, or nil if there is none.
func (s *Switch) userFeatures() module.Features {
	if f := s.features.Load(); f != nil {
		return *f
	}
	return nil
}
