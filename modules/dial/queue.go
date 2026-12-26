package dial

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// queueInfo is the registry entry of app.queue. init sets it.
var queueInfo module.Info

func init() {
	queueInfo = module.Info{ID: "app.queue", New: func() module.Module { return &App{info: queueInfo} }}
	module.Register(queueInfo)
}

// QueueConfig is the configuration of one call queue.
type QueueConfig struct {
	Members  []string `json:"members"`  // the static members, for example "sip:201"
	Strategy string   `json:"strategy"` // how to select members; see strategies. Default "ringall".
	Ring     int      `json:"ring"`     // the seconds that a member rings for one try; default 15
	Retry    int      `json:"retry"`    // the seconds between tries; default 5
	Wrapup   int      `json:"wrapup"`   // the seconds after a queue call before the member gets the next one
	Wait     int      `json:"wait"`     // the longest wait in seconds; 0 for no limit
	MaxLen   int      `json:"maxlen"`   // the most waiting callers; 0 for no limit
	Exit     string   `json:"exit"`     // the number that gets a caller after Wait, or when the queue has no members; empty hangs up
	Music    string   `json:"music"`    // the class of the music on hold; empty for the default
	// Callback lets a waiting caller hang up and get a call back when
	// a member is free; nil for none.
	Callback *CallbackConfig `json:"callback"`
	// Announce tells each waiting caller the place in the queue and
	// the expected wait, at an interval; nil for none.
	Announce *AnnounceConfig `json:"announce"`
	// Penalties are the penalties of some members, for example
	// {"sip:203": 2}. A member rings only when no free member has a
	// lower penalty. A member that is not in the map has 0.
	Penalties map[string]int `json:"penalties"`
	// Needs are the skills that each caller of the queue needs, with
	// the lowest level, for example {"spanish": 3}. A route can add
	// more with the option "skill=". Only the members with these skills
	// ring. Empty: any member.
	Needs Skills `json:"needs"`
	// Relax is the seconds of wait after which a caller takes any
	// member, also a member without the skills; 0 never.
	Relax int `json:"relax"`
	// Survey asks the caller a few questions after the member hangs
	// up; nil for none.
	Survey *SurveyConfig `json:"survey"`
	// Service is the live service level and its alarm; nil for the
	// defaults with no alarm.
	Service *ServiceConfig `json:"service"`
	// Goal is the daily target of the queue as a team on the
	// leaderboard; nil for none.
	Goal *module.TeamGoal `json:"goal"`
}

// The strategies of a queue: which free members ring for one try.
// Each gets the queue, the waiter that rings and its free members.
var strategies = map[string]strategy{
	// ringall rings all free members at the same time.
	"ringall": func(_ *queue, _ *waiter, free []*qmember) []*qmember { return free },
	// linear rings the first free member in the order of the list.
	"linear": func(_ *queue, _ *waiter, free []*qmember) []*qmember { return free[:1] },
	// roundrobin rings the first free member after the member that
	// took the last call.
	"roundrobin": func(q *queue, _ *waiter, free []*qmember) []*qmember {
		for _, m := range free {
			if m.index > q.last {
				return []*qmember{m}
			}
		}
		return free[:1]
	},
	// leastrecent rings the free member whose last queue call ended
	// first.
	"leastrecent": func(_ *queue, _ *waiter, free []*qmember) []*qmember {
		return []*qmember{slices.MinFunc(free, func(a, b *qmember) int { return a.lastEnd.Compare(b.lastEnd) })}
	},
	// fewest rings the free member with the fewest queue calls.
	"fewest": func(_ *queue, _ *waiter, free []*qmember) []*qmember {
		return []*qmember{slices.MinFunc(free, func(a, b *qmember) int { return a.calls - b.calls })}
	},
	// random rings one free member.
	"random": func(_ *queue, _ *waiter, free []*qmember) []*qmember { return []*qmember{free[rand.IntN(len(free))]} },
	// skills rings the free member with the best skills for the caller.
	"skills": bestSkill,
}

// strategy selects the members that ring for a waiter from its free
// members.
type strategy func(q *queue, w *waiter, free []*qmember) []*qmember

