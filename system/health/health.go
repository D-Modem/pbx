// Package health runs the health checks of D-PBX on a timer: the
// trunks, the T1 and E1 spans, the disks, the memory, the clock, the
// certificates, the backups, DNS, the registrations and the cluster.
// Each check gives one result for each item that it looks at. A fault
// that stays for Soak runs raises an alarm on the alarm board, and the
// alarm clears when the item is good for Soak runs, as the soak time of
// the carrier alarms of a T1 line.
package health

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/system/alarm"
)

// Result is the state of one item of a check.
type Result struct {
	Object   string         `json:"object,omitempty"` // the item, for example "/var" or the name of a trunk; empty for the whole check
	Severity alarm.Severity `json:"severity"`         // Cleared when the item is good
	Text     string         `json:"text"`             // the state, for example "42% used" or "no signal"
}

// Check is one health check.
type Check struct {
	Name  string // the source of its alarms, for example "disk"
	Title string // the name on the health page, for example "Disk space"
	// Run looks at the items and returns one result for each item. An
	// item that is not in the results is good. Run must return when
	// ctx ends.
	Run func(ctx context.Context) []Result
}

// State is the last run of a check, for the health page.
type State struct {
	Name     string         `json:"name"`
	Title    string         `json:"title"`
	Severity alarm.Severity `json:"severity"` // the most severe result
	Results  []Result       `json:"results"`
	Checked  time.Time      `json:"checked,omitzero"`
	Took     time.Duration  `json:"took_ns"`
}

// item is the soak count of one item of a check.
type item struct {
	bad, good int  // the runs in a row with a fault, and with no fault
	raised    bool // the item has an alarm on the board
}

// Monitor runs the checks and keeps their alarms on a board.
type Monitor struct {
	checks []Check
	board  *alarm.Board
	soak   int
	log    *slog.Logger

	mu     sync.Mutex
	states map[string]State            // by check name
	items  map[string]map[string]*item // by check name and object
}

// Options are the settings of a monitor.
type Options struct {
	// Soak is the number of runs in a row that raise or clear an
	// alarm; default 2.
	Soak int
	Log  *slog.Logger
}

// New makes a monitor of checks.
//
//   - board: gets the alarms.
func New(board *alarm.Board, checks []Check, o Options) *Monitor {
	m := &Monitor{checks: checks, board: board, soak: cmp.Or(o.Soak, 2), log: cmp.Or(o.Log, slog.Default()),
		states: map[string]State{}, items: map[string]map[string]*item{}}
	for _, c := range checks {
		m.states[c.Name] = State{Name: c.Name, Title: c.Title}
		m.items[c.Name] = map[string]*item{}
	}
	return m
}

// Run runs all the checks now, then after each interval, until ctx
// ends.
//
//   - every: the time between two runs.
func (m *Monitor) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		m.RunOnce(ctx, every)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce runs all the checks at the same time and waits for them.
//
//   - limit: the longest time of one check.
func (m *Monitor) RunOnce(ctx context.Context, limit time.Duration) {
	var wg sync.WaitGroup
	for _, c := range m.checks {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			start := time.Now()
			res := c.Run(cctx)
			if ctx.Err() != nil {
				return // D-PBX stops: keep the alarms as they are
			}
			m.apply(c, res, start, time.Since(start))
		})
	}
	wg.Wait()
}

// apply keeps the results of one run of a check and raises, changes or
// clears its alarms.
func (m *Monitor) apply(c Check, res []Result, start time.Time, took time.Duration) {
	slices.SortFunc(res, func(a, b Result) int { return cmp.Compare(a.Object, b.Object) })
	st := State{Name: c.Name, Title: c.Title, Results: res, Checked: start, Took: took}
	type change struct {
		object string
		sev    alarm.Severity
		text   string
	}
	var changes []change
	m.mu.Lock()
	items := m.items[c.Name]
	seen := map[string]bool{}
	for _, r := range res {
		st.Severity = max(st.Severity, r.Severity)
		seen[r.Object] = true
		it := items[r.Object]
		if it == nil {
			it = &item{}
			items[r.Object] = it
		}
		if r.Severity == alarm.Cleared {
			it.bad, it.good = 0, it.good+1
		} else {
			it.bad, it.good = it.bad+1, 0
		}
		switch {
		case r.Severity != alarm.Cleared && (it.raised || it.bad >= m.soak):
			// A raised alarm follows each change at once.
			it.raised = true
			changes = append(changes, change{r.Object, r.Severity, r.Text})
		case r.Severity == alarm.Cleared && it.raised && it.good >= m.soak:
			it.raised = false
			changes = append(changes, change{r.Object, alarm.Cleared, ""})
		}
	}
	// An item that the check no longer returns is good.
	for obj, it := range items {
		if seen[obj] {
			continue
		}
		it.bad, it.good = 0, it.good+1
		if it.raised && it.good >= m.soak {
			changes = append(changes, change{obj, alarm.Cleared, ""})
		}
		if !it.raised || it.good >= m.soak {
			delete(items, obj)
		}
	}
	m.states[c.Name] = st
	m.mu.Unlock()
	for _, ch := range changes {
		m.board.Set(c.Name, ch.object, ch.sev, ch.text)
	}
}

// States returns the last run of each check, in the order of the
// checks.
func (m *Monitor) States() []State {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]State, 0, len(m.checks))
	for _, c := range m.checks {
		out = append(out, m.states[c.Name])
	}
	return out
}

// Names returns the names of the checks.
func (m *Monitor) Names() []string {
	out := make([]string, len(m.checks))
	for i, c := range m.checks {
		out[i] = c.Name
	}
	return out
}
