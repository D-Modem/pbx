package dial

import (
	"context"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestRetrieve checks app.retrieve: a call of the same user takes the
// far side of an offered leg, and the leg comes back at the end. A
// call of another user, or for a leg that is not offered, gets cause 1.
func TestRetrieve(t *testing.T) {
	a, sw, _, _ := setup(t, core.RetrieveApp, nil)
	far := newLeg("far")
	released := make(chan struct{})
	withdraw := sw.Offer("held-1", func(by string) (module.Lent, bool) {
		if by != "301" {
			return module.Lent{}, false
		}
		return module.Lent{Leg: far, Release: func() { close(released) }}, true
	})
	defer withdraw()

	other := newCall()
	other.From = &guard.Caller{Authenticated: true, User: "302"}
	if err := a.Run(context.Background(), other, []string{"held-1"}); err != nil || other.Cause != causeNoCall {
		t.Fatalf("another user: err %v, cause %d", err, other.Cause)
	}
	none := newCall()
	none.From = &guard.Caller{Authenticated: true, User: "301"}
	if err := a.Run(context.Background(), none, []string{"no-such-leg"}); err != nil || none.Cause != causeNoCall {
		t.Fatalf("no leg: err %v, cause %d", err, none.Cause)
	}

	taker := newCall()
	taker.From = &guard.Caller{Authenticated: true, User: "301"}
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), taker, []string{"held-1"}) }()
	waitAnswer(t, taker)
	taker.pipe.Close() // the phone that took the call hangs up
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	<-released
}
