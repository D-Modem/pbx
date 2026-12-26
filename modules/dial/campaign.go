package dial

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/amd"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// CampaignConfig is an outbound campaign of a queue: D-PBX calls a list
// of numbers, and gives each person that answers to the next free
// member of the queue. The callers that wait in the queue come first:
// D-PBX calls only when members are free for them.
type CampaignConfig struct {
	// Queue is the queue whose members take the calls. It is necessary.
	Queue string `json:"queue"`
	// Caller is the user that the calls come from, for the toll policy.
	// It is necessary.
	Caller string `json:"caller"`
	// From is the caller ID to send; default Caller.
	From string `json:"from"`
	// Target is the dial target. "{number}" is the number to call;
	// default "sip:{number}".
	Target string `json:"target"`
	// Ratio is the calls for each free member. 1 (the default) is a
	// progressive dialer: nobody waits for a member. More than 1 is a
	// predictive dialer: the members wait less, but a person that
	// answers can wait for a member. At most 3.
	Ratio float64 `json:"ratio"`
	// Lines is the most calls of the campaign at one time; default 10.
	Lines int `json:"lines"`
	// Ring is the seconds that a number rings; default 30.
	Ring int `json:"ring"`
	// Tries is how many times D-PBX calls a number that does not
	// answer or is busy; default 3.
	Tries int `json:"tries"`
	// Retry is the minutes between two tries of a number; default 10.
	Retry int `json:"retry"`
	// Wait is the longest time in seconds that a person who answered
	// waits for a member; default 10. Then D-PBX hangs up, and the
	// number is "abandoned".
	Wait int `json:"wait"`
	// Hours are the times of the day for calls, for example
	// "09:00-20:00". Empty: any time.
	Hours string `json:"hours"`
	// Zone is the time zone of Hours (IANA name); default the zone of
	// the server.
	Zone string `json:"zone"`
	// Greeting is said to the person that answers, before the member;
	// empty for none.
	Greeting string `json:"greeting"`
	// AMD turns on answering machine detection: a machine does not go
	// to a member. It gets the message of AMD after its beep, and the
	// number gets the state "machine". nil: off.
	AMD *amd.Options `json:"amd"`
}

// The states of a number of a campaign.
const (
	NumberPending   = "pending"   // waits for its next try
	NumberCalling   = "calling"   // rings, or waits for a member
	NumberConnected = "connected" // a member took the call
	NumberAbandoned = "abandoned" // answered, but no member took the call
	NumberFailed    = "failed"    // no more tries
	NumberBlocked   = "blocked"   // on the do-not-call list
	NumberMachine   = "machine"   // an answering machine answered
)

// Number is one number of a campaign and its result.
type Number struct {
	Number string    `json:"number"`
	State  string    `json:"state"`
	Tries  int       `json:"tries"`
	Cause  int       `json:"cause,omitempty"` // the Q.850 cause of the last failed try
	Agent  string    `json:"agent,omitempty"` // the member that took the call
	Next   time.Time `json:"next,omitzero"`   // the time of the next try, for a pending number
	Ended  time.Time `json:"ended,omitzero"`  // the end of the last try

	idx int // the index in campaign.numbers
}

// CampaignStatus is the state of one campaign, for the control API and
// the GUI.
type CampaignStatus struct {
	Name      string `json:"name"`
	Queue     string `json:"queue"`
	Running   bool   `json:"running"`
	Pending   int    `json:"pending"`
	Calling   int    `json:"calling"`
	Connected int    `json:"connected"`
	Abandoned int    `json:"abandoned"`
	Failed    int    `json:"failed"`
	Blocked   int    `json:"blocked"`
	Machine   int    `json:"machine"`
}

// Errors of the campaign functions.
var (
	ErrNoCampaign = errors.New("app.queue: unknown campaign")
	errBadNumber  = errors.New("app.queue: a number has characters that are not digits")
)

// causeFinal are the causes that end the tries of a number at once:
// the number does not exist or is not correct.
var causeFinal = []int{1, 3, 22, 28}

// campaign is the state of one campaign.
type campaign struct {
	name   string
	cfg    CampaignConfig
	q      *queue
	dnc    *doNotCall // shared by all campaigns
	window [2]int     // the minutes of the day of Hours; [0, 1440] for any time
	loc    *time.Location

	mu      sync.Mutex
	numbers []*Number
	from    int // no number before this index is pending
	running bool
	calling int           // the numbers in state calling
	changed chan struct{} // closed and replaced at each change

	now func() time.Time // tests change it
}

