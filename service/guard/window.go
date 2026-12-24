package guard

import (
	"slices"
	"time"
)

// Window counts the events of each key in a sliding time window: for
// example, at most 3 calls to one number in one hour. Unlike Limiter,
// it counts exact events, so a key gets no event back before the
// oldest one leaves the window.
type Window struct {
	max    int
	period time.Duration
	now    Clock
	t      *keyed[[]time.Time]
}

// NewWindow returns a Window.
//
//   - max: the most events of one key in period.
//   - period: the length of the window.
//   - now: the clock; nil for time.Now.
func NewWindow(max int, period time.Duration, now Clock) *Window {
	if now == nil {
		now = time.Now
	}
	return &Window{max: max, period: period, now: now, t: newKeyed[[]time.Time]()}
}

// Allow adds an event for key if the key has less than max events in
// the window, and tells if it added it.
func (w *Window) Allow(key string) bool {
	now := w.now()
	from := now.Add(-w.period)
	ok := false
	w.t.with(key, func(ev *[]time.Time) {
		*ev = slices.DeleteFunc(*ev, func(t time.Time) bool { return !t.After(from) })
		if len(*ev) < w.max {
			*ev = append(*ev, now)
			ok = true
		}
	})
	return ok
}

// Prune removes the keys with no events in the window. Call it each
// few minutes.
func (w *Window) Prune() {
	from := w.now().Add(-w.period)
	w.t.prune(func(ev *[]time.Time) bool { return len(*ev) == 0 || !(*ev)[len(*ev)-1].After(from) })
}
