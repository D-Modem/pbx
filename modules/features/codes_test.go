package features

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/features"
	"github.com/D-Modem/pbx/service/guard"
)

// fakeHistory gives fixed last calls.
type fakeHistory struct {
	caller  string // the caller ID of the last call that rang
	dialled string // the last dialled number
}

func (h fakeHistory) LastAnswered(string) (module.CallRecord, bool) {
	return module.CallRecord{}, false
}
func (h fakeHistory) LastCaller(string) (module.CallRecord, bool) {
	return module.CallRecord{Src: h.caller}, h.caller != ""
}
func (h fakeHistory) LastDialled(string) (string, bool) { return h.dialled, h.dialled != "" }

// TestCodes checks the feature codes of the settings and the calls:
// call return, redial, the block list, speed dial, the caller ID and
// call waiting of one call, and the toggles.
func TestCodes(t *testing.T) {
	orig := play
	play = func(context.Context, media.Endpoint, tone.Source) error { return nil }
	defer func() { play = orig }()

	store := new(features.Memory)
	s := &settings{features: store, history: fakeHistory{caller: "+15555550100", dialled: "5550199"}, log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()
	user := &guard.Caller{Authenticated: true, User: "201"}
	do := func(args ...string) (*testCall, error) {
		t.Helper()
		call := &testCall{moduletest.Call{From: user}}
		return call, s.run(ctx, call, args)
	}
	gotoOf := func(_ *testCall, err error) string {
		t.Helper()
		g, ok := errors.AsType[*module.Goto](err)
		if !ok {
			t.Fatalf("no goto: %v", err)
		}
		return g.Exten
	}

	if n := gotoOf(do("callreturn")); n != "+15555550100" {
		t.Fatalf("*69 dials %q", n)
	}
	if n := gotoOf(do("redial")); n != "5550199" {
		t.Fatalf("*66 dials %q", n)
	}

	// The block list.
	do("block-last")
	do("block", "5555550111")
	do("block", "+15555550111") // the same number
	f, _ := store.UserFeatures(ctx, "201")
	if !slices.Equal(f.Blocked, []string{"+15555550100", "5555550111"}) {
		t.Fatalf("block list %v", f.Blocked)
	}
	do("unblock", "+15555550111")
	if f, _ = store.UserFeatures(ctx, "201"); len(f.Blocked) != 1 {
		t.Fatalf("after unblock: %v", f.Blocked)
	}
	do("unblock-all")

	// Speed dial.
	do("speed-set", "35550123")
	if n := gotoOf(do("speed", "3")); n != "5550123" {
		t.Fatalf("*753 dials %q", n)
	}
	if call, err := do("speed", "4"); err != nil || !call.Answered {
		t.Fatalf("an empty key: %v", err)
	}
	do("speed-set", "3")

	// The toggles.
	for _, a := range []string{"anon-reject-on", "callwaiting", "followme", "privacy"} {
		do(a)
	}
	f, _ = store.UserFeatures(ctx, "201")
	if !f.RejectAnonymous || !f.CallWaitingOff || !f.FollowMeOff || !f.HideCallerID {
		t.Fatalf("toggles on: %+v", f)
	}
	for _, a := range []string{"anon-reject-off", "callwaiting-on", "followme", "privacy"} {
		do(a)
	}
	if f, _ = store.UserFeatures(ctx, "201"); !f.IsZero() {
		t.Fatalf("toggles off: %+v", f)
	}

	// The choices of one call go in the notes of the call.
	n := &module.Notes{}
	ctx = module.WithNotes(ctx, n)
	call := &testCall{moduletest.Call{From: user}}
	if g := gotoOf(call, s.run(ctx, call, []string{"hide", "5550123"})); g != "5550123" {
		t.Fatalf("*67 dials %q", g)
	}
	if hide, set := n.Privacy(); !hide || !set {
		t.Fatal("*67 does not hide")
	}
	gotoOf(call, s.run(ctx, call, []string{"nowait", "5550123"}))
	if !n.NoWait() {
		t.Fatal("*70 does not turn off call waiting")
	}

	// No history: nothing to call back.
	s.history = nil
	if call, err := do("callreturn"); err != nil || !call.Answered {
		t.Fatalf("no last caller: %v", err)
	}
	if call, err := do("whoami"); err != nil || !call.Answered {
		t.Fatalf("*65: %v", err)
	}
}
