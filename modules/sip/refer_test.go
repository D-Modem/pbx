package sip

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// TestParseReferTo checks the blind and attended forms of Refer-To and
// the values that are not valid.
func TestParseReferTo(t *testing.T) {
	for _, c := range []struct {
		in, target, replaces string
		bad                  bool
	}{
		{in: "<sip:300@pbx.example>", target: "300"},
		{in: `"Park" <sip:701@10.0.0.1:5060;transport=udp>`, target: "701"},
		{in: "sip:300;user=phone@pbx", target: "300"},
		{in: "SIP:%2A72@pbx", target: "*72"},
		{in: "<sip:301@pbx?Replaces=abc%40phone%3Bto-tag%3D1%3Bfrom-tag%3D2>", replaces: "abc@phone"},
		{in: "<sip:301@pbx?replaces=xyz>", replaces: "xyz"},
		{in: "<sip:pbx>", bad: true},
		{in: "<tel:300>", bad: true},
		{in: "<sip:300@pbx", bad: true},
		{in: "<sip:301@pbx?Replaces=%3Bto-tag%3D1>", bad: true},
	} {
		target, replaces, err := parseReferTo(c.in)
		if (err != nil) != c.bad || target != c.target || replaces != c.replaces {
			t.Errorf("%q: %q %q %v", c.in, target, replaces, err)
		}
	}
}

// refer sends a REFER in a dialog and returns the status.
func refer(t *testing.T, do func(context.Context, *sip.Request) (*sip.Response, error), target sip.Uri, referTo string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.REFER, target)
	req.AppendHeader(sip.NewHeader("Refer-To", referTo))
	res, err := do(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

// TestReferBlind calls 201 to 202, and transfers 202 to 203 with a
// REFER from 201. 201 gets the result in a NOTIFY and a BYE.
func TestReferBlind(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a", "202": "b", "203": "c"}})
	notify := make(chan *sip.Request, 1)
	got203 := make(chan string, 1)
	answered := make(chan *sipgo.DialogServerSession, 1)
	p1 := newPhone(t, "201", &answerOpts{code: 486, gotNotify: notify})
	p2 := newPhone(t, "202", &answerOpts{code: 200})
	p3 := newPhone(t, "203", &answerOpts{code: 200, gotTo: got203, gotDlg: answered})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for p, pw := range map[*phone]string{p1: "a", p2: "b", p3: "c"} {
		if res, err := p.register(ctx, ch, pw); err != nil || res.StatusCode != 200 {
			t.Fatalf("register %s: %v %v", p.user, res, err)
		}
	}
	dlg, m, err := dataCall(t, ch, p1, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	echoFrames(t, m, 5)

	if code := refer(t, dlg.Do, uri(ch, "202"), "<sip:pbx>"); code != 400 {
		t.Fatalf("a Refer-To with no user: %d, want 400", code)
	}
	to := uri(ch, "203")
	if code := refer(t, dlg.Do, uri(ch, "202"), "<"+to.String()+">"); code != 202 {
		t.Fatalf("REFER: %d, want 202", code)
	}
	select {
	case n := <-notify:
		if !strings.HasPrefix(string(n.Body()), "SIP/2.0 200") || n.GetHeader("Event").Value() != "refer" {
			t.Fatalf("NOTIFY: %s", n.Body())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no NOTIFY")
	}
	select {
	case <-dlg.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("201 got no BYE after the transfer")
	}
	select {
	case to := <-got203:
		if to != "203" {
			t.Fatalf("INVITE to %q", to)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("202 was not transferred to 203")
	}
	select {
	case d := <-answered: // 202 talks to 203; 203 hangs up
		bctx, bcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer bcancel()
		if err := d.Bye(bctx); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("203 did not answer")
	}
}

// BenchmarkParseReferTo measures the parse of an attended Refer-To.
func BenchmarkParseReferTo(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		parseReferTo("<sip:301@pbx?Replaces=abc%40phone%3Bto-tag%3D1%3Bfrom-tag%3D2>")
	}
}
