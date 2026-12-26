package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// setupCampaign loads app.queue with queue "q" and campaign "c". The
// ring and retry times of the queue are short.
func setupCampaign(t *testing.T, qc QueueConfig, cc CampaignConfig, targets map[string]behaviour) (*App, *fakeChannel) {
	t.Helper()
	return setupCampaignWith(t, qc, cc, "", targets)
}

// setupCampaignWith is setupCampaign with a do-not-call file.
func setupCampaignWith(t *testing.T, qc QueueConfig, cc CampaignConfig, dnc string, targets map[string]behaviour) (*App, *fakeChannel) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: targets}
	sw.AddChannel(ch)
	cc.Queue = "q"
	if cc.Caller == "" {
		cc.Caller = "sales"
	}
	raw, _ := json.Marshal(Config{Queues: map[string]QueueConfig{"q": qc}, Campaigns: map[string]CampaignConfig{"c": cc}, DoNotCall: dnc})
	m, err := module.Load("app.queue", sw.Host("app.queue", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	t.Cleanup(func() { a.Close() })
	q := a.queues["q"]
	q.mu.Lock()
	q.ringTime, q.retryIn = 200*time.Millisecond, 50*time.Millisecond
	q.mu.Unlock()
	return a, ch
}

// agentAnswers is a member that answers each call and hangs up after
// d.
func agentAnswers(d time.Duration) behaviour {
	return func(context.Context) (module.Leg, error) {
		l := newLeg("agent")
		time.AfterFunc(d, l.drop)
		return l, nil
	}
}

// ringsForever is a number that nobody answers.
func ringsForever(ctx context.Context) (module.Leg, error) {
	<-ctx.Done()
	return nil, &module.DialError{Cause: 18, Text: "no answer"}
}

// status returns the state of campaign "c".
func status(a *App) CampaignStatus { return a.Campaigns()[0] }

// TestCampaign calls three numbers: one answers and gets a member, one
// is busy, and one does not exist.
func TestCampaign(t *testing.T) {
	a, ch := setupCampaign(t, QueueConfig{Members: []string{"sip:201", "sip:202"}}, CampaignConfig{Tries: 1}, map[string]behaviour{
		"sip:201":   agentAnswers(100 * time.Millisecond),
		"sip:202":   agentAnswers(100 * time.Millisecond),
		"sip:+1001": answerAfter(0, newLeg("person")),
		"sip:+1002": fails(17),
		"sip:+1003": fails(1),
	})
	if n, err := a.AddNumbers("c", []string{"+1001", "+1002", "+1003", "+1001"}); err != nil || n != 3 {
		t.Fatalf("added %d, %v", n, err)
	}
	time.Sleep(100 * time.Millisecond)
	if s := status(a); s.Pending != 3 {
		t.Fatalf("a stopped campaign called: %+v", s)
	}
	if err := a.SetCampaign("c", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "results", func() bool { s := status(a); return s.Connected == 1 && s.Failed == 2 })
	nums, _ := a.Numbers("c")
	want := map[string]Number{
		"+1001": {State: NumberConnected, Tries: 1},
		"+1002": {State: NumberFailed, Tries: 1, Cause: 17},
		"+1003": {State: NumberFailed, Tries: 1, Cause: 1},
	}
	for _, n := range nums {
		w := want[n.Number]
		if n.State != w.State || n.Tries != w.Tries || n.Cause != w.Cause || (n.State == NumberConnected) != (n.Agent != "") {
			t.Errorf("%+v, want %+v", n, w)
		}
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.dialled) < 4 {
		t.Errorf("dialled %v", ch.dialled)
	}
	if _, err := a.AddNumbers("c", []string{"12a"}); err == nil {
		t.Error("no error for a bad number")
	}
	if err := a.SetCampaign("x", true); err == nil {
		t.Error("no error for an unknown campaign")
	}
}

// TestCampaignPacing checks the count of the calls: one for each free
// member with ratio 1, two with ratio 2, none when a caller waits, and
// the retry of a number that does not answer.
func TestCampaignPacing(t *testing.T) {
	for _, tc := range []struct {
		ratio float64
		want  int
	}{{1, 1}, {2, 2}} {
		targets := map[string]behaviour{}
		var numbers []string
		for _, n := range []string{"1", "2", "3", "4"} {
			targets["sip:"+n] = ringsForever
			numbers = append(numbers, n)
		}
		a, _ := setupCampaign(t, QueueConfig{Members: []string{"sip:201"}}, CampaignConfig{Ratio: tc.ratio, Ring: 1}, targets)
		a.AddNumbers("c", numbers)
		a.SetCampaign("c", true)
		waitFor(t, "calls", func() bool { return status(a).Calling == tc.want })
		time.Sleep(200 * time.Millisecond)
		if s := status(a); s.Calling != tc.want {
			t.Errorf("ratio %v: %+v", tc.ratio, s)
		}
		// A stop lets the calls end. The numbers that rang for 1 s wait
		// 10 minutes for the next try.
		a.SetCampaign("c", false)
		waitFor(t, "end of the calls", func() bool { return status(a).Calling == 0 })
		tried := 0
		for _, n := range must(a.Numbers("c")) {
			if n.Tries == 1 {
				tried++
				if n.State != NumberPending || n.Cause != 18 || n.Next.Before(time.Now().Add(9*time.Minute)) {
					t.Errorf("%+v", n)
				}
			}
		}
		if tried != tc.want {
			t.Errorf("ratio %v: %d numbers tried", tc.ratio, tried)
		}
	}

	// A caller waits in the queue: the campaign does not call.
	a, _ := setupCampaign(t, QueueConfig{Members: []string{"sip:201"}}, CampaignConfig{}, map[string]behaviour{"sip:1": ringsForever})
	q := a.queues["q"]
	w := q.join(0, nil)
	a.AddNumbers("c", []string{"1"})
	a.SetCampaign("c", true)
	time.Sleep(200 * time.Millisecond)
	if s := status(a); s.Calling != 0 {
		t.Errorf("called with a caller in the queue: %+v", s)
	}
	q.leave(w)
	waitFor(t, "call after the caller left", func() bool { return status(a).Calling == 1 })
}

// TestCampaignAbandon checks a person that answers when no member
// answers: after the wait, D-PBX hangs up.
func TestCampaignAbandon(t *testing.T) {
	person := newLeg("person")
	a, _ := setupCampaign(t, QueueConfig{Members: []string{"sip:201"}}, CampaignConfig{Wait: 1}, map[string]behaviour{
		"sip:201": fails(18),
		"sip:1":   answerAfter(0, person),
	})
	a.AddNumbers("c", []string{"1"})
	a.SetCampaign("c", true)
	waitFor(t, "abandoned", func() bool { return status(a).Abandoned == 1 })
	select {
	case <-person.hung:
	case <-time.After(time.Second):
		t.Error("the person was not hung up")
	}
	if q := a.Queues()[0]; q.Waiting != 0 {
		t.Errorf("the person still waits: %+v", q)
	}
}

// TestDoNotCall checks that a campaign does not call a number of the
// do-not-call file, also one that the file gets after the add.
func TestDoNotCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dnc.txt")
	os.WriteFile(path, []byte("# the list\n+1 (555) 000-0001\n"), 0o644)
	a, ch := setupCampaignWith(t, QueueConfig{Members: []string{"sip:201"}}, CampaignConfig{}, path, map[string]behaviour{})
	if n, _ := a.AddNumbers("c", []string{"+15550000001", "+15550000002"}); n != 2 {
		t.Fatalf("added %d", n)
	}
	if s := status(a); s.Blocked != 1 || s.Pending != 1 {
		t.Fatalf("%+v", s)
	}
	// The file changes: the list reads it at the next check.
	os.WriteFile(path, []byte("15550000001\n15550000002\n"), 0o644)
	future := time.Now().Add(time.Hour)
	os.Chtimes(path, future, future)
	c := a.campaigns["c"]
	c.dnc.mu.Lock()
	c.dnc.checked = time.Time{}
	c.dnc.mu.Unlock()
	a.SetCampaign("c", true)
	waitFor(t, "blocked", func() bool { return status(a).Blocked == 2 })
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.dialled) != 0 {
		t.Errorf("dialled %v", ch.dialled)
	}
	if _, err := newDoNotCall(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("no error for a missing file")
	}
}