// qmember is one member of a queue.
type qmember struct {
	target   string
	index    int       // the position in the list, for roundrobin
	dynamic  bool      // logged in with the "agent" argument
	busy     bool      // in a queue call
	reserved bool      // rings for a waiting caller now
	calls    int       // the queue calls that the member took
	lastEnd  time.Time // the end of the last queue call
	start    time.Time // the start of the queue call in progress
	penalty  int       // a member rings only when no free member has a lower penalty
	skills   Skills    // the skills of the member; nil for none
	// The live state (see queue.state).
	paused   bool
	joined   time.Time // when the member was added or logged in
	rang     time.Time // the start of the last ring
	pausedAt time.Time // the start of the pause
	unpaused time.Time // the end of the last pause
}

// waiter is one waiting caller.
type waiter struct {
	prio    int // a caller waits before all callers with a lower priority
	since   time.Time
	ringing bool      // has reserved members
	member  string    // the member that took the call; only the goroutine of the waiter uses it
	took    time.Time // when a member answered; only the goroutine of the waiter uses it
	needs   Skills    // the skills that the caller needs; nil for none
	// For the agent view (pick.go): the number in the queue, the
	// caller ID, and the member that picked the caller (empty for
	// none; one try).
	id           int64
	number, name string
	picked       string
}

// note returns the record of the wait of w for the call record.
//
//   - ctx: the context of the caller. Its end tells that the caller
//     hung up.
//   - callback: the caller asked for a callback.
func (q *queue) note(ctx context.Context, w *waiter, callback bool) module.QueueNote {
	n := module.QueueNote{Name: q.name, Wait: q.now().Sub(w.since)}
	switch {
	case callback:
		n.Result = module.QueueCallback
	case !w.took.IsZero():
		n.Result, n.Wait = module.QueueAnswered, w.took.Sub(w.since)
	case ctx.Err() != nil:
		n.Result = module.QueueAbandoned
	default:
		n.Result = module.QueueTimeout
	}
	return n
}

// queue is the state of one call queue.
type queue struct {
	name string
	cfg  QueueConfig
	pick strategy
	// skills are the skills of each member target (Config.Skills);
	// nil for none.
	skills map[string]Skills

	mu      sync.Mutex
	members []*qmember
	waiting []*waiter     // first come, first served
	dialing int           // the campaign calls that ring now
	changed chan struct{} // closed and replaced at each change
	last    int           // the index of the member that took the last call; -1 for none
	lastID  int64         // the id of the last waiter
	picks   int           // the waiters with a picked member, so that free looks only when there are some
	avgTalk time.Duration // the average talk time of the queue calls; 0 before the first call
	// service is the service level of cfg.Service with the defaults,
	// and outcomes are the ends of the waits in its window.
	service  ServiceConfig
	outcomes []outcome

	// From cfg; tests change them.
	now               func() time.Time
	ringTime, retryIn time.Duration
}

// provisionQueues checks the queues of the configuration and makes
// their state.
func (a *App) provisionQueues() error {
	a.queues = map[string]*queue{}
	if err := checkSkills(a.cfg.Skills); err != nil {
		return err
	}
	for name, c := range a.cfg.Queues {
		if c.Strategy == "" {
			c.Strategy = "ringall"
		}
		pick, ok := strategies[c.Strategy]
		if !ok {
			return fmt.Errorf("app.queue: queue %q: unknown strategy %q", name, c.Strategy)
		}
		if c.Ring <= 0 {
			c.Ring = 15
		}
		if c.Retry <= 0 {
			c.Retry = 5
		}
		if c.Wait < 0 || c.MaxLen < 0 || c.Wrapup < 0 || c.Relax < 0 {
			return fmt.Errorf("app.queue: queue %q: a negative limit", name)
		}
		if c.Callback != nil {
			cb := *c.Callback // the configuration can be shared
			if err := cb.validate(); err != nil {
				return fmt.Errorf("app.queue: queue %q: %w", name, err)
			}
			c.Callback = &cb
		}
		if c.Announce != nil {
			an := *c.Announce
			if err := an.validate(); err != nil {
				return fmt.Errorf("app.queue: queue %q: %w", name, err)
			}
			c.Announce = &an
		}
		if err := checkNeeds(c.Needs); err != nil {
			return fmt.Errorf("app.queue: queue %q: %w", name, err)
		}
		var service ServiceConfig
		if c.Service != nil {
			service = *c.Service
		}
		if err := service.validate(); err != nil {
			return fmt.Errorf("app.queue: queue %q: %w", name, err)
		}
		if c.Goal != nil {
			if err := c.Goal.Check(); err != nil {
				return fmt.Errorf("app.queue: queue %q: %w", name, err)
			}
		}
		if c.Survey != nil {
			sv := *c.Survey
			if err := sv.validate(); err != nil {
				return fmt.Errorf("app.queue: queue %q: %w", name, err)
			}
			c.Survey = &sv
		}
		q := &queue{name: name, cfg: c, pick: pick, skills: a.cfg.Skills, service: service, changed: make(chan struct{}), last: -1, now: time.Now,
			ringTime: time.Duration(c.Ring) * time.Second, retryIn: time.Duration(c.Retry) * time.Second}
		for _, t := range c.Members {
			q.add(t, false)
		}
		a.queues[name] = q
	}
	return nil
}

