package dial

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// TestDeclineIsBusy checks that a call that the person declines on the
// phone gets the busy cause, so that "vm" sends it to voicemail, and
// that other refusals keep their cause.
func TestDeclineIsBusy(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		err  error
		want int
	}{
		{&module.DialError{Cause: 21, Declined: true}, causeBusy},
		{&module.DialError{Cause: 21}, 21},
		{&module.DialError{Cause: causeBusy}, causeBusy},
		{errors.New("other"), causeNoAnswer},
	}
	for _, c := range cases {
		if got := causeOf(ctx, c.err); got != c.want {
			t.Errorf("causeOf(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}
