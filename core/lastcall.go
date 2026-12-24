package core

import (
	"slices"
	"sync"

	"github.com/D-Modem/pbx/module"
)

// dialApps are the apps whose numbers a user can dial again (redial).
var dialApps = []string{"app.dial", "app.hunt", "app.lcr"}

// lastCalls keeps the last calls of each local user in memory: the
// last call that the user answered, the last call that rang the user,
// and the last number that the user dialled. It is safe for concurrent
// use. It has at most one entry of each kind for each user.
type lastCalls struct {
	mu       sync.Mutex
	answered map[string]module.CallRecord
	rang     map[string]module.CallRecord
	dialled  map[string]string
}

// remember keeps the parts of a completed call that the users can use
// later.
//
//   - rec: the completed record of a route.
//   - exten: the number of the last route of the call.
//   - rang: the local users whose phones rang.
//   - localUser: gives the user of the target that answered.
func (l *lastCalls) remember(rec module.CallRecord, exten string, rang []string, localUser func(string) (string, bool)) {
	answeredBy := ""
	if !rec.Answered.IsZero() && rec.Peer != "" {
		answeredBy, _ = localUser(rec.Peer)
	}
	dialler := ""
	if rec.Authenticated && rec.Trunk == "" && exten != "" && slices.Contains(dialApps, rec.App) {
		dialler = rec.Src
	}
	if answeredBy == "" && len(rang) == 0 && dialler == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if answeredBy != "" {
		l.answered = put(l.answered, answeredBy, rec)
		l.rang = put(l.rang, answeredBy, rec)
	}
	for _, u := range rang {
		if u != rec.Src {
			l.rang = put(l.rang, u, rec)
		}
	}
	if dialler != "" {
		l.dialled = put(l.dialled, dialler, exten)
	}
}

// put sets a key of a map, and makes the map if it is nil.
func put[V any](m map[string]V, k string, v V) map[string]V {
	if m == nil {
		m = make(map[string]V)
	}
	m[k] = v
	return m
}

// get returns the value of a key under the lock.
func get[V any](l *lastCalls, m *map[string]V, k string) (V, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := (*m)[k]
	return v, ok
}

// LastAnswered returns the last call that a local user answered
// (module.CallHistory).
func (d *Dialplan) LastAnswered(user string) (module.CallRecord, bool) {
	return get(&d.lastCalls, &d.lastCalls.answered, user)
}

// LastCaller returns the last call that rang a local user
// (module.CallHistory).
func (d *Dialplan) LastCaller(user string) (module.CallRecord, bool) {
	return get(&d.lastCalls, &d.lastCalls.rang, user)
}

// LastDialled returns the last number that a local user dialled
// (module.CallHistory).
func (d *Dialplan) LastDialled(user string) (string, bool) {
	return get(&d.lastCalls, &d.lastCalls.dialled, user)
}

// localUser returns the user of a target through the host of the
// dialplan (module.LocalUsers). With no such host, no target is a
// local user.
func (d *Dialplan) localUser(target string) (string, bool) {
	d.usersOnce.Do(func() {
		if d.host != nil {
			d.users, _ = d.host("core").(module.LocalUsers)
		}
	})
	if d.users == nil {
		return "", false
	}
	return d.users.LocalUser(target)
}

// history returns the call history of the router, or nil if the
// router keeps none.
func (h *host) history() module.CallHistory {
	r := h.sw.router.Load()
	if r == nil {
		return nil
	}
	ch, _ := (*r).(module.CallHistory)
	return ch
}

// LastAnswered returns the last call that a local user answered
// (module.CallHistory).
func (h *host) LastAnswered(user string) (module.CallRecord, bool) {
	if ch := h.history(); ch != nil {
		return ch.LastAnswered(user)
	}
	return module.CallRecord{}, false
}

// LastCaller returns the last call that rang a local user
// (module.CallHistory).
func (h *host) LastCaller(user string) (module.CallRecord, bool) {
	if ch := h.history(); ch != nil {
		return ch.LastCaller(user)
	}
	return module.CallRecord{}, false
}

// LastDialled returns the last number that a local user dialled
// (module.CallHistory).
func (h *host) LastDialled(user string) (string, bool) {
	if ch := h.history(); ch != nil {
		return ch.LastDialled(user)
	}
	return "", false
}

var (
	_ module.CallHistory = (*Dialplan)(nil)
	_ module.CallHistory = (*host)(nil)
)
