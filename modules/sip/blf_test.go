package sip

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// nextDialog waits for a dialog NOTIFY and checks its body: want is a
// state that must be in it, or "" for no dialog (the lamp is off).
func nextDialog(t *testing.T, c <-chan *sip.Request, want string) {
	t.Helper()
	select {
	case n := <-c:
		body := string(n.Body())
		if n.GetHeader("Event").Value() != "dialog" || n.GetHeader("Content-Type").Value() != "application/dialog-info+xml" {
			t.Fatalf("not a dialog NOTIFY: %s", n)
		}
		if want == "" && strings.Contains(body, "<dialog ") || want != "" && !strings.Contains(body, "<state>"+want+"</state>") {
			t.Fatalf("dialog body %q, want state %q", body, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no dialog NOTIFY with %q", want)
	}
}

// subscribeDialog subscribes phone p (user, password) to the dialogs
// of a watched user, and returns the status.
func subscribeDialog(ctx context.Context, t *testing.T, ch *Channel, p *phone, password, watched string) int {
	t.Helper()
	req := sip.NewRequest(sip.SUBSCRIBE, uri(ch, watched))
	req.AppendHeader(sip.NewHeader("Event", "dialog"))
	req.AppendHeader(sip.NewHeader("Accept", "application/dialog-info+xml"))
	req.AppendHeader(sip.NewHeader("Expires", "600"))
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", p.user, p.port)))
	res, err := p.cli.Do(ctx, req)
	if err == nil && res.StatusCode == 401 {
		res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: p.user, Password: password})
	}
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

// TestBusyLamp checks the dialog NOTIFY of a watched phone: off, ringing,
// in a call, and off again.
func TestBusyLamp(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a", "202": "b"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	answered := make(chan *sipgo.DialogServerSession, 1)
	phone201 := newPhone(t, "201", &answerOpts{code: 200, gotDlg: answered})
	if res, err := phone201.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	notify := make(chan *sip.Request, 8)
	watcher := newPhone(t, "202", &answerOpts{code: 486, gotNotify: notify})
	if code := subscribeDialog(ctx, t, ch, watcher, "b", "nobody"); code != 404 {
		t.Fatalf("unknown user: %d, want 404", code)
	}
	if code := subscribeDialog(ctx, t, ch, watcher, "b", "201"); code != 200 {
		t.Fatalf("SUBSCRIBE: %d", code)
	}
	nextDialog(t, notify, "")

	leg, err := ch.Dial(ctx, "sip:201", module.DialOptions{Formats: []media.Format{media.G711u20}, Mode: media.ModeVoice})
	if err != nil {
		t.Fatal(err)
	}
	nextDialog(t, notify, "early")
	nextDialog(t, notify, "confirmed")
	<-answered // the phone has the ACK: a BYE now does not race it
	leg.Hangup(ctx, 16)
	nextDialog(t, notify, "")
}

// TestBusyLampTenant checks a subscription of a user of a tenant: the
// To domain gives the tenant of the watcher and of the watched user, so
// a phone can watch only the users of its own tenant.
func TestBusyLampTenant(t *testing.T) {
	ch := startPBX(t, tenantConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := newPhone(t, "201", nil)
	req := sip.NewRequest(sip.SUBSCRIBE, sip.Uri{Scheme: "sip", User: "201", Host: "acme.test"})
	req.SetDestination(ch.LocalAddr().String())
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: "201", Host: "acme.test"}})
	req.AppendHeader(sip.NewHeader("Event", "dialog"))
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:201@127.0.0.1:%d>", p.port)))
	res, err := p.cli.Do(ctx, req)
	if err == nil && res.StatusCode == 401 {
		res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "201", Password: "acme-pw"})
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("own tenant: %d", res.StatusCode)
	}
}

// BenchmarkDialogInfo measures the document of a user with two calls,
// as each NOTIFY of a busy lamp builds it.
func BenchmarkDialogInfo(b *testing.B) {
	ch := &Channel{}
	ch.eps = []*endpoint{{client: mustClient(b)}}
	ch.presence.users = map[string]map[string]dialogState{"201": {
		"a1b2c3": {direction: dirRecipient, state: dlgEarly}, "d4e5f6": {direction: dirInitiator, state: dlgConfirmed},
	}}
	b.ReportAllocs()
	for b.Loop() {
		ch.dialogInfo("201", 7)
	}
}

// mustClient makes a SIP client for a benchmark.
func mustClient(b testing.TB) *sipgo.Client {
	ua, _ := sipgo.NewUA()
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		b.Fatal(err)
	}
	return cli
}

// TestInCall checks the line state of a user: in a call while a dialog
// rings or is connected, free after the end.
func TestInCall(t *testing.T) {
	c := &Channel{}
	if c.InCall("201") {
		t.Fatal("in a call with no dialog")
	}
	c.setDialog("201", "a", dialogState{direction: dirRecipient, state: dlgEarly})
	c.setDialog("201", "b", dialogState{direction: dirInitiator, state: dlgConfirmed})
	c.setDialog("201", "a", dialogState{direction: dirRecipient, state: dlgTerminated})
	if !c.InCall("201") || c.InCall("202") {
		t.Fatal("the line state is wrong with one call")
	}
	c.setDialog("201", "b", dialogState{direction: dirInitiator, state: dlgTerminated})
	if c.InCall("201") {
		t.Fatal("in a call after the end")
	}
}

// TestWatchLines checks the line events: the peer and the parent stay
// with the call until its end, and stop ends the events.
func TestWatchLines(t *testing.T) {
	c := &Channel{}
	var got []module.LineEvent
	stop := c.WatchLines(func(e module.LineEvent) { got = append(got, e) })
	c.setDialog("201", "leg1", dialogState{direction: dirRecipient, state: dlgEarly, peer: "+15551234", parent: "call1"})
	c.setDialog("201", "leg1", dialogState{direction: dirRecipient, state: dlgConfirmed})
	c.setDialog("201", "leg1", dialogState{direction: dirRecipient, state: dlgTerminated})
	c.setDialog("202", "out1", dialogState{direction: dirInitiator, state: dlgConfirmed, peer: "600"})
	stop()
	c.setDialog("202", "out1", dialogState{direction: dirInitiator, state: dlgTerminated})
	want := []module.LineEvent{
		{User: "201", ID: "leg1", Parent: "call1", Peer: "+15551234", Incoming: true, State: module.LineRinging},
		{User: "201", ID: "leg1", Parent: "call1", Peer: "+15551234", Incoming: true, State: module.LineConnected},
		{User: "201", ID: "leg1", Parent: "call1", Peer: "+15551234", Incoming: true, State: module.LineEnded},
		{User: "202", ID: "out1", Parent: "out1", Peer: "600", State: module.LineConnected},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}
