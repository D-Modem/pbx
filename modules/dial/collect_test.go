package dial

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// TestCollect checks a collect call: the caller hears the texts, the
// called person hears the offer and presses 1, and the call record
// gets the account code "collect". A person that does not press 1
// refuses the call, and the caller hears that.
func TestCollect(t *testing.T) {
	old := confirmWait
	confirmWait = 300 * time.Millisecond
	defer func() { confirmWait = old }()
	for _, accept := range []bool{true, false} {
		home := newLeg("home")
		a, _, _, _ := setup(t, "app.collect", map[string]behaviour{"sip:5550100@pstn": answerAfter(0, home)})
		sp := new(textSpeaker)
		a.speaker = sp
		if accept {
			// The offer starts after the name (up to 3 s of silence):
			// press 1 a few times in the time of the offer.
			for d := 3 * time.Second; d < 6*time.Second; d += 250 * time.Millisecond {
				pressAfter(home, d, '1')
			}
		}
		notes := new(module.Notes)
		ctx := module.WithNotes(context.Background(), notes)
		call := newCall()
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx, call, []string{"sip:5550100@pstn", "ring=5", "nocn"}) }()
		if accept {
			time.Sleep(7 * time.Second)
			home.drop()
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the collect call did not end")
		}
		said := sp.said()
		for _, want := range []string{collectAsk, collectWait, collectOffer, collectAccept} {
			if !slices.Contains(said, want) {
				t.Errorf("accept %v: not said %q in %q", accept, want, said)
			}
		}
		if got := notes.Account(); (got == collectAccount) != accept {
			t.Errorf("accept %v: account %q", accept, got)
		}
		if slices.Contains(said, collectRefused) == accept {
			t.Errorf("accept %v: refused text %v", accept, said)
		}
	}
}
