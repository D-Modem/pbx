package core

import (
	"sync"

	"github.com/D-Modem/pbx/module"
)

// lastCalls keeps the record of the last call that each local user
// answered. It is safe for concurrent use. It has one entry for each
// user that answered a call, so its size has the same limit as the
// users.
type lastCalls struct {
	mu   sync.Mutex
	recs map[string]module.CallRecord
}

// remember keeps a record if a local user answered the call.
//
//   - rec: the completed record of a route.
//   - localUser: gives the user of the target that answered.
func (l *lastCalls) remember(rec module.CallRecord, localUser func(string) (string, bool)) {
	if rec.Answered.IsZero() || rec.Peer == "" {
		return
	}
	user, ok := localUser(rec.Peer)
	if !ok {
		return // a trunk answered
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recs == nil {
		l.recs = make(map[string]module.CallRecord)
	}
	l.recs[user] = rec
}

// get returns the last call that a user answered.
func (l *lastCalls) get(user string) (module.CallRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.recs[user]
	return rec, ok
}

// LastCall returns the record of the last call that a local user
// answered (module.CallTrace).
func (d *Dialplan) LastCall(user string) (module.CallRecord, bool) { return d.lastCalls.get(user) }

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

// LastCall returns the last call that a local user answered
// (module.CallTrace). It asks the router; a router that does not keep
// the calls gives none.
func (h *host) LastCall(user string) (module.CallRecord, bool) {
	r := h.sw.router.Load()
	if r == nil {
		return module.CallRecord{}, false
	}
	ct, ok := (*r).(module.CallTrace)
	if !ok {
		return module.CallRecord{}, false
	}
	return ct.LastCall(user)
}

var (
	_ module.CallTrace = (*Dialplan)(nil)
	_ module.CallTrace = (*host)(nil)
)