// add adds a member, if the queue does not have it. The caller holds
// q.mu, or q is not shared yet.
func (q *queue) add(target string, dynamic bool) bool {
	if slices.ContainsFunc(q.members, func(m *qmember) bool { return m.target == target }) {
		return false
	}
	q.members = append(q.members, &qmember{target: target, index: len(q.members), dynamic: dynamic,
		penalty: q.cfg.Penalties[target], skills: q.skills[target], joined: q.now()})
	return true
}

// signal wakes the waiting callers. The caller holds q.mu.
func (q *queue) signal() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// toggle logs a dynamic member in or out. It tells if the member is in
// the queue after the change. A static member cannot log out.
func (q *queue) toggle(target string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	defer q.signal()
	if q.add(target, true) {
		return true
	}
	i := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target })
	if !q.members[i].dynamic {
		return true
	}
	q.drop(i)
	return false
}

// drop removes the member at index i. The caller holds q.mu.
func (q *queue) drop(i int) {
	q.members = slices.Delete(q.members, i, i+1)
	for j, m := range q.members {
		m.index = j
	}
	if q.last >= i {
		q.last--
	}
}

// ErrStaticMember tells that a member of the configuration cannot log
// out of a queue.
var ErrStaticMember = errors.New("app.queue: a member of the configuration cannot log out")

// SetAgent logs a member in or out of a queue, as the agent feature code
// does, for the GUI.
//
//   - name: the queue.
//   - target: the member, for example "sip:201".
//   - in: true logs in, false logs out.
func (a *App) SetAgent(name, target string, in bool) error {
	q, ok := a.queues[name]
	if !ok {
		return errNoQueue
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	i := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target })
	switch {
	case in == (i >= 0):
		return nil // no change
	case in:
		q.add(target, true)
	case !q.members[i].dynamic:
		return ErrStaticMember
	default:
		q.drop(i)
	}
	q.signal()
	return nil
}

// join puts a caller in the queue: after all callers with the same or
// a higher priority. It returns nil if the queue is full.
//
//   - prio: the priority of the caller; 0 is the usual priority.
//   - needs: the skills that the caller needs; nil for none.
func (q *queue) join(prio int, needs Skills) *waiter {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cfg.MaxLen > 0 && len(q.waiting) >= q.cfg.MaxLen {
		return nil
	}
	q.lastID++
	w := &waiter{prio: prio, since: q.now(), needs: needs, id: q.lastID}
	i := len(q.waiting)
	for i > 0 && q.waiting[i-1].prio < prio {
		i--
	}
	q.waiting = slices.Insert(q.waiting, i, w)
	return w
}

// leave takes a caller out of the queue.
func (q *queue) leave(w *waiter) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := slices.Index(q.waiting, w); i >= 0 {
		q.setPicked(w, "")
		q.waiting = slices.Delete(q.waiting, i, i+1)
		q.signal()
	}
}

// take selects the members that ring for a caller now, and reserves
// them. A caller before w that does not ring yet keeps the free
// members that can take its call, so that the first caller gets the
// first free member. With no skills, that is all free members.
// empty tells that the queue has no members at all.
func (q *queue) take(w *waiter) (ms []*qmember, empty bool, wake <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	wake = q.changed
	if len(q.members) == 0 {
		return nil, true, wake
	}
	free := q.available(w)
	if len(free) == 0 {
		return nil, false, wake
	}
	ms = q.pick(q, w, free)
	for _, m := range ms {
		m.reserved, m.rang = true, q.now()
	}
	w.ringing = true
	return ms, false, wake
}

// available returns the free members of w that no caller before w
// keeps: a caller that does not ring yet keeps the free members that
// can take its call. The caller holds q.mu.
func (q *queue) available(w *waiter) []*qmember {
	free := q.free(w)
	if w != nil && w.picked != "" {
		return free // the member picked w: no other caller keeps it
	}
	for _, x := range q.waiting {
		if x == w || len(free) == 0 {
			break
		}
		if !x.ringing {
			free = slices.DeleteFunc(free, func(m *qmember) bool { return q.qualifies(m, x) })
		}
	}
	return free
}

