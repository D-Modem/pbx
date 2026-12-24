package dial

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// pressAfter writes one key to a leg after d, as the person on a
// mobile that accepts the call.
func pressAfter(leg *fakeLeg, d time.Duration, k byte) {
	go func() {
		time.Sleep(d)
		code, _ := media.EventCode(k)
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp = true, 4242
		f.Payload = media.Event{Code: code, End: true, Duration: 800}.Append(f.Payload[:0])
		leg.pipe.WriteFrame(context.Background(), f)
	}()
}

// TestConfirm checks follow-me: the desk phone does not answer, the
// mobile answers and presses 1, and gets the call. A mobile that does
// not press 1 is hung up and does not get the call.
func TestConfirm(t *testing.T) {
	old := confirmWait
	confirmWait = 300 * time.Millisecond
	defer func() { confirmWait = old }()
	for _, accept := range []bool{true, false} {
		mobile := newLeg("mobile")
		a, _, _, _ := setup(t, "app.hunt", map[string]behaviour{
			"sip:201":                answerAfter(time.Hour, newLeg("desk")),
			"sip:+15551230000@pstn": answerAfter(0, mobile),
		})
		if accept {
			pressAfter(mobile, 50*time.Millisecond, '1')
		}
		call := newCall()
		done := run(a, call, "sip:201", "sip:+15551230000@pstn", "confirm", "ring=1", "nocn")
		if accept {
			waitAnswer(t, call)
			mobile.drop()
			if err := wait(t, done); err != nil {
				t.Fatal(err)
			}
			continue
		}
		select {
		case <-mobile.hung:
		case <-time.After(3 * time.Second):
			t.Fatal("the mobile that did not accept was not hung up")
		}
		select {
		case err := <-done:
			if err != nil || call.Cause != causeNoAnswer {
				t.Fatalf("not accepted: err %v cause %d", err, call.Cause)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the hunt did not end")
		}
		select {
		case <-call.answered:
			t.Fatal("the call was answered")
		default:
		}
	}
}

// TestNeedsConfirm checks which legs must accept the call.
func TestNeedsConfirm(t *testing.T) {
	a := &App{}
	for _, tc := range []struct {
		target string
		mode   int
		want   bool
	}{
		{"sip:201", confirmTrunk, false},
		{"sip:+15551230000@pstn", confirmTrunk, true},
		{"sip:201", confirmAll, true},
		{"sip:+15551230000@pstn", confirmNone, false},
	} {
		if got := a.needsConfirm(tc.target, options{confirm: tc.mode}); got != tc.want {
			t.Errorf("needsConfirm(%q, %d) = %v", tc.target, tc.mode, got)
		}
	}
	if parseConfirm("") != confirmTrunk || parseConfirm("all") != confirmAll {
		t.Error("parseConfirm")
	}
}
