package sip

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// sharedConfig is a PBX with the shared line 301 of two appearances.
func sharedConfig() Config {
	return Config{Users: map[string]string{"301": "line", "201": "a"}, SharedLines: map[string]SharedLine{"301": {Appearances: 2}}}
}

// subscribeEvent subscribes phone p to an event of a user, and returns
// the status.
//
//   - index: the appearance-index of a Call-Info header; 0 for none.
//   - expires: the Expires header.
func subscribeEvent(ctx context.Context, t *testing.T, ch *Channel, p *phone, password, watched, event string, index, expires int) int {
	t.Helper()
	req := sip.NewRequest(sip.SUBSCRIBE, uri(ch, watched))
	req.AppendHeader(sip.NewHeader("Event", event))
	req.AppendHeader(sip.NewHeader("Expires", fmt.Sprint(expires)))
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", p.user, p.port)))
	if index > 0 {
		req.AppendHeader(sip.NewHeader("Call-Info", fmt.Sprintf("<sip:%s>;appearance-index=%d", ch.LocalAddr().Addr(), index)))
	}
	res, err := p.cli.Do(ctx, req)
	if err == nil && res.StatusCode == 401 {
		res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: p.user, Password: password})
	}
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

// nextCallInfo waits for a call-info NOTIFY and checks that its
// Call-Info header has want.
func nextCallInfo(t *testing.T, c <-chan *sip.Request, want string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case n := <-c:
			if n.GetHeader("Event").Value() != evCallInfo {
				continue
			}
			if h := n.GetHeader("Call-Info"); h != nil && strings.Contains(h.Value(), want) {
				return
			}
		case <-deadline:
			t.Fatalf("no call-info NOTIFY with %q", want)
		}
	}
}

// TestSharedRegistrar checks that each phone of a shared line keeps
// its own binding, and that a usual user keeps one.
func TestSharedRegistrar(t *testing.T) {
	r := newRegistrar(func(u string) bool { return u == "301" })
	r.set("301", Binding{Contact: "sip:301@a"}, time.Minute)
	r.set("301", Binding{Contact: "sip:301@b"}, time.Minute)
	r.set("201", Binding{Contact: "sip:201@a"}, time.Minute)
	r.set("201", Binding{Contact: "sip:201@b"}, time.Minute)
	if n := len(r.getAll("301")); n != 2 {
		t.Fatalf("shared line: %d bindings, want 2", n)
	}
	if b := r.getAll("201"); len(b) != 1 || b[0].Contact != "sip:201@b" {
		t.Fatalf("usual user: %v", b)
	}
	r.set("301", Binding{Contact: "sip:301@b"}, 0)
	if b, ok := r.get("301"); !ok || b.Contact != "sip:301@a" || len(r.getAll("301")) != 1 {
		t.Fatalf("after a removal: %v %v", b, ok)
	}
	r.set("301", Binding{}, 0) // Contact: *
	if _, ok := r.get("301"); ok || len(r.getAll("301")) != 0 {
		t.Fatal("a binding after Contact: *")
	}
}

// TestSharedLineRings checks a call to a shared line: all phones ring,
// the phone that answers gets the call, and the call-info NOTIFY
// shows the appearance alerting, active and idle.
func TestSharedLineRings(t *testing.T) {
	ch := startPBX(t, sharedConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan string, 4)
	answers := newPhone(t, "301", &answerOpts{code: 200, gotTo: got})
	busy := newPhone(t, "301", &answerOpts{code: 486, gotTo: got})
	for _, p := range []*phone{answers, busy} {
		if res, err := p.register(ctx, ch, "line"); err != nil || res.StatusCode != 200 {
			t.Fatalf("register: %v %v", res, err)
		}
	}
	notify := make(chan *sip.Request, 16)
	watcher := newPhone(t, "301", &answerOpts{code: 486, gotNotify: notify})
	if code := subscribeEvent(ctx, t, ch, watcher, "line", "301", evCallInfo, 0, 600); code != 200 {
		t.Fatalf("SUBSCRIBE call-info: %d", code)
	}
	nextCallInfo(t, notify, "appearance-index=*;appearance-state=idle")
	if code := subscribeEvent(ctx, t, ch, watcher, "a", "201", evCallInfo, 0, 600); code != 401 && code != 403 {
		t.Fatalf("call-info of a usual user: %d, want 403", code)
	}

	leg, err := ch.Dial(ctx, "sip:301", module.DialOptions{Formats: []media.Format{media.G711u20}, Mode: media.ModeVoice})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("a phone of the line did not ring")
		}
	}
	nextCallInfo(t, notify, "appearance-index=1;appearance-state=alerting")
	nextCallInfo(t, notify, "appearance-index=1;appearance-state=active")
	leg.Hangup(ctx, 16)
	nextCallInfo(t, notify, "appearance-index=*;appearance-state=idle")
}