// validate checks a campaign and sets the defaults.
func (c *CampaignConfig) validate(queues map[string]*queue) error {
	if _, ok := queues[c.Queue]; !ok {
		return fmt.Errorf("queue %q does not exist", c.Queue)
	}
	if c.Caller == "" {
		return errors.New(`"caller" is necessary`)
	}
	if c.From == "" {
		c.From = c.Caller
	}
	if c.Target == "" {
		c.Target = "sip:{number}"
	}
	if !strings.Contains(c.Target, "{number}") {
		return errors.New(`the target has no "{number}"`)
	}
	if c.Ratio == 0 {
		c.Ratio = 1
	}
	if c.Ratio < 1 || c.Ratio > 3 {
		return errors.New("the ratio is not from 1 to 3")
	}
	for _, v := range []struct {
		p   *int
		def int
	}{{&c.Lines, 10}, {&c.Ring, 30}, {&c.Tries, 3}, {&c.Retry, 10}, {&c.Wait, 10}} {
		if *v.p < 0 {
			return errors.New("a negative number")
		}
		if *v.p == 0 {
			*v.p = v.def
		}
	}
	if c.AMD != nil {
		return c.AMD.Validate()
	}
	return nil
}

// parseHours reads "HH:MM-HH:MM" as minutes of the day. Empty is the
// full day.
func parseHours(s string) ([2]int, error) {
	if s == "" {
		return [2]int{0, 24 * 60}, nil
	}
	var w [2]int
	from, to, ok := strings.Cut(s, "-")
	for i, part := range []string{from, to} {
		t, err := time.Parse("15:04", strings.TrimSpace(part))
		if !ok || err != nil {
			return w, fmt.Errorf("hours %q are not HH:MM-HH:MM", s)
		}
		w[i] = t.Hour()*60 + t.Minute()
	}
	if w[0] >= w[1] {
		return w, fmt.Errorf("hours %q: the start is not before the end", s)
	}
	return w, nil
}

// provisionCampaigns checks the campaigns of the configuration and
// makes their state. They do not run until Start.
func (a *App) provisionCampaigns() error {
	a.campaigns = map[string]*campaign{}
	if len(a.cfg.Campaigns) == 0 {
		return nil
	}
	dnc, err := newDoNotCall(a.cfg.DoNotCall)
	if err != nil {
		return fmt.Errorf("app.queue: %w", err)
	}
	for name, cfg := range a.cfg.Campaigns {
		if err := cfg.validate(a.queues); err != nil {
			return fmt.Errorf("app.queue: campaign %q: %w", name, err)
		}
		w, err := parseHours(cfg.Hours)
		if err != nil {
			return fmt.Errorf("app.queue: campaign %q: %w", name, err)
		}
		loc := time.Local
		if cfg.Zone != "" {
			if loc, err = time.LoadLocation(cfg.Zone); err != nil {
				return fmt.Errorf("app.queue: campaign %q: zone: %w", name, err)
			}
		}
		a.campaigns[name] = &campaign{name: name, cfg: cfg, q: a.queues[cfg.Queue], dnc: dnc, window: w, loc: loc,
			changed: make(chan struct{}), now: time.Now}
	}
	if len(a.campaigns) > 0 {
		ctx, stop := context.WithCancel(context.Background())
		a.stopCampaigns = stop
		for _, c := range a.campaigns {
			a.running.Go(func() { a.pace(ctx, c) })
		}
	}
	return nil
}

// Close stops the campaigns, the pages and the camp-on calls, and waits
// for them. A number of a campaign that rings now stops ringing; a call
// that a person answered goes on.
func (a *App) Close() error {
	if a.stopCampaigns != nil {
		a.stopCampaigns()
	}
	if a.stopBase != nil {
		a.stopBase()
	}
	a.running.Wait()
	return nil
}

// signal wakes the pacer of the campaign. The caller holds c.mu.
func (c *campaign) signal() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// open tells if the time is in the hours of the campaign.
func (c *campaign) open(t time.Time) bool {
	t = t.In(c.loc)
	m := t.Hour()*60 + t.Minute()
	return m >= c.window[0] && m < c.window[1]
}

