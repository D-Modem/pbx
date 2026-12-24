package dial

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestCampOn checks "campon": the caller presses 1 when 202 is busy.
// When 202 is free, D-PBX calls 201 back and routes the call to 202.
func TestCampOn(t *testing.T) {
	old := camponPoll
	camponPoll = 10 * time.Millisecond
	t.Cleanup(func() { camponPoll = old })

	back := newDuplexLeg("201")
	a, sw, ch, _ := setup(t, "app.dial", map[string]behaviour{
		"sip:202": fails(causeBusy),
		"sip:201": answerAfter(0, back),
	})
	router := &fakeRouter{routed: make(chan struct{})}
	sw.SetRouter(router)
	ch.setInCall("202", true)

	call := newCall()
	call.From = &guard.Caller{Authenticated: true, User: "201"}
	done := run(a, call, "sip:202", "campon")
	waitAnswer(t, call)
	time.Sleep(300 * time.Millisecond) // the question
	pressKey(call, '1')
	time.Sleep(100 * time.Millisecond) // the app reads the key
	drainCall(call)
	if err := wait(t, done); err != nil || call.Cause != 16 {
		t.Fatalf("camp-on: %v, cause %d", err, call.Cause)
	}
	if a.campons.add("201", "202") {
		t.Fatal("a second camp-on of the same caller and target")
	}

	time.Sleep(50 * time.Millisecond)
	select {
	case <-router.routed:
		t.Fatal("a call back while 202 is busy")
	default:
	}
	ch.setInCall("202", false)
	select {
	case <-router.routed:
	case <-time.After(5 * time.Second):
		t.Fatal("no call back")
	}
	if router.dest != "202" || router.caller.User != "201" {
		t.Fatalf("route to %q by %q", router.dest, router.caller.User)
	}
	a.Close()
}

// TestCampOnDecline checks that a caller who does not press 1 goes on
// to voicemail, and that a caller from a trunk gets no offer.
func TestCampOnDecline(t *testing.T) {
	old := camponAsk
	camponAsk = 100 * time.Millisecond
	t.Cleanup(func() { camponAsk = old })
	a, _, _, _ := setup(t, "app.dial", map[string]behaviour{"sip:202": fails(causeBusy)})

	call := newCall()
	call.From = &guard.Caller{Authenticated: true, User: "201"}
	drainCall(call)
	err := wait(t, run(a, call, "sip:202", "campon", "vm"))
	if g, ok := err.(*module.Goto); !ok || g.Exten != "202" {
		t.Fatalf("declined: %v, want voicemail", err)
	}

	call = newCall()
	call.From = &guard.Caller{User: "15550001111", Trunk: "pstn"}
	if err := wait(t, run(a, call, "sip:202", "campon")); err != nil || call.Cause != causeBusy {
		t.Fatalf("trunk caller: %v, cause %d", err, call.Cause)
	}
}
