package core

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// oneLeg is a channel "test" whose Dial answers with a pipe leg, or is
// busy for "test:busy".
type oneLeg struct {
	mu   sync.Mutex
	opts module.DialOptions
	hung chan struct{}
}

func (*oneLeg) ModuleInfo() module.Info     { return module.Info{ID: "channel.test"} }
func (*oneLeg) Provision(module.Host) error { return nil }
func (*oneLeg) Scheme() string              { return "test" }
func (c *oneLeg) Dial(_ context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	c.mu.Lock()
	c.opts = opts
	c.mu.Unlock()
	if target == "test:busy" {
		return nil, &module.DialError{Cause: 17, Text: "busy"}
	}
	return &pipeLeg{pipe: media.NewPipe(media.G711u20, 1), hung: c.hung}, nil
}

// pipeLeg is an answered leg with a pipe.
type pipeLeg struct {
	pipe *media.Pipe
	hung chan struct{}
	once sync.Once
}

func (l *pipeLeg) ID() string            { return "leg1" }
func (l *pipeLeg) Media() media.Endpoint { return l.pipe }
func (l *pipeLeg) Hangup(context.Context, int) error {
	l.once.Do(func() { close(l.hung) })
	return nil
}

// starts keeps the call starts of a test.
type starts struct {
	mu   sync.Mutex
	list []CallInfo
}

func (s *starts) CallStarted(c CallInfo) { s.mu.Lock(); s.list = append(s.list, c); s.mu.Unlock() }

// TestOriginate dials a leg and routes it to a number: the route sees
// the caller and the context of Originate, the observer sees the
// start, and the leg is hung up at the end.
func TestOriginate(t *testing.T) {
	registerCDRApp()
	sw := NewSwitch(slog.New(slog.DiscardHandler))
	ch := &oneLeg{hung: make(chan struct{})}
	sw.AddChannel(ch)
	d, err := NewDialplanContexts(map[string]Context{"sales": {Routes: map[string]Target{"500": {App: "app.cdrtest", Args: []string{"busy"}}}}},
		func(string) module.Host { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	obs, recs := &starts{}, &records{}
	d.SetObserver(obs)
	d.SetRecorder(recs)

	caller := guard.Caller{User: "api", Authenticated: true, Context: "sales"}
	id, done, err := sw.Originate(d, "test:201", "500", caller, time.Second)
	if err != nil || id != "leg1" {
		t.Fatalf("originate: %q %v", id, err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the route did not end")
	}
	select {
	case <-ch.hung:
	case <-time.After(time.Second):
		t.Fatal("the leg was not hung up")
	}
	if ch.opts.Caller.User != "api" || len(obs.list) != 1 || obs.list[0].Context != "sales" || obs.list[0].Dest != "500" {
		t.Fatalf("dial opts %+v, starts %+v", ch.opts, obs.list)
	}
	if len(recs.list) != 1 || recs.list[0].Src != "api" {
		t.Fatalf("records %+v", recs.list)
	}
	if _, _, err := sw.Originate(d, "test:busy", "500", caller, time.Second); err == nil {
		t.Fatal("no error for a busy target")
	}
	if _, _, err := sw.Originate(d, "test:201", "", caller, time.Second); err == nil {
		t.Fatal("no error with no number")
	}
}
