package dial

import (
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestMemberStates checks the live state of a member and its start
// through a ring, a call, the wrap-up time, a pause and the end of it.
func TestMemberStates(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	q := &queue{now: func() time.Time { return now }, cfg: QueueConfig{Wrapup: 30}, changed: make(chan struct{}), last: -1, pick: strategies["linear"]}
	q.add("sip:201", false)
	m := q.members[0]
	check := func(want string, since time.Time) {
		t.Helper()
		q.mu.Lock()
		got, at := q.state(m, now)
		q.mu.Unlock()
		if got != want || !at.Equal(since) {
			t.Fatalf("state %s since %v, want %s since %v", got, at, want, since)
		}
	}
	start := now
	check(StateIdle, start)
	w := q.join(0, nil)
	now = now.Add(time.Minute)
	ms, _, _ := q.take(w)
	check(StateRinging, now)
	now = now.Add(5 * time.Second)
	q.untake(w, ms, "sip:201")
	check(StateOnCall, now)
	now = now.Add(2 * time.Minute)
	end := now
	q.done(m)
	check(StateWrapup, end)
	now = now.Add(10 * time.Second)
	q.mu.Lock()
	m.setPaused(true, now)
	q.mu.Unlock()
	paused := now
	check(StatePaused, paused)
	if len(q.free(nil)) != 0 {
		t.Fatal("a paused member is free")
	}
	now = now.Add(time.Minute)
	q.mu.Lock()
	m.setPaused(false, now)
	q.mu.Unlock()
	check(StateIdle, now)
}

// TestSetPaused pauses a member in all its queues from the GUI.
func TestSetPaused(t *testing.T) {
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201", "sip:202"}}, nil)
	if err := a.SetPaused("sip:201", true); err != nil || !a.Paused("sip:201") {
		t.Fatalf("pause: %v", err)
	}
	if s := a.Queues()[0]; s.Members[0].State != StatePaused || s.Members[1].State != StateIdle {
		t.Fatalf("states %+v", s.Members)
	}
	if err := a.SetPaused("sip:201", false); err != nil || a.Paused("sip:201") {
		t.Fatalf("ready: %v", err)
	}
	if err := a.SetPaused("sip:299", true); !errors.Is(err, ErrNotMember) {
		t.Errorf("no member: %v", err)
	}
}

// TestPauseFeatureCode checks that the feature code pauses the caller
// and that the second use ends the pause.
func TestPauseFeatureCode(t *testing.T) {
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"}}, nil)
	for _, want := range []bool{true, false} {
		call := newCall()
		call.From = &guard.Caller{User: "201", Authenticated: true}
		drainCall(call)
		if err := wait(t, run(a, call, "pause")); err != nil {
			t.Fatal(err)
		}
		if a.Paused("sip:201") != want {
			t.Fatalf("paused %v, want %v", !want, want)
		}
	}
}

// TestServiceLevel checks the live service level: the answered calls
// in time of all calls except callbacks, in the window only.
func TestServiceLevel(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	q := &queue{now: func() time.Time { return now }, service: ServiceConfig{Seconds: 20, Window: 60}}
	for _, n := range []module.QueueNote{
		{Result: module.QueueAnswered, Wait: 5 * time.Second},
		{Result: module.QueueAnswered, Wait: 30 * time.Second},
		{Result: module.QueueAbandoned, Wait: 3 * time.Second},
		{Result: module.QueueCallback, Wait: 3 * time.Second},
	} {
		q.addOutcome(n)
	}
	now = now.Add(30 * time.Minute)
	q.addOutcome(module.QueueNote{Result: module.QueueAnswered, Wait: 10 * time.Second})
	if level, calls := q.serviceLevel(now); calls != 4 || level != 50 {
		t.Fatalf("level %v of %d calls, want 50 of 4", level, calls)
	}
	now = now.Add(45 * time.Minute)
	if level, calls := q.serviceLevel(now); calls != 1 || level != 100 {
		t.Fatalf("after the window: level %v of %d calls", level, calls)
	}
}

// TestServiceConfig checks the defaults and the errors.
func TestServiceConfig(t *testing.T) {
	c := ServiceConfig{Target: 80}
	if err := c.validate(); err != nil || c.Seconds != 20 || c.Window != 60 || c.MinCalls != 5 {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, bad := range []ServiceConfig{{Target: 101}, {Seconds: -1}, {Window: -5}} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}
