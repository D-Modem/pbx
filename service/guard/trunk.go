package guard

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// TrunkLimits are the limits of one trunk, from the pbx_trunks table.
// A zero value means no limit.
type TrunkLimits struct {
	MaxCalls     int   // calls at the same time
	MaxCallsHour int   // new outbound calls in the last 60 minutes
	MaxSpendDay  int64 // outbound cost since 00:00 UTC, in 1/1000 of the currency
}

// Errors that Trunk.Start returns. The SIP layer maps them to a SIP
// response (503 for the first two, 403 for the spend).
var (
	ErrTrunkBusy  = errors.New("guard: the trunk has its maximum calls")
	ErrTrunkHour  = errors.New("guard: the trunk has its maximum calls for this hour")
	ErrTrunkSpend = errors.New("guard: the trunk has its maximum spend for today")
)

// Trunk counts the calls and the spend of one trunk.
type Trunk struct {
	mu     sync.Mutex
	limits TrunkLimits
	now    Clock

	active  int
	minutes [60]struct { // new calls in each minute of the last hour
		minute int64 // the Unix minute of this slot
		calls  int
	}
	day   int64 // the Unix day of spent
	spent int64
}

// NewTrunk returns the counters of a trunk.
//
//   - limits: the limits; SetLimits changes them later.
//   - now: the clock; nil for time.Now.
func NewTrunk(limits TrunkLimits, now Clock) *Trunk {
	if now == nil {
		now = time.Now
	}
	return &Trunk{limits: limits, now: now}
}

// SetLimits changes the limits, for example after a change in the web
// GUI. Calls in progress continue.
func (t *Trunk) SetLimits(l TrunkLimits) {
	t.mu.Lock()
	t.limits = l
	t.mu.Unlock()
}

// Start asks for a new outbound call. If it returns nil, the caller
// must call Finish one time when the call ends.
func (t *Trunk) Start() error {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.limits
	if l.MaxCalls > 0 && t.active >= l.MaxCalls {
		return ErrTrunkBusy
	}
	if l.MaxCallsHour > 0 && t.callsLastHour(now) >= l.MaxCallsHour {
		return ErrTrunkHour
	}
	if l.MaxSpendDay > 0 && t.spentToday(now) >= l.MaxSpendDay {
		return fmt.Errorf("%w (%d of %d)", ErrTrunkSpend, t.spent, l.MaxSpendDay)
	}
	t.active++
	m := now.Unix() / 60
	slot := &t.minutes[m%60]
	if slot.minute != m {
		slot.minute, slot.calls = m, 0
	}
	slot.calls++
	return nil
}

// Finish ends a call that Start permitted.
//
//   - cost: the cost of the call in 1/1000 of the currency; 0 if it is
//     not known.
func (t *Trunk) Finish(cost int64) {
	now := t.now()
	t.mu.Lock()
	t.active--
	t.spentToday(now)
	t.spent += cost
	t.mu.Unlock()
}

// callsLastHour counts the new calls in the last 60 minutes. The
// caller holds mu.
func (t *Trunk) callsLastHour(now time.Time) int {
	m, n := now.Unix()/60, 0
	for _, s := range t.minutes {
		if m-s.minute < 60 {
			n += s.calls
		}
	}
	return n
}

// spentToday returns the spend of the current UTC day, and starts a
// new day when the date changes. The caller holds mu.
func (t *Trunk) spentToday(now time.Time) int64 {
	if d := now.Unix() / 86400; d != t.day {
		t.day, t.spent = d, 0
	}
	return t.spent
}

// Active returns the number of calls in progress.
func (t *Trunk) Active() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}
