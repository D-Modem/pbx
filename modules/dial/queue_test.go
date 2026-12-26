package dial

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// setupQueue loads app.queue with one queue "q" of a configuration.
// The ring and retry times are short.
func setupQueue(t *testing.T, qc QueueConfig, targets map[string]behaviour) (*App, *queue, *fakeChannel) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: targets}
	sw.AddChannel(ch)
	raw, _ := json.Marshal(Config{Queues: map[string]QueueConfig{"q": qc}})
	m, err := module.Load("app.queue", sw.Host("app.queue", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	q := a.queues["q"]
	q.ringTime, q.retryIn = 200*time.Millisecond, 50*time.Millisecond
	return a, q, ch
}

// waitFor waits until cond is true, or fails after 2 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", what)
}

// drainCall reads the music of a waiting call, so that the hold
// player does not stop.
func drainCall(c *testCall) {
	go func() {
		for {
			f, err := c.pipe.ReadFrame(context.Background())
			if err != nil {
				return
			}
			f.Release()
		}
	}()
}

// TestQueueRingAll checks that the member that answers gets the call,
// and that the status counts the call.
func TestQueueRingAll(t *testing.T) {
	leg := newLeg("202")
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201", "sip:202"}}, map[string]behaviour{
		"sip:201": answerAfter(time.Hour, newLeg("201")),
		"sip:202": answerAfter(20*time.Millisecond, leg),
	})
	call := newCall()
	done := run(a, call, "q", "nocn")
	waitAnswer(t, call)
	waitFor(t, "busy member", func() bool { s := a.Queues()[0]; return s.Members[1].Busy && s.Waiting == 0 })
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	s := a.Queues()[0]
	if s.Members[1].Calls != 1 || s.Members[1].Busy || s.Members[0].Calls != 0 {
		t.Fatalf("status %+v", s)
	}
}

