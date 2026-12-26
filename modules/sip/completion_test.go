package sip

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestParseCCOffer checks the Call-Info of a response.
func TestParseCCOffer(t *testing.T) {
	for _, tc := range []struct {
		info string
		mode string // "" for no offer
	}{
		{"<sip:cc@monitor.example>;purpose=call-completion;m=BS", "BS"},
		{`<http://x.example/a,b>;purpose=icon, <sip:cc@m.example>;purpose=call-completion;m="NR"`, "NR"},
		{"<sip:cc@m.example>;purpose=call-completion", "BS"},
		{"<sip:cc@m.example>;purpose=call-completion;m=NL", ""},
		{"<sip:cc@m.example>;purpose=info", ""},
	} {
		res := sip.NewResponse(486, "Busy Here")
		res.AppendHeader(sip.NewHeader("Call-Info", tc.info))
		o, ok := parseCCOffer(res)
		if ok != (tc.mode != "") || o.mode != tc.mode {
			t.Errorf("%s: %+v %v", tc.info, o, ok)
		}
	}
	if _, ok := parseCCOffer(sip.NewResponse(486, "Busy Here")); ok {
		t.Error("an offer with no Call-Info")
	}
}

// TestParseCCBody checks the body of a call-completion NOTIFY.
func TestParseCCBody(t *testing.T) {
	s := parseCCBody([]byte("cc-state: ready\r\ncc-URI: <sip:+15552234567@pstn.example>\r\n"))
	if s.state != "ready" || s.recall.User != "+15552234567" || s.recall.Host != "pstn.example" {
		t.Fatalf("%+v", s)
	}
	if s := parseCCBody([]byte("cc-state: queued\r\n")); s.state != "queued" || s.recall.Host != "" {
		t.Fatalf("%+v", s)
	}
}

// TestCallCompletion checks the caller side of RFC 6910 with a test
// provider: the 486 offers CCBS, D-PBX subscribes, the provider tells
// "ready", and the recall INVITE carries the Call-Info. Cancel removes
// the subscription.
func TestCallCompletion(t *testing.T) {
	subs := make(chan *sip.Request, 4)
	invites := make(chan *sip.Request, 4)
	// The handler of the provider runs in a goroutine of the SIP
	// server, which starts before newPhone returns: it gets the phone
	// through an atomic pointer.
	var self atomic.Pointer[phone]
	provider := newPhone(t, "itsp", &answerOpts{
		gotReq: invites, ccOffer: true,
		codeFor: func(req *sip.Request) int {
			if req.GetHeader("Call-Info") != nil {
				return 200 // the recall
			}
			return 486
		},
		onSub: func(req *sip.Request, tx sip.ServerTransaction) {
			res := sip.NewResponseFromRequest(req, 200, "OK", nil)
			res.To().Params.Add("tag", "mon1")
			res.AppendHeader(sip.NewHeader("Expires", req.GetHeader("Expires").Value()))
			tx.Respond(res)
			subs <- req
			if req.GetHeader("Expires").Value() == "0" {
				return
			}
			go notifyReady(t, self.Load(), req)
		},
	})
	self.Store(provider)
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.CallCompletion, tc.Match = true, []string{"127.0.0.1"}
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	opts := module.DialOptions{Caller: guard.Caller{User: "201", Authenticated: true}, From: "201",
		Formats: []media.Format{media.G711u20}, Mode: media.ModeVoice}
	_, err := ch.Dial(ctx, "sip:+15552234567@itsp", opts)
	de, ok := errors.AsType[*module.DialError](err)
	if !ok || de.Cause != 17 || de.Completion == nil || de.Completion.NoAnswer() {
		t.Fatalf("no CCBS offer: %v", err)
	}
	<-invites
	if err := de.Completion.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	sub := <-subs
	if ev := sub.GetHeader("Event"); ev == nil || ev.Value() != evCallCompletion || sub.Recipient.User != "cc" {
		t.Fatalf("SUBSCRIBE: %s", sub)
	}
	leg, err := de.Completion.Recall(ctx, []media.Format{media.G711u20})
	if err != nil {
		t.Fatal(err)
	}
	recall := <-invites
	if !strings.Contains(recall.GetHeader("Call-Info").Value(), "purpose=call-completion;m=BS") || recall.Recipient.User != "recall" {
		t.Fatalf("recall INVITE: %s", recall)
	}
	leg.Hangup(ctx, 16)
	de.Completion.Cancel()
	select {
	case un := <-subs:
		if tag, _ := un.To().Params.Get("tag"); tag != "mon1" || un.CallID().Value() != sub.CallID().Value() {
			t.Fatalf("unsubscribe: %s", un)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no unsubscribe")
	}
}

// notifyReady sends the NOTIFY "ready" of a call-completion
// subscription, from the monitor of the provider.
func notifyReady(t *testing.T, p *phone, sub *sip.Request) {
	req := sip.NewRequest(sip.NOTIFY, sub.Contact().Address)
	from := &sip.FromHeader{Address: sub.To().Address}
	from.Params.Add("tag", "mon1")
	req.AppendHeader(from)
	to := sub.From()
	req.AppendHeader(&sip.ToHeader{Address: to.Address, Params: to.Params.Clone()})
	req.AppendHeader(sub.CallID())
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.NOTIFY})
	req.AppendHeader(sip.NewHeader("Event", evCallCompletion))
	req.AppendHeader(sip.NewHeader("Subscription-State", "active;expires=1800"))
	req.AppendHeader(sip.NewHeader("Content-Type", ctCallCompletion))
	req.SetBody(fmt.Appendf(nil, "cc-state: ready\r\ncc-URI: <sip:recall@127.0.0.1:%d>\r\n", p.port))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := p.cli.Do(ctx, req)
	if err != nil || res.StatusCode != 200 {
		t.Errorf("NOTIFY: %v %v", res, err)
	}
}