// claim lets take select calls for the room in the queue, and counts
// them as ringing. The room is the free members, less the callers that
// wait for a member, times ratio, less the campaign calls that ring
// now. The lock makes two campaigns of one queue share the room.
//
//   - take: gets the room and returns the calls that it starts.
func (q *queue) claim(ratio float64, take func(room int) int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.free(nil))
	for _, w := range q.waiting {
		if !w.ringing {
			n--
		}
	}
	room := 0
	if n > 0 {
		room = int(float64(n)*ratio) - q.dialing
	}
	q.dialing += take(room)
}

// addDialing changes the count of the campaign calls that ring now.
func (q *queue) addDialing(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.dialing += n
	q.signal()
}

// joinOutbound puts a person that answered a campaign call at the end
// of the queue. The length limit of the queue does not apply: D-PBX
// made the call.
func (q *queue) joinOutbound() *waiter {
	q.mu.Lock()
	defer q.mu.Unlock()
	w := &waiter{since: q.now()}
	q.waiting = append(q.waiting, w)
	return w
}

// next selects the numbers to call now, and marks them calling. The
// caller holds c.q.mu.
func (c *campaign) next(room int) []*Number {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	n := min(room, c.cfg.Lines-c.calling)
	if !c.running || n <= 0 || !c.open(now) {
		return nil
	}
	var out []*Number
	// Skip the numbers at the start that are done, so that a long list
	// costs little when most of it is done.
	for c.from < len(c.numbers) && c.numbers[c.from].State != NumberPending {
		c.from++
	}
	for _, x := range c.numbers[c.from:] {
		if len(out) == n {
			break
		}
		if x.State == NumberPending && !x.Next.After(now) {
			// The list can change after the number was added.
			if c.dnc.blocked(x.Number) {
				x.State = NumberBlocked
				continue
			}
			x.State, x.Next = NumberCalling, time.Time{}
			x.Tries++
			out = append(out, x)
		}
	}
	c.calling += len(out)
	return out
}

// pace starts the calls of a campaign when members are free, until ctx
// ends.
func (a *App) pace(ctx context.Context, c *campaign) {
	tick := time.NewTicker(time.Second) // for retries, wrap-up times and the hours
	defer tick.Stop()
	for {
		c.q.mu.Lock()
		qwake := c.q.changed
		c.q.mu.Unlock()
		c.mu.Lock()
		cwake := c.changed
		c.mu.Unlock()
		var calls []*Number
		c.q.claim(c.cfg.Ratio, func(room int) int {
			calls = c.next(room)
			return len(calls)
		})
		// A call that a member took goes on after Close, as the
		// queue callback does: a reload does not wait for it.
		for _, n := range calls {
			go a.campaignCall(ctx, c, n)
		}
		select {
		case <-ctx.Done():
			return
		case <-qwake:
		case <-cwake:
		case <-tick.C:
		}
	}
}

// campaignCall makes one try of a number: it calls the number, and
// gives the person that answers to the queue.
func (a *App) campaignCall(ctx context.Context, c *campaign, n *Number) {
	cfg := c.cfg
	caller := guard.Caller{Authenticated: true, User: cfg.Caller}
	target := strings.ReplaceAll(cfg.Target, "{number}", n.Number)
	rctx, stop := context.WithTimeout(ctx, time.Duration(cfg.Ring)*time.Second)
	leg, err := a.sw.Dial(rctx, target, module.DialOptions{Caller: caller, From: cfg.From,
		Formats: []media.Format{media.G711u20, media.G711a20}, Mode: media.ModeVoice})
	stop()
	if err != nil {
		c.q.addDialing(-1)
		cause := causeNoAnswer
		if de, ok := errors.AsType[*module.DialError](err); ok {
			cause = de.Cause
		}
		c.finish(n, "", cause)
		a.log.Info("dial: campaign call not answered", "campaign", c.name, "number", n.Number, "try", n.Tries, "cause", cause)
		return
	}
	if cfg.AMD != nil && a.screenMachine(ctx, leg, *cfg.AMD, n.Number) {
		c.q.addDialing(-1)
		leg.Hangup(context.WithoutCancel(ctx), 16)
		c.finishMachine(n)
		return
	}
	// The waiter joins before the count drops, so that the pacer never
	// sees a free member for this person.
	w := c.q.joinOutbound()
	c.q.addDialing(-1)
	defer c.q.leave(w)
	opts, _ := parseOptions(nil, c.q.ringTime)
	opts.class, opts.wait = c.q.cfg.Music, time.Duration(cfg.Wait)*time.Second
	member := a.inQueue(context.WithoutCancel(ctx), c.q, w, opts, leg, caller, cfg.Greeting)
	c.finish(n, member, 0)
	a.log.Info("dial: campaign call", "campaign", c.name, "number", n.Number, "agent", member)
}

