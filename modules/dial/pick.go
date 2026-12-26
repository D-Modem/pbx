package dial

import (
	"errors"
	"slices"

	"github.com/D-Modem/pbx/service/guard"
)

// Errors of App.Pick.
var (
	// ErrNoCaller tells that the caller does not wait in the queue now.
	ErrNoCaller = errors.New("app.queue: the caller does not wait in the queue")
	// ErrMemberBusy tells that the member has a queue call, or rings
	// for one.
	ErrMemberBusy = errors.New("app.queue: the member is busy")
)

// CallerStatus is one waiting caller of a queue.
type CallerStatus struct {
	ID     int64  `json:"id"`     // the number of the caller in the queue, for Pick
	Number string `json:"number"` // the caller ID number; empty if not known
	Name   string `json:"name"`   // the caller ID name, also from the CRM; empty if not known
	Wait   int    `json:"wait"`   // the seconds of the wait
	Prio   int    `json:"prio"`
	// Picked is the member that picked the caller; empty for none.
	Picked string `json:"picked,omitempty"`
}

// describe keeps the caller ID of a waiter for the agent view.
func (q *queue) describe(w *waiter, c guard.Caller) {
	q.mu.Lock()
	defer q.mu.Unlock()
	w.number, w.name = c.User, c.Name
}

// callers returns the waiting callers in their order. The caller holds
// q.mu.
func (q *queue) callers() []CallerStatus {
	now := q.now()
	out := make([]CallerStatus, 0, len(q.waiting))
	for _, w := range q.waiting {
		out = append(out, CallerStatus{ID: w.id, Number: w.number, Name: w.name, Wait: int(now.Sub(w.since).Seconds()), Prio: w.prio, Picked: w.picked})
	}
	return out
}

// Pick gives a waiting caller to a member: the next try of the caller
// rings only that member, also when it is paused or in its wrap-up
// time. When the member does not answer, the caller waits as before.
//
//   - name: the queue.
//   - id: the caller, as CallerStatus.ID.
//   - target: the member, for example "sip:201".
func (a *App) Pick(name string, id int64, target string) error {
	q, ok := a.queues[name]
	if !ok {
		return errNoQueue
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	i := slices.IndexFunc(q.waiting, func(w *waiter) bool { return w.id == id })
	if i < 0 {
		return ErrNoCaller
	}
	j := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target })
	switch {
	case j < 0:
		return ErrNotMember
	case q.members[j].busy || q.members[j].reserved:
		return ErrMemberBusy
	}
	q.setPicked(q.waiting[i], target)
	q.signal()
	a.log.Info("dial: queue pick", "queue", name, "caller", q.waiting[i].number, "target", target)
	return nil
}

// setPicked sets the member that picked a waiter, and keeps the count
// of picked waiters. The caller holds q.mu.
//
//   - target: the member; empty for none.
func (q *queue) setPicked(w *waiter, target string) {
	switch {
	case w.picked == "" && target != "":
		q.picks++
	case w.picked != "" && target == "":
		q.picks--
	}
	w.picked = target
}
