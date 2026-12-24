package sip

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// fixedCounts is a counter with the same counts for each user.
type fixedCounts struct{ n, o int }

func (f fixedCounts) MessageCounts(string) (int, int, bool) { return f.n, f.o, true }

// nextNotify waits for a NOTIFY and checks that its body has want.
func nextNotify(t *testing.T, c <-chan *sip.Request, want string) *sip.Request {
	t.Helper()
	select {
	case n := <-c:
		if !strings.Contains(string(n.Body()), want) || n.GetHeader("Event").Value() != "message-summary" {
			t.Fatalf("NOTIFY body %q, want %q", n.Body(), want)
		}
		return n
	case <-time.After(5 * time.Second):
		t.Fatalf("no NOTIFY with %q", want)
		return nil
	}
}

// TestMessageWaiting checks the NOTIFY after REGISTER, the unsolicited
// NOTIFY after a change, and the NOTIFY of a subscription.
func TestMessageWaiting(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a"}})
	var cn counter = fixedCounts{2, 1}
	ch.counts.Store(&cn)
	notify := make(chan *sip.Request, 4)
	p := newPhone(t, "201", &answerOpts{code: 486, gotNotify: notify})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if res, err := p.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	nextNotify(t, notify, "Voice-Message: 2/1 (0/0)")
	ch.SetMessageWaiting("201", 0, 3)
	nextNotify(t, notify, "Messages-Waiting: no")

	// A subscription: the NOTIFY comes in its dialog.
	sub := func(event string, expires int) *sip.Response {
		t.Helper()
		req := sip.NewRequest(sip.SUBSCRIBE, uri(ch, "201"))
		req.AppendHeader(sip.NewHeader("Event", event))
		req.AppendHeader(sip.NewHeader("Expires", fmt.Sprint(expires)))
		req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:201@127.0.0.1:%d>", p.port)))
		res, err := p.cli.Do(ctx, req)
		if err == nil && res.StatusCode == 401 {
			res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "201", Password: "a"})
		}
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := sub("conference", 60); res.StatusCode != 489 {
		t.Fatalf("conference: %d, want 489", res.StatusCode)
	}
	res := sub("message-summary", 60)
	if res.StatusCode != 200 {
		t.Fatalf("SUBSCRIBE: %d", res.StatusCode)
	}
	n := nextNotify(t, notify, "Voice-Message: 2/1")
	if n.CallID().Value() != res.CallID().Value() || !strings.HasPrefix(n.GetHeader("Subscription-State").Value(), "active") {
		t.Fatalf("the NOTIFY is not in the subscription: %s", n)
	}
	ch.SetMessageWaiting("201", 1, 0)
	if n := nextNotify(t, notify, "Voice-Message: 1/0"); n.CallID().Value() != res.CallID().Value() {
		t.Fatal("a subscribed phone got an unsolicited NOTIFY")
	}
}