// finish records the end of a try.
//
//   - member: the member that took the call; empty for none.
//   - cause: the cause of a call that nobody answered; 0 if the person
//     answered.
func (c *campaign) finish(n *Number, member string, cause int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.signal()
	c.calling--
	n.Ended = c.now()
	switch {
	case member != "":
		n.State, n.Agent = NumberConnected, member
	case cause == 0:
		n.State = NumberAbandoned
	case n.Tries >= c.cfg.Tries || slices.Contains(causeFinal, cause):
		n.State, n.Cause = NumberFailed, cause
	default:
		n.State, n.Cause = NumberPending, cause
		n.Next = n.Ended.Add(time.Duration(c.cfg.Retry) * time.Minute)
		c.from = min(c.from, n.idx)
	}
}

// finishMachine records a try that an answering machine answered. A
// machine ends the tries of the number.
func (c *campaign) finishMachine(n *Number) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.signal()
	c.calling--
	n.Ended, n.State = c.now(), NumberMachine
}

// campaign returns the campaign called name.
func (a *App) campaign(name string) (*campaign, error) {
	c, ok := a.campaigns[name]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrNoCampaign, name)
	}
	return c, nil
}

// AddNumbers adds numbers to a campaign. A number that the campaign has
// already stays once.
//
//   - numbers: the numbers, digits with an optional "+" first.
//
// It returns the count of the new numbers.
func (a *App) AddNumbers(name string, numbers []string) (int, error) {
	c, err := a.campaign(name)
	if err != nil {
		return 0, err
	}
	for _, n := range numbers {
		if d := strings.TrimPrefix(n, "+"); d == "" || len(n) > 32 || strings.Trim(d, "0123456789") != "" {
			return 0, fmt.Errorf("%w: %q", errBadNumber, n)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	have := make(map[string]bool, len(c.numbers))
	for _, x := range c.numbers {
		have[x.Number] = true
	}
	added := 0
	for _, n := range numbers {
		if !have[n] {
			have[n] = true
			state := NumberPending
			if c.dnc.blocked(n) {
				state = NumberBlocked
			}
			c.numbers = append(c.numbers, &Number{Number: n, State: state, idx: len(c.numbers)})
			added++
		}
	}
	c.signal()
	return added, nil
}

// SetCampaign starts or stops a campaign. A stop lets the calls that
// ring now go on.
func (a *App) SetCampaign(name string, run bool) error {
	c, err := a.campaign(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running = run
	c.signal()
	return nil
}

// ClearNumbers removes the numbers that are not calling now from a
// campaign.
func (a *App) ClearNumbers(name string) error {
	c, err := a.campaign(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.numbers = slices.DeleteFunc(c.numbers, func(n *Number) bool { return n.State != NumberCalling })
	for i, n := range c.numbers {
		n.idx = i
	}
	c.from = 0
	return nil
}

// Numbers returns a copy of the numbers of a campaign and their
// results, in the order that they were added.
func (a *App) Numbers(name string) ([]Number, error) {
	c, err := a.campaign(name)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Number, len(c.numbers))
	for i, n := range c.numbers {
		out[i] = *n
	}
	return out, nil
}

// Campaigns returns the state of the campaigns, sorted by name.
func (a *App) Campaigns() []CampaignStatus {
	out := make([]CampaignStatus, 0, len(a.campaigns))
	for _, c := range a.campaigns {
		c.mu.Lock()
		s := CampaignStatus{Name: c.name, Queue: c.cfg.Queue, Running: c.running}
		for _, n := range c.numbers {
			switch n.State {
			case NumberPending:
				s.Pending++
			case NumberCalling:
				s.Calling++
			case NumberConnected:
				s.Connected++
			case NumberAbandoned:
				s.Abandoned++
			case NumberFailed:
				s.Failed++
			case NumberBlocked:
				s.Blocked++
			case NumberMachine:
				s.Machine++
			}
		}
		c.mu.Unlock()
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y CampaignStatus) int { return strings.Compare(x.Name, y.Name) })
	return out
}
