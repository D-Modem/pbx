package wakeup

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/amd"
	"github.com/D-Modem/pbx/module"
)

// sink keeps the events of the apps.
type sink struct {
	mu     sync.Mutex
	events []Result
}

func (s *sink) Event(kind string, data any) {
	if r, ok := data.(Result); ok && kind == "reminder.result" {
		s.mu.Lock()
		s.events = append(s.events, r)
		s.mu.Unlock()
	}
}

func (s *sink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

// router keeps the numbers that it routes, and holds each call until
// the call ends.
type router struct {
	mu    sync.Mutex
	dests []string
}

func (r *router) Route(ctx context.Context, _ module.Call, dest string) error {
	r.mu.Lock()
	r.dests = append(r.dests, dest)
	r.mu.Unlock()
	return nil
}

// lastResult returns the last result of the app.
func lastResult(a *App) string {
	rs := a.Results()
	if len(rs) == 0 {
		return ""
	}
	return rs[len(rs)-1].Result
}

// TestAppointment checks the keys of an appointment reminder: 1
// confirms, 2 cancels, 3 goes to the desk; each result goes to the
// file and the event stream.
func TestAppointment(t *testing.T) {
	events, rt := &sink{}, &router{}
	a, ch := setupWith(t, Config{Reschedule: "200"}, func(sw *core.Switch) {
		sw.SetEvents(events)
		sw.SetRouter(rt)
	})
	for i, c := range []struct {
		key  byte
		want string
	}{{'1', ResultConfirmed}, {'2', ResultCanceled}, {'3', ResultReschedule}} {
		p := newPhone()
		ch.answers <- p
		a.Add(Call{User: "+15555550100", Text: "Your visit is on Monday at 9.", Appointment: true, At: time.Now()})
		hearing(t, p)
		press(p.m.In, c.key)
		waitFor(t, c.want, func() bool { return lastResult(a) == c.want && len(a.Results()) == i+1 })
	}
	waitFor(t, "events", func() bool { return events.count() == 3 })
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.dests) != 1 || rt.dests[0] != "200" {
		t.Fatalf("routes %v", rt.dests)
	}

	// A restart keeps the results.
	b, _ := setup(t, Config{File: a.cfg.File, Results: a.cfg.Results})
	if len(b.Results()) != 3 {
		t.Fatalf("results after a restart: %d", len(b.Results()))
	}
}

// TestReminderMachine checks that a machine gets the reminder after
// its greeting, with the result "machine", and that a call that
// nobody answers gets "noanswer".
func TestReminderMachine(t *testing.T) {
	a, ch := setup(t, Config{AMD: &amd.Options{}, Tries: 1})
	p := newPhone()
	go func() {
		// A silent line: no greeting in 2.5 s is a machine.
		for range 300 {
			f := media.NewFrame(media.G711u20, 160)
			for i := range f.Payload {
				f.Payload[i] = 0xff // silence in mu-law
			}
			if p.m.In.WriteFrame(context.Background(), f) != nil {
				return
			}
		}
	}()
	ch.answers <- p
	a.Add(Call{User: "+15555550100", Text: "Take the pills.", At: time.Now()})
	hearing(t, p) // the message on the tape
	waitFor(t, "machine", func() bool { return lastResult(a) == ResultMachine })

	ch.answers <- nil
	a.Add(Call{User: "+15555550101", Text: "Take the pills.", At: time.Now()})
	waitFor(t, "noanswer", func() bool { return lastResult(a) == ResultNoAnswer })
}