// free returns the members that can ring now for a waiter: not busy,
// not reserved, after their wrap-up time, with the skills of the
// waiter, and with the lowest penalty of these. The caller holds q.mu.
//
//   - w: the waiter; nil for any caller.
func (q *queue) free(w *waiter) []*qmember {
	var free []*qmember
	low := 0
	ready := q.now().Add(-time.Duration(q.cfg.Wrapup) * time.Second)
	for _, m := range q.members {
		// A member that picked the caller rings also when paused or
		// in its wrap-up time.
		// A member that picked another caller does not ring for w.
		picked := w != nil && w.picked == m.target
		if m.busy || m.reserved || (!picked && (m.paused || m.lastEnd.After(ready) || q.picked(m))) || !q.qualifies(m, w) {
			continue
		}
		switch {
		case len(free) == 0 || m.penalty < low:
			free, low = append(free[:0], m), m.penalty
		case m.penalty == low:
			free = append(free, m)
		}
	}
	return free
}

// picked tells if a member picked a waiting caller. The caller holds
// q.mu.
func (q *queue) picked(m *qmember) bool {
	return q.picks > 0 && slices.ContainsFunc(q.waiting, func(w *waiter) bool { return w.picked == m.target })
}

// untake frees the reserved members of a try. If target answered, its
// member is busy until done.
//
//   - target: the target that answered; empty for none.
func (q *queue) untake(w *waiter, ms []*qmember, target string) *qmember {
	q.mu.Lock()
	defer q.mu.Unlock()
	defer q.signal()
	w.ringing = false
	q.setPicked(w, "")
	var got *qmember
	for _, m := range ms {
		m.reserved = false
		if m.target == target && target != "" {
			got, m.busy, m.start = m, true, q.now()
			m.calls++
			q.last = m.index
		}
	}
	return got
}

// done ends the queue call of a member.
func (q *queue) done(m *qmember) {
	q.mu.Lock()
	defer q.mu.Unlock()
	m.busy, m.lastEnd = false, q.now()
	q.recordTalk(m.lastEnd.Sub(m.start))
	q.signal()
}

// QueueStatus is the state of one queue, for the control API.
type QueueStatus struct {
	Name    string         `json:"name"`
	Waiting int            `json:"waiting"`
	Longest int            `json:"longest"` // the seconds of the longest wait
	Members []MemberStatus `json:"members"`
	// Level is the live service level in percent: the calls of the
	// last Window minutes that a member answered in Seconds or less.
	// Calls is the count of these calls; Level is 0 with no calls.
	Level   float64 `json:"service_level"`
	Calls   int     `json:"service_calls"`
	Seconds int     `json:"service_seconds"`
	Target  int     `json:"service_target,omitempty"` // 0 for no alarm
	Window  int     `json:"service_window"`           // minutes
	// MinCalls is the fewest calls for an alarm.
	MinCalls int `json:"-"`
	// Goal is the daily target of the team; nil for none.
	Goal *module.TeamGoal `json:"goal,omitempty"`
	// Callers are the waiting callers, in their order.
	Callers []CallerStatus `json:"callers"`
}

// MemberStatus is the state of one member of a queue.
type MemberStatus struct {
	Target  string `json:"target"`
	Dynamic bool   `json:"dynamic"`
	Busy    bool   `json:"busy"`
	Calls   int    `json:"calls"`
	Skills  Skills `json:"skills,omitempty"`
	// State is the live state: StateIdle, StateRinging, StateOnCall,
	// StateWrapup or StatePaused. Since is when it started.
	State string    `json:"state"`
	Since time.Time `json:"since"`
}

// Queues returns the state of the queues of app.queue, sorted by name.
func (a *App) Queues() []QueueStatus {
	out := make([]QueueStatus, 0, len(a.queues))
	for _, q := range a.queues {
		q.mu.Lock()
		now := q.now()
		s := QueueStatus{Name: q.name, Waiting: len(q.waiting), Members: make([]MemberStatus, 0, len(q.members)),
			Seconds: q.service.Seconds, Target: q.service.Target, Window: q.service.Window, MinCalls: q.service.MinCalls, Goal: q.cfg.Goal}
		s.Level, s.Calls = q.serviceLevel(now)
		s.Callers = q.callers()
		if len(q.waiting) > 0 {
			s.Longest = int(now.Sub(q.waiting[0].since) / time.Second)
		}
		for _, m := range q.members {
			ms := MemberStatus{Target: m.target, Dynamic: m.dynamic, Busy: m.busy || m.reserved, Calls: m.calls, Skills: m.skills}
			ms.State, ms.Since = q.state(m, now)
			s.Members = append(s.Members, ms)
		}
		q.mu.Unlock()
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y QueueStatus) int { return cmp.Compare(x.Name, y.Name) })
	return out
}

