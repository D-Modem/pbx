package dial

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestUserRefuses checks that a user's block list and the rejection of
// anonymous calls refuse a call with cause 21, before voicemail, and
// that the phone does not ring.
func TestUserRefuses(t *testing.T) {
	a, _, ch, f := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(time.Hour, newLeg("201"))})
	ctx := context.Background()
	f.SetUserFeatures(ctx, "201", module.UserFeatures{RejectAnonymous: true, Blocked: []string{"+15555550100"}})
	for _, from := range []guard.Caller{
		{User: "5555550100", Trunk: "pstn"}, // blocked, in national form
		{User: "anonymous", Trunk: "pstn"},  // no caller ID
		{User: "", Trunk: "pstn"},
	} {
		call := newCall()
		call.From = &from
		if err := wait(t, run(a, call, "sip:201", "vm")); err != nil || call.Cause != causeRejected {
			t.Fatalf("caller %q: cause %d, %v", from.User, call.Cause, err)
		}
	}
	if len(ch.dialled) != 0 {
		t.Fatalf("dialled %v", ch.dialled)
	}
}

// TestCallWaitingOff checks that a user with call waiting off is busy
// while in a call, and that *70 (holdNoWait) does the same for one
// call.
func TestCallWaitingOff(t *testing.T) {
	a, _, ch, f := setup(t, "app.dial", nil)
	ctx := context.Background()
	ch.setInCall("201", true)
	f.SetUserFeatures(ctx, "201", module.UserFeatures{CallWaitingOff: true})
	call := newCall()
	if err := wait(t, run(a, call, "sip:201")); err != nil || call.Cause != causeBusy {
		t.Fatalf("call waiting off: cause %d, %v", call.Cause, err)
	}
	if len(ch.dialled) != 0 {
		t.Fatalf("dialled %v", ch.dialled)
	}

	ch.setInCall("202", true)
	if a.waitingOff("202", module.UserFeatures{}) {
		t.Fatal("busy with call waiting on")
	}
	done := holdNoWait("202")
	if !a.waitingOff("202", module.UserFeatures{}) {
		t.Fatal("not busy during a call with *70")
	}
	done()
	if a.waitingOff("202", module.UserFeatures{}) {
		t.Fatal("still busy after the call with *70")
	}
}

// TestFollowMeOff checks that a hunt list rings only the local users
// when its owner turned follow-me off.
func TestFollowMeOff(t *testing.T) {
	a, _, ch, f := setup(t, "app.hunt", nil)
	ctx := context.Background()
	f.SetUserFeatures(ctx, "201", module.UserFeatures{FollowMeOff: true})
	call := newCall()
	wait(t, run(a, call, "sip:201", "sip:+15550199@pstn", "ring=1"))
	if !slices.Equal(ch.dialled, []string{"sip:201"}) {
		t.Fatalf("dialled %v; want only sip:201", ch.dialled)
	}
}

// TestHideCallerID checks the order of the caller ID choices: the
// feature code of the call, the option of the route, and the setting
// of the caller.
func TestHideCallerID(t *testing.T) {
	a, _, _, f := setup(t, "app.dial", nil)
	ctx := context.Background()
	user := guard.Caller{Authenticated: true, User: "201"}
	f.SetUserFeatures(ctx, "201", module.UserFeatures{HideCallerID: true})
	if !a.hides(ctx, user, options{}) {
		t.Fatal("the setting of the user does not hide")
	}
	if a.hides(ctx, user, options{privacy: privacyShow}) {
		t.Fatal("the option show hides")
	}
	n := &module.Notes{}
	n.SetPrivacy(false)
	if a.hides(module.WithNotes(ctx, n), user, options{privacy: privacyHide}) {
		t.Fatal("*82 does not show")
	}
	n.SetPrivacy(true)
	if !a.hides(module.WithNotes(ctx, n), guard.Caller{Authenticated: true, User: "202"}, options{}) {
		t.Fatal("*67 does not hide")
	}
	if a.hides(ctx, guard.Caller{Authenticated: true, User: "202"}, options{}) {
		t.Fatal("a user with no setting hides")
	}
}
