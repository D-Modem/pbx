package sip

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/sites"
)

// TestSiteLimit checks the bandwidth limit of a site: the first leg to
// a phone at the site uses G.711, the second leg only GSM, and the
// third leg is refused with cause 34. The end of a leg gives its
// bandwidth back.
func TestSiteLimit(t *testing.T) {
	set, err := sites.New(map[string]sites.Config{"north": {Subnets: []string{"127.0.0.0/8"}, Kbps: 130, Codecs: []string{"gsm"}}})
	if err != nil {
		t.Fatal(err)
	}
	ch := startSites(t, Config{Users: map[string]string{"201": "a"}}, set)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	invites := make(chan *sip.Request, 4)
	answered := make(chan *sipgo.DialogServerSession, 2)
	p := newPhone(t, "201", &answerOpts{code: 200, gotReq: invites, gotDlg: answered, codecs: []sdp.Codec{sdp.PCMU, sdp.GSM}})
	if res, err := p.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}

	opts := module.DialOptions{Formats: []media.Format{media.G711u20}, Mode: media.ModeVoice}
	offered := func() []sdp.Codec {
		t.Helper()
		select {
		case req := <-invites:
			offer, err := sdp.Parse(req.Body())
			if err != nil {
				t.Fatal(err)
			}
			return offer.Codecs
		case <-time.After(5 * time.Second):
			t.Fatal("no INVITE")
		}
		return nil
	}
	first, err := ch.Dial(ctx, "sip:201", opts)
	if err != nil {
		t.Fatal(err)
	}
	if c := offered(); c[0].MediaCodec() != media.CodecPCMU {
		t.Errorf("first leg offered %v", c)
	}
	second, err := ch.Dial(ctx, "sip:201", opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range offered() {
		if mc := c.MediaCodec(); mc != media.CodecGSM && mc != media.CodecUnknown { // telephone-event and CN have no media codec
			t.Errorf("second leg offered %s, want GSM only", c.Name)
		}
	}
	if u := set.Usage()[0]; u.Legs != 2 || u.Kbps != 124 {
		t.Errorf("usage: %+v", u)
	}
	_, err = ch.Dial(ctx, "sip:201", opts)
	if de, ok := err.(*module.DialError); !ok || de.Cause != causeNoCircuit {
		t.Fatalf("third leg: %v, want cause 34", err)
	}
	<-answered // the phone has both ACKs: a BYE now does not race them
	<-answered
	second.Hangup(ctx, 16)
	first.Hangup(ctx, 16)
	if u := set.Usage()[0]; u.Legs != 0 || u.Kbps != 0 {
		t.Errorf("usage after the calls: %+v", u)
	}
}

// TestSiteLimitIncoming checks calls from a phone at a site: a call
// that fits takes the bandwidth until it ends; over the limit, a call
// gets 503 when the site has no target, and goes to the target of the
// site when it has one.
func TestSiteLimitIncoming(t *testing.T) {
	// 202 is at a full site with a target.
	set, err := sites.New(map[string]sites.Config{
		"north": {Subnets: []string{"127.0.0.0/8"}, Kbps: 100},
		"full":  {Users: []string{"202"}, Kbps: 50, OverLimit: "600"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ch := startSites(t, Config{Users: map[string]string{"201": "a", "202": "b"}}, set)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := newPhone(t, "201", nil)
	dlg, _, err := dataCall(t, ch, p, "600", "a")
	if err != nil {
		t.Fatal(err)
	}
	if u := set.Usage()[1]; u.Legs != 1 {
		t.Errorf("usage in the call: %+v", u)
	}
	_, _, err = dataCall(t, ch, p, "600", "a")
	if re, ok := errors.AsType[*sipgo.ErrDialogResponse](err); !ok || re.Res.StatusCode != 503 {
		t.Fatalf("over the limit: %v, want 503", err)
	}
	dlg.Bye(ctx)
	waitFor(t, func() bool { return set.Usage()[1].Legs == 0 })

	dlg, _, err = dataCall(t, ch, newPhone(t, "202", nil), "999", "b")
	if err != nil {
		t.Fatalf("to the target of the site: %v", err)
	}
	dlg.Bye(ctx)
}

// startSites starts the channel on a switch with sites.
func startSites(t *testing.T, cfg Config, set *sites.Set) *Channel {
	t.Helper()
	return startPBXSwitch(t, cfg, map[string]core.Context{core.ContextLocal: {Routes: testRoutes}}, func(sw *core.Switch) { sw.SetSites(set) })
}

// waitFor waits up to 5 seconds until ok returns true.
func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timeout")
}
