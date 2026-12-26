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
	Sites         func() []Site          // the branch offices; nil for none
	// Alarms gives the number of active alarms of each severity, by
	// name, for example "critical"; nil for none.
	Alarms func() map[string]int
}

// Site is the bandwidth of the WAN link of one branch office
// (service/sites).
type Site struct {
	Name  string
	Kbps  int // the bandwidth that the calls use now
	Limit int // the bandwidth of the link; 0 for no limit
	Legs  int // the call legs on the link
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
	Busy    int           // the members on a call, or that ring for one
	Paused  int           // the members that are paused
	Wrapup  int           // the members in the wrap-up time
	// Level is the live service level in percent, of LevelCalls calls.
	// Target is the lowest good level; 0 for none.
	Level      float64
	LevelCalls int
	Target     int
	Agents     []Agent // the members and their live states
}

// Agent is the live state of one queue member.
type Agent struct {
	Target string    // for example "sip:201"
	State  string    // "idle", "ringing", "on-call", "wrap-up" or "paused"
	Since  time.Time // the start of the state
	Queues []string  // the queues of the member (Snapshot.Agents only)
}

// stateRank orders the live states: a member in two queues shows the
// state of the higher rank.
var stateRank = map[string]int{"on-call": 4, "ringing": 3, "paused": 2, "wrap-up": 1}

// Below tells if the service level of the queue is under its target.
func (q Queue) Below() bool { return q.Target > 0 && q.LevelCalls > 0 && q.Level < float64(q.Target) }

// agentsOf merges the members of the queues into one list of agents,
// sorted by target. An agent in more than one queue has the state of
// the highest rank.
func agentsOf(queues []Queue) []Agent {
	byTarget := map[string]*Agent{}
	for _, q := range queues {
		for _, a := range q.Agents {
			x, ok := byTarget[a.Target]
			if !ok {
				x = &Agent{Target: a.Target, State: a.State, Since: a.Since}
				byTarget[a.Target] = x
			} else if stateRank[a.State] > stateRank[x.State] {
				x.State, x.Since = a.State, a.Since
			}
			x.Queues = append(x.Queues, q.Name)
		}
	}
	out := make([]Agent, 0, len(byTarget))
	for _, a := range byTarget {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b Agent) int { return strings.Compare(a.Target, b.Target) })
	return out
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
	// The voice quality of the voice calls with a measure: the mean MOS
	// of all their legs, and the calls with a leg under PoorMOS.
	AvgMOS    float64
	PoorCalls int
}

// PoorMOS is the MOS under which the voice of a leg is poor: most
// users are not satisfied (ITU-T G.107, R under 70).
const PoorMOS = 3.6

// Snapshot is the state of the switch at one time.
type Snapshot struct {
	Time          time.Time
	Calls         int            // the calls that run now
	ByOrigin      map[string]int // the calls that run now, by origin (see Origin)
	ByTrunk       map[string]int // the calls from trunks that run now, by trunk
	Registrations int
	HotDesks      int
	Queues        []Queue
	Agents        []Agent // the members of all queues, once each
	Conferences   []Conference
	Cluster       []Node // nil for no cluster
	Sites         []Site // sorted by name; nil for none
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
	mos      histogram // the MOS of each leg of the voice calls
	day      int       // the local day of today, as yyyymmdd
	today    Today
	waitSum  time.Duration // the sum of the times to answer of today
	mosSum   float64       // the sum of the MOS of the legs of today
	mosLegs  int           // the legs of today with a MOS
}

// The bounds of the histograms, in seconds.
var (
	durationBounds = []float64{10, 30, 60, 120, 300, 600, 1800, 3600}
	answerBounds   = []float64{1, 2, 5, 10, 20, 30, 60, 120}
	mosBounds      = []float64{2.6, 3.1, 3.6, 4.0, 4.3, 4.5}
)

// SetAlarms sets Sources.Alarms. Call it before Serve and WriteTo.
func (c *Collector) SetAlarms(f func() map[string]int) { c.src.Alarms = f }

// New makes a collector.
//
//   - src: where the snapshots get the state of the switch.
func New(src Sources) *Collector {
	return &Collector{
		src: src, start: time.Now(), now: time.Now,
		calls: make(map[callKey]uint64), trunks: make(map[trunkKey]uint64),
		duration: newHistogram(durationBounds), answer: newHistogram(answerBounds),
		mos: newHistogram(mosBounds),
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
		c.day, c.today, c.waitSum, c.mosSum, c.mosLegs = d, Today{}, 0, 0, 0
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
	c.qualityLocked(r)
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

// qualityLocked counts the MOS of the legs of a call. The caller holds
// c.mu.
func (c *Collector) qualityLocked(r module.CallRecord) {
	poor := false
	for _, q := range []module.MediaQuality{r.Quality, r.PeerQuality} {
		if q.MOS == 0 {
			continue // a data call, or no media
		}
		c.mos.observe(q.MOS)
		c.mosSum += q.MOS
		c.mosLegs++
		poor = poor || q.MOS < PoorMOS
	}
	if c.mosLegs > 0 {
		c.today.AvgMOS = c.mosSum / float64(c.mosLegs)
	}
	if poor {
		c.today.PoorCalls++
	}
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
	if f := c.src.Sites; f != nil {
		s.Sites = f()
	}
	if f := c.src.Queues; f != nil {
		s.Queues = slices.SortedFunc(slices.Values(f()), func(a, b Queue) int { return strings.Compare(a.Name, b.Name) })
		s.Agents = agentsOf(s.Queues)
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
