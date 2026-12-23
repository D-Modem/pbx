// Package metrics counts the calls of D-PBX and shows the state of the
// switch: for the wallboard of the web GUI, and for Prometheus at
// /metrics (the text format, version 0.0.4). It uses only the standard
// library.
package metrics

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// Sources give the state of the switch at the time of a snapshot. A
// nil function gives nothing.
type Sources struct {
	Calls         func() []core.CallInfo // the calls that run now
	Registrations func() int             // the SIP registrations
	HotDesks      func() int             // the users at shared phones
	Queues        func() []Queue         // the call queues
	Conferences   func() []Conference    // the conference rooms that have members
	Cluster       func() []Node          // the nodes of the cluster; nil for no cluster
}

// Node is one node of a cluster.
type Node struct {
	Name   string
	Up     bool // the node sends heartbeats
	Active bool // the node has the active role
}

// Queue is the state of a call queue.
type Queue struct {
	Name    string
	Waiting int           // the callers that wait
	Longest time.Duration // the wait of the caller that waited longest
	Members int           // all members
	Busy    int           // the members on a call
}

// Conference is a conference room with members.
type Conference struct {
	Name    string
	Members int
}

// Today counts the calls since local midnight. Inbound calls are the
// calls from trunks.
type Today struct {
	Calls         int           // all calls that ended
	Inbound       int           // the calls from trunks that ended
	Answered      int           // the inbound calls that were answered
	Missed        int           // the inbound calls that were not answered
	AvgAnswer     time.Duration // the mean time to answer an inbound call
	LongestAnswer time.Duration // the longest time to answer an inbound call
}

// Snapshot is the state of the switch at one time.
type Snapshot struct {
	Time          time.Time
	Calls         int            // the calls that run now
	ByOrigin      map[string]int // the calls that run now, by origin (see Origin)
	ByTrunk       map[string]int // the calls from trunks that run now, by trunk
	Registrations int
	HotDesks      int
	Queues        []Queue
	Conferences   []Conference
	Cluster       []Node // nil for no cluster
	Today         Today
}

// The origins of a call.
const (
	OriginTrunk     = "trunk"     // a call from a trunk
	OriginUser      = "user"      // a call from a user that logged in
	OriginAnonymous = "anonymous" // another call, for example from the jail
)

// Origin returns the origin of a caller.
//
//   - trunk: the trunk of the call; empty if none.
//   - authenticated: the caller logged in.
func Origin(trunk string, authenticated bool) string {
	switch {
	case trunk != "":
		return OriginTrunk
	case authenticated:
		return OriginUser
	default:
		return OriginAnonymous
	}
}

// callKey are the labels of the call counter.
type callKey struct{ origin, disposition, mode string }

// trunkKey are the labels of the trunk counter.
type trunkKey struct{ trunk, disposition string }

// Collector counts the calls that end (module.CallRecorder) and makes
// snapshots. It is safe for concurrent use.
type Collector struct {
	src   Sources
	start time.Time
	now   func() time.Time // tests change it

	mu       sync.Mutex
	calls    map[callKey]uint64
	trunks   map[trunkKey]uint64
	duration histogram // the talk time of answered calls
	answer   histogram // the time to answer
	day      int       // the local day of today, as yyyymmdd
	today    Today
	waitSum  time.Duration // the sum of the times to answer of today
}

// The bounds of the histograms, in seconds.
var (
	durationBounds = []float64{10, 30, 60, 120, 300, 600, 1800, 3600}
	answerBounds   = []float64{1, 2, 5, 10, 20, 30, 60, 120}
)

// New makes a collector.
//
//   - src: where the snapshots get the state of the switch.
func New(src Sources) *Collector {
	return &Collector{
		src: src, start: time.Now(), now: time.Now,
		calls: make(map[callKey]uint64), trunks: make(map[trunkKey]uint64),
		duration: newHistogram(durationBounds), answer: newHistogram(answerBounds),
	}
}

// dayOf returns the local day of t as yyyymmdd.
func dayOf(t time.Time) int {
	y, m, d := t.Date()
	return y*10000 + int(m)*100 + d
}

// rollLocked starts a new Today after local midnight. The caller holds
// c.mu.
func (c *Collector) rollLocked() {
	if d := dayOf(c.now()); d != c.day {
		c.day, c.today, c.waitSum = d, Today{}, 0
	}
}

// RecordCall counts a call that ended (module.CallRecorder).
func (c *Collector) RecordCall(r module.CallRecord) {
	origin := Origin(r.Trunk, r.Authenticated)
	answered := !r.Answered.IsZero()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rollLocked()
	c.calls[callKey{origin, r.Disposition, r.Mode}]++
	if r.Trunk != "" {
		c.trunks[trunkKey{r.Trunk, r.Disposition}]++
	}
	c.today.Calls++
	if answered {
		c.duration.observe(r.Billable().Seconds())
		c.answer.observe(r.Answered.Sub(r.Started).Seconds())
	}
	if r.Trunk == "" {
		return
	}
	c.today.Inbound++
	if !answered {
		c.today.Missed++
		return
	}
	wait := r.Answered.Sub(r.Started)
	c.today.Answered++
	c.waitSum += wait
	c.today.AvgAnswer = c.waitSum / time.Duration(c.today.Answered)
	c.today.LongestAnswer = max(c.today.LongestAnswer, wait)
}

// Snapshot returns the state of the switch now.
func (c *Collector) Snapshot() Snapshot {
	s := Snapshot{Time: c.now(), ByOrigin: map[string]int{}, ByTrunk: map[string]int{}}
	if f := c.src.Calls; f != nil {
		for _, ci := range f() {
			s.Calls++
			s.ByOrigin[Origin(ci.Trunk, ci.Authenticated)]++
			if ci.Trunk != "" {
				s.ByTrunk[ci.Trunk]++
			}
		}
	}
	if f := c.src.Registrations; f != nil {
		s.Registrations = f()
	}
	if f := c.src.HotDesks; f != nil {
		s.HotDesks = f()
	}
	if f := c.src.Cluster; f != nil {
		s.Cluster = f()
	}
	if f := c.src.Queues; f != nil {
		s.Queues = slices.SortedFunc(slices.Values(f()), func(a, b Queue) int { return strings.Compare(a.Name, b.Name) })
	}
	if f := c.src.Conferences; f != nil {
		s.Conferences = slices.SortedFunc(slices.Values(f()), func(a, b Conference) int { return strings.Compare(a.Name, b.Name) })
	}
	c.mu.Lock()
	c.rollLocked()
	s.Today = c.today
	c.mu.Unlock()
	return s
}

// histogram is a Prometheus histogram. The caller locks it.
type histogram struct {
	bounds []float64
	counts []uint64 // counts[i]: the values <= bounds[i], not cumulative
	sum    float64
	n      uint64
}

// newHistogram makes an empty histogram.
//
//   - bounds: the upper bounds of the buckets, in increasing order.
func newHistogram(bounds []float64) histogram {
	return histogram{bounds: bounds, counts: make([]uint64, len(bounds))}
}

// observe adds a value.
func (h *histogram) observe(v float64) {
	h.sum += v
	h.n++
	if i, _ := slices.BinarySearch(h.bounds, v); i < len(h.bounds) {
		h.counts[i]++
	}
}
