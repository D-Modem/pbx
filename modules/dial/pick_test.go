package dial

import (
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/service/guard"
)

// TestPick checks that a picked caller rings only its member, also a
// paused one, that the other callers do not get that member, and that
// the pick ends after one try.
func TestPick(t *testing.T) {
	q := skillQueue(QueueConfig{}, nil, nil)
	q.name = "support"
	a := &App{queues: map[string]*queue{"support": q}, log: slog.New(slog.DiscardHandler)}
	first, second := q.join(0, nil), q.join(0, nil)
	q.describe(second, guard.Caller{User: "+15551234567", Name: "Ada"})
	q.members[1].setPaused(true, q.now())

	for _, tc := range []struct {
		queue  string
		id     int64
		target string
		err    error
	}{{"sales", second.id, "sip:202", errNoQueue}, {"support", 99, "sip:202", ErrNoCaller}, {"support", second.id, "sip:209", ErrNotMember}} {
		if err := a.Pick(tc.queue, tc.id, tc.target); !errors.Is(err, tc.err) {
			t.Errorf("Pick(%s, %d, %s): %v, want %v", tc.queue, tc.id, tc.target, err, tc.err)
		}
	}
	if err := a.Pick("support", second.id, "sip:202"); err != nil {
		t.Fatal(err)
	}
	st := a.Queues()[0]
	if len(st.Callers) != 2 || st.Callers[1] != (CallerStatus{ID: second.id, Number: "+15551234567", Name: "Ada", Picked: "sip:202"}) {
		t.Fatalf("callers %+v", st.Callers)
	}
	// The first caller does not get the picked member, and does not
	// keep it from the second caller.
	if ms, _, _ := q.take(first); !slices.Equal(targetsOf(ms), []string{"sip:201"}) {
		t.Fatalf("the first caller rings %v", targetsOf(ms))
	}
	q.untake(first, q.members[:1], "")
	ms, _, _ := q.take(second)
	if !slices.Equal(targetsOf(ms), []string{"sip:202"}) {
		t.Fatalf("the picked caller rings %v", targetsOf(ms))
	}
	if err := a.Pick("support", first.id, "sip:202"); !errors.Is(err, ErrMemberBusy) {
		t.Errorf("pick of a ringing member: %v", err)
	}
	q.untake(second, ms, "") // no answer: the pick ends
	if second.picked != "" || q.picks != 0 {
		t.Fatalf("the pick stays: %q, %d", second.picked, q.picks)
	}
	if ms, _, _ := q.take(second); slices.Contains(targetsOf(ms), "sip:202") {
		t.Fatalf("the paused member rings after the pick: %v", targetsOf(ms))
	}
	// A caller that leaves ends its pick.
	if err := a.Pick("support", first.id, "sip:202"); err != nil {
		t.Fatal(err)
	}
	q.leave(first)
	if q.picks != 0 {
		t.Errorf("picks after leave: %d", q.picks)
	}
}