// TestCampaignConfig checks the defaults, the errors and the hours.
func TestCampaignConfig(t *testing.T) {
	queues := map[string]*queue{"q": {}}
	c := CampaignConfig{Queue: "q", Caller: "sales"}
	if err := c.validate(queues); err != nil || c.Ratio != 1 || c.Lines != 10 || c.Target != "sip:{number}" || c.From != "sales" || c.Wait != 10 {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, bad := range []CampaignConfig{
		{Caller: "s"},
		{Queue: "q"},
		{Queue: "q", Caller: "s", Ratio: 4},
		{Queue: "q", Caller: "s", Ratio: 0.5},
		{Queue: "q", Caller: "s", Target: "sip:201"},
		{Queue: "q", Caller: "s", Tries: -1},
	} {
		if bad.validate(queues) == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	for _, bad := range []string{"9-20", "20:00-09:00", "09:00"} {
		if _, err := parseHours(bad); err == nil {
			t.Errorf("hours %q passed", bad)
		}
	}
	w, err := parseHours("09:00-20:30")
	if err != nil {
		t.Fatal(err)
	}
	cp := &campaign{window: w, loc: time.UTC}
	for at, want := range map[string]bool{"08:59": false, "09:00": true, "20:29": true, "20:30": false} {
		tm, _ := time.Parse("15:04", at)
		if cp.open(tm) != want {
			t.Errorf("%s: open %v", at, !want)
		}
	}
}

// must returns v and drops err, for short tests.
func must[T any](v T, _ error) T { return v }

// BenchmarkCampaignNext selects calls from a campaign of 100,000
// numbers whose first half is done: the cost of one pacer step.
func BenchmarkCampaignNext(b *testing.B) {
	c := &campaign{cfg: CampaignConfig{Lines: 10}, window: [2]int{0, 24 * 60}, loc: time.UTC, running: true,
		changed: make(chan struct{}), now: time.Now}
	for i := range 100000 {
		state := NumberPending
		if i < 50000 {
			state = NumberConnected
		}
		c.numbers = append(c.numbers, &Number{Number: "1", State: state, idx: i})
	}
	for b.Loop() {
		for _, n := range c.next(1) {
			n.State = NumberPending // put it back for the next loop
			c.from = min(c.from, n.idx)
		}
		c.calling = 0
	}
}
