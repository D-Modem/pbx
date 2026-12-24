package wakeup

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// phone is a leg that answered: the test reads what D-PBX says and
// presses keys.
type phone struct {
	m    moduletest.Duplex
	once sync.Once
	hung chan struct{}
}

func newPhone() *phone {
	return &phone{m: moduletest.Duplex{In: media.NewPipe(media.G711u20, 50), Out: media.NewPipe(media.G711u20, 30000)}, hung: make(chan struct{})}
}

func (p *phone) ID() string            { return "phone" }
func (p *phone) Media() media.Endpoint { return p.m }
func (p *phone) Hangup(context.Context, int) error {
	p.once.Do(func() { p.m.In.Close(); close(p.hung) })
	return nil
}

// press sends a key as RFC 4733 end packets.
func press(p *media.Pipe, d byte) {
	code, _ := media.EventCode(d)
	f := media.NewFrame(media.G711u20, 0)
	f.Event, f.Timestamp = true, uint32(time.Now().UnixNano())
	f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
	p.WriteFrame(context.Background(), f)
}

// channel is a "sip" channel: each Dial takes the next answer.
type channel struct {
	mu      sync.Mutex
	answers chan *phone // nil answer: no answer
	dialled []string
}

func (*channel) ModuleInfo() module.Info { return module.Info{ID: "channel.fake"} }
func (*channel) Scheme() string          { return "sip" }
func (c *channel) Dial(ctx context.Context, target string, _ module.DialOptions) (module.Leg, error) {
	c.mu.Lock()
	c.dialled = append(c.dialled, target)
	c.mu.Unlock()
	select {
	case p := <-c.answers:
		if p == nil {
			return nil, &module.DialError{Cause: 18, Text: "no answer"}
		}
		return p, nil
	case <-ctx.Done():
		return nil, &module.DialError{Cause: 18, Text: "no answer"}
	}
}

// setup loads app.wakeup with its file in a new folder.
func setup(t *testing.T, cfg Config) (*App, *channel) {
	t.Helper()
	return setupWith(t, cfg, nil)
}

// setupWith is setup with a function that prepares the switch before
// the load, for example to set a router.
func setupWith(t *testing.T, cfg Config, prepare func(*core.Switch)) (*App, *channel) {
	t.Helper()
	if cfg.File == "" {
		cfg.File = filepath.Join(t.TempDir(), "wakeup.json")
	}
	if cfg.Results == "" {
		cfg.Results = filepath.Join(filepath.Dir(cfg.File), "results.json")
	}
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &channel{answers: make(chan *phone, 4)}
	sw.AddChannel(ch)
	if prepare != nil {
		prepare(sw)
	}
	raw, _ := json.Marshal(cfg)
	m, err := module.Load("app.wakeup", sw.Host("app.wakeup", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	t.Cleanup(func() { a.Close() })
	return a, ch
}

// waitFor waits until cond is true, or fails after 3 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 300 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", what)
}

// hearing waits until D-PBX sends audio to the phone.
func hearing(t *testing.T, p *phone) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	f, err := p.m.Out.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
}

// TestSnoozeAndDaily checks a daily call that the user snoozes: a
// snooze call comes, and the daily call moves to the next day.
func TestSnoozeAndDaily(t *testing.T) {
	a, ch := setup(t, Config{})
	at := time.Now().Add(50 * time.Millisecond)
	if _, err := a.Add(Call{User: "201", At: at, Daily: true}); err != nil {
		t.Fatal(err)
	}
	p := newPhone()
	ch.answers <- p
	hearing(t, p)
	press(p.m.In, '1')
	<-p.hung
	waitFor(t, "two calls", func() bool { return len(a.Calls()) == 2 })
	calls := a.Calls()
	snooze, daily := calls[0], calls[1]
	if snooze.Daily || time.Until(snooze.At) < 8*time.Minute || time.Until(snooze.At) > 9*time.Minute {
		t.Errorf("snooze %+v", snooze)
	}
	if !daily.Daily || daily.At.Sub(at) < 23*time.Hour || daily.At.Sub(at) > 25*time.Hour {
		t.Errorf("daily %+v, set at %v", daily, at)
	}
	if ch.dialled[0] != "sip:201" {
		t.Errorf("dialled %v", ch.dialled)
	}
}

