package dial

import (
	"testing"
	"time"
)

// TestQueuePriority checks that a caller with a higher priority waits
// before the callers with a lower priority, and after the callers with
// the same priority.
func TestQueuePriority(t *testing.T) {
	q := &queue{now: time.Now, changed: make(chan struct{})}
	a, b := q.join(0, nil), q.join(0, nil)
	vip := q.join(5, nil)
	vip2 := q.join(5, nil)
	low := q.join(-1, nil)
	c := q.join(0, nil)
	want := []*waiter{vip, vip2, a, b, c, low}
	for i, w := range want {
		if q.waiting[i] != w {
			t.Fatalf("place %d has priority %d", i, q.waiting[i].prio)
		}
	}
}

// TestQueuePenalty checks that a member rings only when no free member
// has a lower penalty.
func TestQueuePenalty(t *testing.T) {
	q := &queue{now: time.Now, cfg: QueueConfig{Penalties: map[string]int{"sip:203": 2, "sip:204": 2}}}
	for _, m := range []string{"sip:201", "sip:202", "sip:203", "sip:204"} {
		q.add(m, false)
	}
	targets := func() (out []string) {
		for _, m := range q.free(nil) {
			out = append(out, m.target)
		}
		return out
	}
	if got := targets(); len(got) != 2 || got[0] != "sip:201" || got[1] != "sip:202" {
		t.Fatalf("free %v, want the members with penalty 0", got)
	}
	q.members[0].busy, q.members[1].busy = true, true
	if got := targets(); len(got) != 2 || got[0] != "sip:203" {
		t.Fatalf("free %v, want the members with penalty 2", got)
	}
}

// TestQueueOptions checks the options of a route of app.queue.
func TestQueueOptions(t *testing.T) {
	var o options
	if err := parseQueueOptions(&o, []string{"prio=3", "wait=60", "exit=699", "record"}); err != nil {
		t.Fatal(err)
	}
	if o.prio != 3 || o.wait != time.Minute || o.exit != "699" {
		t.Fatalf("options %+v", o)
	}
	for _, bad := range []string{"prio=x", "wait=-1"} {
		if parseQueueOptions(&o, []string{bad}) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}