// Q.850 causes of app.queue.
const (
	causeQueueFull = 34 // no circuit available
	causeRejected  = 21 // call rejected: an agent log-in with no user
)

// parseQueueOptions reads the options of a route of app.queue that
// change the queue for its callers (a virtual queue): "prio=N",
// "wait=seconds", "exit=number" and "skill=name:level".
func parseQueueOptions(opts *options, args []string) error {
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		if !ok {
			continue
		}
		switch k {
		case "prio", "wait":
			n, err := strconv.Atoi(v)
			if err != nil || (k == "wait" && n < 0) {
				return fmt.Errorf("app.queue: bad option %q", arg)
			}
			if k == "prio" {
				opts.prio = n
			} else {
				opts.wait = time.Duration(n) * time.Second
			}
		case "exit":
			opts.exit = v
		case "skill":
			if opts.needs == nil {
				opts.needs = Skills{}
			}
			if err := parseSkill(opts.needs, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// errNoQueue tells that the route names no queue of the configuration.
var errNoQueue = errors.New("app.queue: unknown queue")

// queue is app.queue: a call queue. The caller hears music on hold
// while the members ring, as the strategy of the queue selects them.
// The first member to answer gets the call. The first caller in the
// queue gets the first free member.
//
//   - args: args[0] is the name of the queue. "agent" as args[1] logs
//     the caller in or out as a member of the queue: a phone sets
//     itself with a feature code, for example *45. The options of
//     app.dial ("record", "nocn", "moh=class") apply to the bridge.
func (a *App) queue(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, 0)
	if len(rest) == 0 {
		return errNoQueue
	}
	switch rest[0] {
	case "logout":
		return a.logoutAll(ctx, call)
	case "pause":
		return a.pause(ctx, call)
	}
	q, ok := a.queues[rest[0]]
	if !ok {
		return errors.Join(errNoQueue, call.Hangup(ctx, 1))
	}
	if len(rest) > 1 && rest[1] == "agent" {
		return a.agent(ctx, call, q)
	}
	if opts.class == "" {
		opts.class = q.cfg.Music
	}
	opts.ring = q.ringTime

	if err := parseQueueOptions(&opts, rest[1:]); err != nil {
		return err
	}
	notes := module.NotesFrom(ctx)
	w := q.join(opts.prio, mergeNeeds(q.cfg.Needs, opts.needs))
	if w == nil {
		notes.SetQueue(module.QueueNote{Name: q.name, Result: module.QueueFull})
		return call.Hangup(ctx, causeQueueFull)
	}
	q.describe(w, call.Caller())
	kept := false // a callback keeps the place of the caller
	defer func() {
		n := q.note(ctx, w, kept)
		notes.SetQueue(n)
		q.addOutcome(n)
		if !kept {
			q.leave(w)
		}
	}()
	if err := call.Answer(ctx); err != nil {
		return err
	}
	var keys *dtmf.Reader
	release := func() {}
	if cb := q.cfg.Callback; cb != nil {
		keys = dtmf.NewReader(ctx, call.Media())
		release = sync.OnceFunc(keys.Stop)
		defer release()
		a.say(ctx, call, cb.Prompt)
	}
	opts.stay = q.cfg.Survey.keys()
	for {
		key, err := a.wait(ctx, call, q, w, opts, keys, release)
		if errors.Is(err, errFarEnded) {
			return a.survey(ctx, call, q, w.member)
		}
		if !key {
			if w.member != "" && q.cfg.Survey.sms() {
				a.startSMSSurvey(ctx, call, q, w.member)
			}
			return err
		}
		if target := q.cfg.Callback.target(call.Caller()); target != "" {
			kept = true
			return a.startCallback(ctx, call, q, w, opts, target)
		}
		a.say(ctx, call, callbackNoNumber)
	}
}

// wait plays music to a caller in a queue and rings the members until
// one answers, and connects the caller to it. A queue with a callback
// also stops when the caller presses the callback key; then key is
// true and err is nil.
//
//   - keys: the keys of the caller; nil for none.
//   - release: stops keys before the bridge reads the media of the
//     call.
func (a *App) wait(ctx context.Context, call module.Call, q *queue, w *waiter, opts options, keys *dtmf.Reader, release func()) (key bool, err error) {
	var keyc <-chan byte
	if keys != nil {
		keyc = keys.Keys()
	}
	// The music plays until a member answers.
	hctx, stopHold := context.WithCancel(ctx)
	held := make(chan struct{})
	go func() {
		defer close(held)
		a.holdQueue(hctx, call, q, w, opts)
	}()
	defer func() {
		stopHold()
		<-held
	}()

	var deadline <-chan time.Time
	limit := opts.wait
	if limit == 0 {
		limit = time.Duration(q.cfg.Wait) * time.Second
	}
	if limit > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		deadline = t.C
	}
	recheck := time.NewTicker(time.Second) // for the end of a wrap-up time
	defer recheck.Stop()
	for {
		ms, empty, wake := q.take(w)
		if empty {
			release()
			return false, a.queueExit(ctx, call, q, opts)
		}
		if ms != nil {
			targets := make([]string, len(ms))
			for i, m := range ms {
				targets[i] = m.target
			}
			p, _ := a.ring(ctx, call, targets, opts)
			target := ""
			if lp, ok := p.(legPeer); ok {
				target = lp.target
			}
			m := q.untake(w, ms, target)
			if ctx.Err() != nil {
				if p != nil {
					p.side().end(ctx)
				}
				return false, nil // the caller hung up
			}
			if p != nil {
				q.leave(w)
				stopHold()
				<-held
				release()
				w.took = q.now() // a member, or a phone that picked up
				if m != nil {
					w.member = m.target
					defer q.done(m)
				}
				return false, a.connect(ctx, newSide(call, nil), p.side(), opts)
			}
			// No member answered: wait before the next try.
			select {
			case <-ctx.Done():
				return false, nil
			case <-deadline:
				release()
				return false, a.queueExit(ctx, call, q, opts)
			case k := <-keyc:
				if string(k) == q.cfg.Callback.Key {
					return true, nil
				}
			case <-time.After(q.retryIn):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return false, nil
		case <-deadline:
			release()
			return false, a.queueExit(ctx, call, q, opts)
		case k := <-keyc:
			if string(k) == q.cfg.Callback.Key {
				return true, nil
			}
		case <-wake:
		case <-recheck.C:
		}
	}
}

// queueExit sends a caller out of the queue: to the exit number of the
// route or of the queue, or it hangs up with "no answer".
func (a *App) queueExit(ctx context.Context, call module.Call, q *queue, opts options) error {
	if opts.exit != "" {
		return &module.Goto{Exten: opts.exit}
	}
	if q.cfg.Exit != "" {
		return &module.Goto{Exten: q.cfg.Exit}
	}
	return call.Hangup(ctx, causeNoAnswer)
}

// logoutAll logs the caller out of all queues where it logged in as an
// agent (feature code *46). Two beeps tell "logged out". A member of
// the configuration stays.
func (a *App) logoutAll(ctx context.Context, call module.Call) error {
	user := call.Caller().User
	if user == "" {
		return call.Hangup(ctx, causeRejected)
	}
	target, out := "sip:"+user, 0
	for _, q := range a.queues {
		q.mu.Lock()
		if i := slices.IndexFunc(q.members, func(m *qmember) bool { return m.target == target }); i >= 0 && q.members[i].dynamic {
			q.drop(i)
			q.signal()
			out++
		}
		q.mu.Unlock()
	}
	a.log.Info("dial: queue agent logged out of all queues", "user", user, "queues", out)
	return a.agentTone(ctx, call, false)
}

// agent logs the caller in or out as a dynamic member of a queue.
// Three short tones tell "logged in", two beeps tell "logged out".
func (a *App) agent(ctx context.Context, call module.Call, q *queue) error {
	user := call.Caller().User
	if user == "" {
		return call.Hangup(ctx, causeRejected)
	}
	in := q.toggle("sip:" + user)
	a.log.Info("dial: queue agent", "queue", q.name, "user", user, "in", in)
	return a.agentTone(ctx, call, in)
}

// agentTone answers the call, plays three short tones for "logged in"
// or two beeps for "logged out", and hangs up.
func (a *App) agentTone(ctx context.Context, call module.Call, in bool) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	t := tone.Beep
	t.Count = 2
	if in {
		t = tone.Accept
	}
	if err := tone.NewPlayer(call.Media()).Play(ctx, t.Source(), 0); err != nil {
		return err
	}
	return call.Hangup(ctx, 16)
}
