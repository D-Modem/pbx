package voicemail

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
	vm "github.com/D-Modem/pbx/service/voicemail"
)

// logins is a module.Directory with fixed credentials.
type logins map[string]module.Credentials

func (l logins) Credentials(user string) (module.Credentials, bool) {
	c, ok := l[user]
	return c, ok
}

// notifyCall makes the answered leg of a notify call to a box: the
// caller is the notify user, and the dialled number is the box.
func notifyCall(a module.App, box string) (*moduletest.MediaCall, <-chan error) {
	c := moduletest.NewMediaCall()
	c.From = &guard.Caller{Authenticated: true, User: vm.NotifyCaller}
	drain(c)
	done := make(chan error, 1)
	ctx := module.WithDialled(context.Background(), box)
	go func() { done <- a.Run(ctx, c, []string{argNotify}) }()
	return c, done
}

// keyIn presses the keys of an entry.
func keyIn(c *moduletest.MediaCall, keys string) {
	for i := range len(keys) {
		press(c, keys[i])
		time.Sleep(20 * time.Millisecond)
	}
}

// TestNotifyUnlock checks app.vmmain on a notify call: a wrong PIN
// does not open the box, and the right PIN opens it.
func TestNotifyUnlock(t *testing.T) {
	dir := logins{"201": {PIN: "4321"}}
	a, spool, sp := setup(t, "app.vmmain", func(sw *core.Switch) { sw.SetDirectory(dir) })
	if err := spool.Save(context.Background(), "201", module.VoicemailMessage{From: "202", Time: time.Now()}, make([]int16, 800)); err != nil {
		t.Fatal(err)
	}
	c, done := notifyCall(a, "201")
	sp.waitSaid(t, "You have 1 new message. To listen, enter your PIN")
	keyIn(c, "1111#")
	sp.waitSaid(t, "That PIN is not correct")
	keyIn(c, "4321#")
	sp.waitSaid(t, "You have 1 new message and 0 old messages")
	sp.waitSaid(t, "Press 5 to repeat")
	press(c, '#')
	sp.waitSaid(t, "Goodbye")
	wait(t, done)
	if n, o := spool.Counts("201"); n != 0 || o != 1 {
		t.Fatalf("after the notify call: %d new, %d old", n, o)
	}
}

// TestNotifyNoPIN checks that a notify call to a box whose user has no
// PIN does not open the box.
func TestNotifyNoPIN(t *testing.T) {
	a, _, sp := setup(t, "app.vmmain", func(sw *core.Switch) { sw.SetDirectory(logins{}) })
	c, done := notifyCall(a, "202")
	sp.waitSaid(t, "This box has no PIN")
	wait(t, done)
	if c.Cause != causeRejected {
		t.Fatalf("cause %d, want %d", c.Cause, causeRejected)
	}
}