// TestNoAnswer checks a try again after no answer, the end after the
// last try, and a reminder with its own target.
func TestNoAnswer(t *testing.T) {
	a, ch := setup(t, Config{Tries: 2})
	a.Add(Call{Target: "sip:+15551234567@pstn", Text: "Take the pills.", At: time.Now()})
	ch.answers <- nil
	waitFor(t, "a try again", func() bool { c := a.Calls(); return len(c) == 1 && c[0].Tries == 1 })
	if c := a.Calls()[0]; time.Until(c.At) < 4*time.Minute {
		t.Errorf("retry at %v", c.At)
	}
	// The last try: the call is gone.
	a.mu.Lock()
	a.calls[0].At = time.Now()
	a.changedLocked()
	a.mu.Unlock()
	ch.answers <- nil
	waitFor(t, "no calls", func() bool { return len(a.Calls()) == 0 })
	if ch.dialled[0] != "sip:+15551234567@pstn" {
		t.Errorf("dialled %v", ch.dialled)
	}
}

// TestFile checks that the calls stay after a restart.
func TestFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "w.json")
	a, _ := setup(t, Config{File: file})
	id, _ := a.Add(Call{User: "202", At: time.Now().Add(time.Hour)})
	a.Close()
	b, _ := setup(t, Config{File: file})
	if c := b.Calls(); len(c) != 1 || c[0].ID != id || c[0].User != "202" {
		t.Fatalf("after restart: %+v", c)
	}
	if !b.Remove(id) || b.Remove(id) || len(b.Calls()) != 0 {
		t.Error("remove")
	}
}

// TestRun checks the questions on the phone, the cancel key, the
// arguments, and a caller that did not log in.
func TestRun(t *testing.T) {
	a, _ := setup(t, Config{Zone: "UTC"})
	ctx := context.Background()
	c := moduletest.NewMediaCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, c, nil) }()
	question(t, c)
	for _, k := range "0630" {
		press(c.M.In, byte(k))
	}
	time.Sleep(100 * time.Millisecond)
	press(c.M.In, '2')
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	calls := a.Calls()
	if len(calls) != 1 || calls[0].User != "test" || !calls[0].Daily {
		t.Fatalf("calls %+v", calls)
	}
	if at := calls[0].At.UTC(); at.Hour() != 6 || at.Minute() != 30 || !at.After(time.Now()) {
		t.Errorf("at %v", at)
	}
	// The front desk sets a call for room 105 with arguments.
	if err := a.Run(ctx, moduletest.NewMediaCall(), []string{"user=105", "time=2215"}); err != nil {
		t.Fatal(err)
	}
	if len(a.Calls()) != 2 {
		t.Fatalf("calls %+v", a.Calls())
	}
	// "*" cancels the wake-up calls of the caller only.
	c = moduletest.NewMediaCall()
	go func() { done <- a.Run(ctx, c, nil) }()
	question(t, c)
	press(c.M.In, '*')
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls := a.Calls(); len(calls) != 1 || calls[0].User != "105" {
		t.Errorf("after cancel: %+v", calls)
	}
	// A caller that did not log in.
	c = moduletest.NewMediaCall()
	c.From = &guard.Caller{User: "x"}
	if a.Run(ctx, c, nil); c.Cause != 21 {
		t.Errorf("no log-in: cause %d", c.Cause)
	}
}

// TestParseHHMM checks the times that a user keys.
func TestParseHHMM(t *testing.T) {
	for s, ok := range map[string]bool{"0000": true, "2359": true, "0630": true, "2400": false, "1260": false, "630": false, "06:3": false} {
		if _, _, got := parseHHMM(s); got != ok {
			t.Errorf("%q: %v", s, got)
		}
	}
}

// question waits until the app speaks to the caller.
func question(t *testing.T, c *moduletest.MediaCall) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	f, err := c.M.Out.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
}

// TestResultHook gives the result of a wake-up call with a tag to the
// hook.
func TestResultHook(t *testing.T) {
	a, ch := setup(t, Config{Tries: 1})
	results := make(chan Result, 1)
	a.SetResultHook(func(r Result) { results <- r })
	id, _ := a.Add(Call{User: "101", Tag: "hotel", At: time.Now()})
	ch.answers <- nil
	select {
	case r := <-results:
		if r.ID != id || r.Tag != "hotel" || r.Result != ResultNoAnswer || r.User != "101" {
			t.Errorf("result %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
}
