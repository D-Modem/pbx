package guard

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock that the test moves.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *fakeClock               { return &fakeClock{t: time.Date(2026, 12, 22, 23, 0, 0, 0, time.UTC)} }

func TestLimiter(t *testing.T) {
	c := newClock()
	l := NewLimiter(6, 3, c.now) // one token each 10 s, burst 3
	for i := range 3 {
		if !l.Allow("192.0.2.1") {
			t.Fatalf("request %d of the burst refused", i)
		}
	}
	if l.Allow("192.0.2.1") {
		t.Fatal("4th request permitted")
	}
	if !l.Allow("192.0.2.2") {
		t.Fatal("another key refused")
	}
	c.add(10 * time.Second)
	if !l.Allow("192.0.2.1") || l.Allow("192.0.2.1") {
		t.Fatal("refill: want exactly one token after 10 s")
	}
	c.add(time.Minute)
	l.Prune()
	if n := l.t.size(); n != 0 {
		t.Fatalf("after Prune: %d keys", n)
	}
}

func TestBanlist(t *testing.T) {
	c := newClock()
	b := NewBanlist(3, time.Minute, time.Hour, c.now)
	b.Fail("u")
	b.Fail("u")
	b.Success("u") // a good password resets the count
	b.Fail("u")
	b.Fail("u")
	if b.Banned("u") {
		t.Fatal("banned after 2 failures")
	}
	if !b.Fail("u") || !b.Banned("u") {
		t.Fatal("not banned after 3 failures")
	}
	c.add(59 * time.Minute)
	if !b.Banned("u") {
		t.Fatal("ban ended early")
	}
	c.add(2 * time.Minute)
	if b.Banned("u") {
		t.Fatal("ban did not end")
	}
	// Failures outside the window do not add up.
	b.Fail("v")
	b.Fail("v")
	c.add(2 * time.Minute)
	if b.Fail("v") {
		t.Fatal("banned for failures outside the window")
	}
}

func TestTrunk(t *testing.T) {
	c := newClock()
	tr := NewTrunk(TrunkLimits{MaxCalls: 2, MaxCallsHour: 3, MaxSpendDay: 1000}, c.now)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(tr.Start())
	must(tr.Start())
	if err := tr.Start(); !errors.Is(err, ErrTrunkBusy) {
		t.Fatalf("3rd call at once: %v", err)
	}
	tr.Finish(400)
	must(tr.Start())
	tr.Finish(400)
	tr.Finish(0)
	if err := tr.Start(); !errors.Is(err, ErrTrunkHour) {
		t.Fatalf("4th call in the hour: %v", err)
	}
	c.add(61 * time.Minute) // a new hour, and a new UTC day (00:01)
	must(tr.Start())
	tr.Finish(1000)
	if err := tr.Start(); !errors.Is(err, ErrTrunkSpend) {
		t.Fatalf("after the day's spend: %v", err)
	}
	if tr.Active() != 0 {
		t.Fatalf("active = %d", tr.Active())
	}
}

func TestPolicy(t *testing.T) {
	var p Policy
	auth := Caller{Authenticated: true, User: "ext100"}
	for number, want := range map[string]error{
		"+1 (555) 010-0000": nil,
		"5550100":           nil,
		"+44 20 7946 0000":  ErrDestination,
		"011 44 20":         ErrDestination,
		"+1-900-555-0000":   ErrDestination,
		"1 876 555 0000":    ErrDestination,
		"+18765550000":      ErrDestination,
	} {
		if err := p.Check(auth, number); err != want {
			t.Errorf("Check(%q) = %v, want %v", number, err, want)
		}
	}
	if err := p.Check(Caller{}, "5550100"); err != ErrAnonymous {
		t.Errorf("anonymous: %v", err)
	}
	// A specific Allow is longer than the Deny "+".
	q := Policy{Allow: []string{"+1", "+4420"}}
	if err := q.Check(auth, "+442079460000"); err != nil {
		t.Errorf("allowed international number: %v", err)
	}
}

// BenchmarkLimiterParallel is a synthetic load: all CPUs send requests
// from 100,000 different addresses.
func BenchmarkLimiterParallel(b *testing.B) {
	l := NewLimiter(60, 10, nil)
	keys := make([]string, 100_000)
	for i := range keys {
		keys[i] = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			l.Allow(keys[i%len(keys)])
			i += 7919
		}
	})
}

// BenchmarkTrunkParallel is the cost of Start and Finish on one busy
// trunk from all CPUs.
func BenchmarkTrunkParallel(b *testing.B) {
	tr := NewTrunk(TrunkLimits{MaxCalls: 1 << 30, MaxCallsHour: 1 << 30}, nil)
	var once sync.Once
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := tr.Start(); err != nil {
				once.Do(func() { b.Error(err) })
				return
			}
			tr.Finish(1)
		}
	})
}

func BenchmarkPolicy(b *testing.B) {
	var p Policy
	c := Caller{Authenticated: true}
	b.ReportAllocs()
	for b.Loop() {
		p.Check(c, "+1 555 010 0000")
	}
}

// TestWindow checks the sliding window: max events in the period, an
// event back when the oldest one leaves, and Prune.
func TestWindow(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	w := NewWindow(2, time.Hour, func() time.Time { return now })
	if !w.Allow("a") || !w.Allow("a") || w.Allow("a") {
		t.Fatal("the window did not stop the third event")
	}
	if !w.Allow("b") {
		t.Fatal("one key stopped another key")
	}
	now = now.Add(time.Hour + time.Second)
	if !w.Allow("a") {
		t.Fatal("no event after the period")
	}
	now = now.Add(2 * time.Hour)
	w.Prune()
	if n := w.t.size(); n != 0 {
		t.Fatalf("%d keys after Prune, want 0", n)
	}
}
