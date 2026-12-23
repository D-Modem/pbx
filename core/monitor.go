package core

import (
	"context"
	"sync"

	"github.com/D-Modem/pbx/module"
)

// monitors holds the calls that supervisors can monitor
// (module.Monitor). Its zero value is ready to use.
type monitors struct {
	mu    sync.Mutex
	calls map[string][]*watch // by user; the newest call is last
}

// watch is one call of a user that a supervisor can join.
type watch struct {
	join func(ctx context.Context, s module.Spy) error
}

// Watch makes a call of a user available to supervisors until
// withdraw (module.Monitor). A user can have more than one call.
func (s *Switch) Watch(user string, join func(ctx context.Context, sp module.Spy) error) func() {
	m := &s.monitors
	w := &watch{join: join}
	m.mu.Lock()
	if m.calls == nil {
		m.calls = make(map[string][]*watch)
	}
	m.calls[user] = append(m.calls[user], w)
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		ws := m.calls[user]
		for i, x := range ws {
			if x == w {
				ws = append(ws[:i:i], ws[i+1:]...)
				break
			}
		}
		if len(ws) == 0 {
			delete(m.calls, user)
		} else {
			m.calls[user] = ws
		}
	}
}

// Spy connects a supervisor to the newest call of a user
// (module.Monitor).
func (s *Switch) Spy(ctx context.Context, user string, sp module.Spy) error {
	m := &s.monitors
	m.mu.Lock()
	var w *watch
	if ws := m.calls[user]; len(ws) > 0 {
		w = ws[len(ws)-1]
	}
	m.mu.Unlock()
	if w == nil {
		return module.ErrNotMonitored
	}
	return w.join(ctx, sp) // outside the lock: join runs until the supervisor hangs up
}
