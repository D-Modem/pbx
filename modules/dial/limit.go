package dial

import (
	"fmt"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/guard"
)

// CallLimit limits how many times a route calls one number in a
// period (option "limit=name"), for example so that a user does not
// call a customer again and again, or a fault does not call a number
// in a loop.
type CallLimit struct {
	// Calls is the most calls to one number in Minutes.
	Calls int `json:"calls"`
	// Minutes is the period.
	Minutes int `json:"minutes"`
}

// limits are the windows of the call limits of the configuration.
type limits struct {
	mu        sync.Mutex
	windows   map[string]*guard.Window // by the name of the limit
	lastPrune time.Time
}

// pruneEvery is the time between two prunes of the windows.
const pruneEvery = 10 * time.Minute

// newLimits checks the call limits of the configuration and makes
// their windows.
func newLimits(cfg map[string]CallLimit) (*limits, error) {
	l := &limits{windows: map[string]*guard.Window{}, lastPrune: time.Now()}
	for name, c := range cfg {
		if c.Calls <= 0 || c.Minutes <= 0 {
			return nil, fmt.Errorf("call_limits: %q needs calls and minutes greater than 0", name)
		}
		l.windows[name] = guard.NewWindow(c.Calls, time.Duration(c.Minutes)*time.Minute, nil)
	}
	return l, nil
}

// allow counts a call to a target under a limit, and tells if the
// limit lets it ring.
//
//   - name: the name of the limit; "" for no limit.
//   - target: the dial target, for example "sip:5550100@pstn".
func (l *limits) allow(name, target string) (bool, error) {
	if name == "" {
		return true, nil
	}
	w, ok := l.windows[name]
	if !ok {
		return false, fmt.Errorf("no limit %q in call_limits", name)
	}
	l.mu.Lock()
	if time.Since(l.lastPrune) > pruneEvery {
		l.lastPrune = time.Now()
		for _, w := range l.windows {
			w.Prune()
		}
	}
	l.mu.Unlock()
	return w.Allow(target), nil
}