// TestLineSeize checks line-seize: a phone takes a free key, another
// phone cannot take the same key, and a phone with no key asked gets
// the next free one until all keys are used.
func TestLineSeize(t *testing.T) {
	ch := startPBX(t, sharedConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b, c := newPhone(t, "301", nil), newPhone(t, "301", nil), newPhone(t, "301", nil)
	if code := subscribeEvent(ctx, t, ch, a, "line", "301", evLineSeize, 1, 15); code != 200 {
		t.Fatalf("seize key 1: %d", code)
	}
	if code := subscribeEvent(ctx, t, ch, b, "line", "301", evLineSeize, 1, 15); code != 403 {
		t.Fatalf("seize a seized key: %d, want 403", code)
	}
	if code := subscribeEvent(ctx, t, ch, b, "line", "301", evLineSeize, 0, 15); code != 200 {
		t.Fatalf("seize any key: %d", code)
	}
	if code := subscribeEvent(ctx, t, ch, c, "line", "301", evLineSeize, 0, 15); code != 403 {
		t.Fatalf("seize with no free key: %d, want 403", code)
	}
	if code := subscribeEvent(ctx, t, ch, a, "line", "301", evLineSeize, 1, 0); code != 200 {
		t.Fatalf("end the seize: %d", code)
	}
	if code := subscribeEvent(ctx, t, ch, c, "line", "301", evLineSeize, 0, 15); code != 200 {
		t.Fatalf("seize after a release: %d", code)
	}
}

// TestSharedHoldRetrieve checks the appearance of a call that a phone
// holds, and the INVITE of another phone that takes it: with the
// appearance-index of the held key, or with Replaces. A retrieval that
// fails gives the key back to the held call.
func TestSharedHoldRetrieve(t *testing.T) {
	ch := &Channel{cfg: sharedConfig()}
	if err := ch.cfg.checkSharedLines(); err != nil {
		t.Fatal(err)
	}
	ch.eps = []*endpoint{{client: mustClient(t)}}
	invite := func(id, contact string, index int, replaces string) *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "500", Host: "pbx"})
		cid := sip.CallIDHeader(id)
		req.AppendHeader(&cid)
		req.AppendHeader(sip.NewHeader("Contact", "<"+contact+">"))
		if index > 0 {
			req.AppendHeader(sip.NewHeader("Call-Info", fmt.Sprintf("<sip:pbx>;appearance-index=%d", index)))
		}
		if replaces != "" {
			req.AppendHeader(sip.NewHeader("Replaces", replaces+";to-tag=1;from-tag=2"))
		}
		return req
	}
	first, _, rep, code := ch.sharedInvite(invite("call-a", "sip:301@a", 0, ""), "301", "")
	if code != 0 || rep != "" || first.index != 1 {
		t.Fatalf("new call: %v %q %d", first, rep, code)
	}
	ch.holdAppearance("call-a", &sdp.Session{SendRecv: "sendonly"})
	if info := ch.callInfo("301"); !strings.Contains(info, "appearance-index=1;appearance-state=held") {
		t.Fatalf("hold: %s", info)
	}
	_, undo, rep, code := ch.sharedInvite(invite("call-b", "sip:301@b", 1, ""), "301", "")
	if code != 0 || rep != "call-a" {
		t.Fatalf("take the held key: %q %d", rep, code)
	}
	undo() // the retrieval failed: the held call keeps the key
	if r, ok := ch.appearanceOf("call-a"); !ok || r.index != 1 {
		t.Fatal("the held call lost its key")
	}
	if _, _, rep, code = ch.sharedInvite(invite("call-c", "sip:301@b", 0, ""), "301", "call-a"); code != 0 || rep != "call-a" {
		t.Fatalf("Replaces: %q %d", rep, code)
	}
	if _, _, _, code = ch.sharedInvite(invite("call-d", "sip:301@b", 0, ""), "301", "no-such-call"); code != 481 {
		t.Fatalf("Replaces of no call: %d, want 481", code)
	}
}

// BenchmarkCallInfo measures the Call-Info header of a shared line of
// 12 keys with 3 calls, as each NOTIFY of the line builds it.
func BenchmarkCallInfo(b *testing.B) {
	ch := &Channel{cfg: Config{SharedLines: map[string]SharedLine{"301": {Appearances: 12}}}}
	ch.eps = []*endpoint{{client: mustClient(b)}}
	for i, s := range []string{scaActive, scaHeld, scaAlerting} {
		ch.takeAppearance("301", i+1, "sip:301@a", fmt.Sprint("call-", i), "sip:500@pbx", s)
	}
	b.ReportAllocs()
	for b.Loop() {
		ch.callInfo("301")
	}
}
