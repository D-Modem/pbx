package dial

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/D-Modem/pbx/module"
)

// The live states of a queue member (MemberStatus.State).
const (
	StateIdle    = "idle"    // free for the next call
	StateRinging = "ringing" // rings for a waiting caller
	StateOnCall  = "on-call" // in a queue call
	StateWrapup  = "wrap-up" // in the wrap-up time after a queue call
	StatePaused  = "paused"  // paused: gets no queue calls
)

// state returns the live state of a member and when it started. The
// caller holds q.mu.
//
//   - now: the time now.
func (q *queue) state(m *qmember, now time.Time) (string, time.Time) {
	wrapEnd := m.lastEnd.Add(time.Duration(q.cfg.Wrapup) * time.Second)
	switch {
	case m.busy:
		return StateOnCall, m.start
	case m.reserved:
		return StateRinging, m.rang
	case m.paused:
		return StatePaused, m.pausedAt
	case !m.lastEnd.IsZero() && wrapEnd.After(now):
		return StateWrapup, m.lastEnd
	}
	// Idle since the last of: the log-in, the end of the pause, the end
	// of the wrap-up time, and the last ring.
	since := m.joined
	for _, t := range []time.Time{m.unpaused, m.rang} {
		if t.After(since) {
			since = t
		}
	}
	if !m.lastEnd.IsZero() && wrapEnd.After(since) {
		since = wrapEnd
	}
	return StateIdle, since
}

// ErrNotMember tells that a target is not a member of any queue.
var ErrNotMember = errors.New("app.queue: the target is not a member of a queue")

// SetPaused pauses a member in all its queues, or ends the pause. A
// paused member gets no queue calls; a call in progress goes on.
//
//   - target: the member, for example "sip:201".
//   - paused: true pauses, false ends the pause.
func (a *App) SetPaused(target string, paused bool) error {
	found := false
	for _, q := range a.queues {
		q.mu.Lock()
		if i := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target }); i >= 0 {
			found = true
			q.members[i].setPaused(paused, q.now())
			q.signal()
		}
		q.mu.Unlock()
	}
	if !found {
		return ErrNotMember
	}
	a.log.Info("dial: queue member pause", "target", target, "paused", paused)
	return nil
}

// Paused tells if a member is paused, and false if it is no member.
func (a *App) Paused(target string) bool {
	for _, q := range a.queues {
		q.mu.Lock()
		i := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target })
		paused := i >= 0 && q.members[i].paused
		q.mu.Unlock()
		if paused {
			return true
		}
	}
	return false
}

// setPaused changes the pause of a member. The caller holds the lock of
// the queue.
func (m *qmember) setPaused(paused bool, now time.Time) {
	switch {
	case paused && !m.paused:
		m.paused, m.pausedAt = true, now
	case !paused && m.paused:
		m.paused, m.unpaused = false, now
	}
}

// pause is the feature code of app.queue with the argument "pause": it
// pauses the caller in all its queues, or ends the pause. Two beeps
// tell "paused", three short tones tell "ready".
func (a *App) pause(ctx context.Context, call module.Call) error {
	user := call.Caller().User
	if user == "" {
		return call.Hangup(ctx, causeRejected)
	}
	target := "sip:" + user
	paused := !a.Paused(target)
	if err := a.SetPaused(target, paused); err != nil {
		return call.Hangup(ctx, causeRejected)
	}
	return a.agentTone(ctx, call, !paused)
}

// ServiceConfig is the service level of a queue: the part of the calls
// that a member answers in Seconds or less.
type ServiceConfig struct {
	// Seconds is the longest wait of a call in the service level;
	// default 20.
	Seconds int `json:"seconds"`
	// Target is the lowest good service level in percent, for the
	// alarm; 0 for no alarm.
	Target int `json:"target"`
	// Window is the minutes of calls in the live service level;
	// default 60.
	Window int `json:"window"`
	// MinCalls is the fewest calls in the window for an alarm; default
	// 5.
	MinCalls int `json:"min_calls"`
}

// validate checks the service level and sets the defaults.
func (c *ServiceConfig) validate() error {
	if c.Seconds < 0 || c.Target < 0 || c.Target > 100 || c.Window < 0 || c.MinCalls < 0 {
		return fmt.Errorf("service: a value is out of range")
	}
	if c.Seconds == 0 {
		c.Seconds = 20
	}
	if c.Window == 0 {
		c.Window = 60
	}
	if c.MinCalls == 0 {
		c.MinCalls = 5
	}
	return nil
}

// outcome is the end of one wait, for the live service level.
type outcome struct {
	at  time.Time
	met bool // a member answered in the service level time
}

// addOutcome records the end of a wait. A callback is not in the
// service level, as in the queue reports.
func (q *queue) addOutcome(n module.QueueNote) {
	if n.Result == module.QueueCallback || n.Result == "" {
		return
	}
	met := n.Result == module.QueueAnswered && n.Wait <= time.Duration(q.service.Seconds)*time.Second
	q.mu.Lock()
	q.outcomes = append(q.outcomes, outcome{at: q.now(), met: met})
	q.mu.Unlock()
}

// serviceLevel returns the live service level in percent and the calls
// of the window; level is 0 with no calls. The caller holds q.mu.
func (q *queue) serviceLevel(now time.Time) (level float64, calls int) {
	from := now.Add(-time.Duration(q.service.Window) * time.Minute)
	i := 0
	for i < len(q.outcomes) && q.outcomes[i].at.Before(from) {
		i++
	}
	q.outcomes = q.outcomes[i:] // drop the old ones
	met := 0
	for _, o := range q.outcomes {
		if o.met {
			met++
		}
	}
	if len(q.outcomes) == 0 {
		return 0, 0
	}
	return float64(met) * 100 / float64(len(q.outcomes)), len(q.outcomes)
}