// TestQueueOrder checks that the second caller waits until the only
// member is free, and that a member that does not answer rings again
// after the retry time.
func TestQueueOrder(t *testing.T) {
	first, second := newLeg("a"), newLeg("b")
	legs := make(chan *fakeLeg, 2)
	legs <- first
	legs <- second
	a, q, ch := setupQueue(t, QueueConfig{Members: []string{"sip:201"}}, map[string]behaviour{
		"sip:201": func(ctx context.Context) (module.Leg, error) { return <-legs, nil },
	})
	c1, c2 := newCall(), newCall()
	d1 := run(a, c1, "q", "nocn")
	waitAnswer(t, c1)
	waitFor(t, "first bridge", func() bool { return a.Queues()[0].Members[0].Busy })
	d2 := run(a, c2, "q", "nocn")
	drainCall(c2)
	waitFor(t, "second caller waits", func() bool { return a.Queues()[0].Waiting == 1 })
	time.Sleep(100 * time.Millisecond)
	ch.mu.Lock()
	n := len(ch.dialled)
	ch.mu.Unlock()
	if n != 1 {
		t.Fatalf("the busy member rang %d times", n)
	}
	first.drop()
	if err := wait(t, d1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second bridge", func() bool { s := a.Queues()[0]; return s.Waiting == 0 && s.Members[0].Busy })
	second.drop()
	if err := wait(t, d2); err != nil {
		t.Fatal(err)
	}
	if q.members[0].calls != 2 {
		t.Fatalf("calls %d, want 2", q.members[0].calls)
	}
}

// TestQueueExit checks the wait limit, a queue with no members, a full
// queue, and the agent log-in.
func TestQueueExit(t *testing.T) {
	a, q, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"}, Wait: 1, Exit: "0", MaxLen: 1},
		map[string]behaviour{"sip:201": fails(17)})

	c1 := newCall()
	d1 := run(a, c1, "q")
	drainCall(c1)
	waitFor(t, "waiting caller", func() bool { return a.Queues()[0].Waiting == 1 })
	c2 := newCall()
	if err := wait(t, run(a, c2, "q")); err != nil || c2.Cause != causeQueueFull {
		t.Fatalf("full queue: %v, cause %d", err, c2.Cause)
	}
	select {
	case err := <-d1:
		if g, ok := errors.AsType[*module.Goto](err); !ok || g.Exten != "0" {
			t.Fatalf("wait over: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the wait limit does not end the wait")
	}

	// A member logs in and out with the agent argument. A static
	// member stays.
	agent := newCall()
	agent.Call.From = &guard.Caller{Authenticated: true, User: "205"}
	drainCall(agent)
	if err := wait(t, run(a, agent, "q", "agent")); err != nil {
		t.Fatal(err)
	}
	if len(q.members) != 2 || !q.members[1].dynamic {
		t.Fatalf("members after log-in: %d", len(q.members))
	}
	if q.toggle("sip:205") || !q.toggle("sip:201") || len(q.members) != 1 {
		t.Fatal("log-out of a dynamic member, or no log-out of a static member")
	}

	// *46 logs the agent out of all queues; the static member stays.
	q.toggle("sip:205")
	out := newCall()
	out.Call.From = &guard.Caller{Authenticated: true, User: "205"}
	drainCall(out)
	if err := wait(t, run(a, out, "logout")); err != nil {
		t.Fatal(err)
	}
	if len(q.members) != 1 || q.members[0].target != "sip:201" {
		t.Fatalf("members after the log-out of all queues: %d", len(q.members))
	}

	// No members: the caller goes to the exit at once.
	q.mu.Lock()
	q.members = nil
	q.mu.Unlock()
	c3 := newCall()
	if g, ok := errors.AsType[*module.Goto](wait(t, run(a, c3, "q"))); !ok || g.Exten != "0" {
		t.Fatal("an empty queue does not go to the exit")
	}
}

// TestStrategies checks which free members each strategy rings.
func TestStrategies(t *testing.T) {
	now := time.Now()
	ms := []*qmember{
		{target: "a", index: 0, calls: 5, lastEnd: now.Add(-time.Minute)},
		{target: "b", index: 1, calls: 1, lastEnd: now},
		{target: "c", index: 2, calls: 3, lastEnd: now.Add(-time.Hour)},
	}
	q := &queue{last: 0}
	for name, want := range map[string]string{"ringall": "abc", "linear": "a", "roundrobin": "b", "leastrecent": "c", "fewest": "b"} {
		got := ""
		for _, m := range strategies[name](q, nil, ms) {
			got += m.target
		}
		if got != want {
			t.Errorf("%s rings %q, want %q", name, got, want)
		}
	}
	q.last = 2
	if got := strategies["roundrobin"](q, nil, ms)[0].target; got != "a" {
		t.Errorf("roundrobin after the last member rings %q", got)
	}
	if len(strategies["random"](q, nil, ms)) != 1 {
		t.Error("random rings more than one member")
	}
}

// TestQueueConfig checks the errors of the configuration.
func TestQueueConfig(t *testing.T) {
	for _, qc := range []QueueConfig{{Strategy: "loudest"}, {Wait: -1}} {
		sw := core.NewSwitch(slog.New(slog.DiscardHandler))
		raw, _ := json.Marshal(Config{Queues: map[string]QueueConfig{"q": qc}})
		if _, err := module.Load("app.queue", sw.Host("app.queue", func(v any) error { return json.Unmarshal(raw, v) })); err == nil {
			t.Errorf("no error for %+v", qc)
		}
	}
}

// TestSetAgent logs an agent in and out from the GUI, and checks that
// a member of the configuration stays.
func TestSetAgent(t *testing.T) {
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"}}, nil)
	targets := func() []string {
		var out []string
		for _, m := range a.Queues()[0].Members {
			out = append(out, m.Target)
		}
		return out
	}
	if err := a.SetAgent("q", "sip:202", true); err != nil || !slices.Equal(targets(), []string{"sip:201", "sip:202"}) {
		t.Fatalf("log in: %v %v", err, targets())
	}
	if err := a.SetAgent("q", "sip:202", true); err != nil || len(targets()) != 2 {
		t.Errorf("a second log-in must change nothing: %v %v", err, targets())
	}
	if err := a.SetAgent("q", "sip:201", false); !errors.Is(err, ErrStaticMember) {
		t.Errorf("static member: %v", err)
	}
	if err := a.SetAgent("q", "sip:202", false); err != nil || !slices.Equal(targets(), []string{"sip:201"}) {
		t.Errorf("log out: %v %v", err, targets())
	}
	if err := a.SetAgent("nope", "sip:202", true); !errors.Is(err, errNoQueue) {
		t.Errorf("unknown queue: %v", err)
	}
}

// BenchmarkQueueTake measures one try of the first caller in a queue
// of 50 members with the leastrecent strategy: select and free.
func BenchmarkQueueTake(b *testing.B) {
	q := &queue{pick: strategies["leastrecent"], changed: make(chan struct{}), last: -1, now: time.Now}
	for i := range 50 {
		q.add("sip:"+string(rune('a'+i)), false)
	}
	w := q.join(0, nil)
	b.ReportAllocs()
	for b.Loop() {
		ms, _, _ := q.take(w)
		q.untake(w, ms, "")
	}
}

// TestQueueCallback checks that a caller who presses the callback key
// is hung up, keeps the place, is called back when the member is free,
// and is connected to the member.
func TestQueueCallback(t *testing.T) {
	member, back := newLeg("member"), newLeg("back")
	legs := make(chan *fakeLeg, 1)
	a, q, ch := setupQueue(t, QueueConfig{Members: []string{"sip:201"}, Callback: &CallbackConfig{Caller: "queue"}}, map[string]behaviour{
		"sip:201": func(ctx context.Context) (module.Leg, error) {
			select {
			case l := <-legs:
				return l, nil
			case <-ctx.Done():
				return nil, &module.DialError{Cause: 18, Text: "no answer"}
			}
		},
		"sip:+15551234567@pstn": answerAfter(0, back),
	})
	call := newCall()
	call.From = &guard.Caller{User: "+15551234567", Trunk: "pstn"}
	done := run(a, call, "q", "nocn")
	waitAnswer(t, call)
	key(call.pipe, '1', 1)
	if err := wait(t, done); err != nil || call.Cause != 16 {
		t.Fatalf("callback request: %v, cause %d", err, call.Cause)
	}
	if s := a.Queues()[0]; s.Waiting != 1 {
		t.Fatalf("the place is gone: %+v", s)
	}
	// The member answers its next ring: the callback rings first.
	legs <- member
	waitFor(t, "callback bridge", func() bool { s := a.Queues()[0]; return s.Members[0].Busy && s.Waiting == 0 })
	ch.mu.Lock()
	dialled := slices.Clone(ch.dialled)
	ch.mu.Unlock()
	if !slices.Contains(dialled, "sip:+15551234567@pstn") {
		t.Errorf("dialled %v", dialled)
	}
	member.drop()
	waitFor(t, "end", func() bool { return !a.Queues()[0].Members[0].Busy })
	waitFor(t, "back hung up", func() bool {
		select {
		case <-back.hung:
			return true
		default:
			return false
		}
	})
	if q.members[0].calls != 1 {
		t.Errorf("calls %d", q.members[0].calls)
	}
}

// TestCallbackConfig checks the defaults, the errors and the targets.
func TestCallbackConfig(t *testing.T) {
	c := CallbackConfig{Caller: "q"}
	if err := c.validate(); err != nil || c.Key != "1" || c.Tries != 3 || c.Ring != 30 || !strings.Contains(c.Prompt, "Press 1") {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, bad := range []CallbackConfig{{}, {Caller: "q", Key: "12"}, {Caller: "q", Tries: -1}} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	for _, tc := range []struct {
		cfg    CallbackConfig
		caller guard.Caller
		want   string
	}{
		{c, guard.Caller{User: "+15551234567", Trunk: "pstn"}, "sip:+15551234567@pstn"},
		{c, guard.Caller{User: "201", Authenticated: true}, "sip:201"},
		{CallbackConfig{Target: "iax:out/{number}"}, guard.Caller{User: "5551234", Trunk: "x"}, "iax:out/5551234"},
		{c, guard.Caller{User: "anonymous", Trunk: "pstn"}, ""},
		{c, guard.Caller{User: "", Trunk: "pstn"}, ""},
	} {
		if got := tc.cfg.target(tc.caller); got != tc.want {
			t.Errorf("target(%+v) = %q, want %q", tc.caller, got, tc.want)
		}
	}
}
