package sip

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// TestMessage checks that a MESSAGE goes to the registered phone of
// the user, and the answers for an unknown user, a phone that is not
// registered and a body that is too large.
func TestMessage(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a", "202": "b", "203": "c"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan *sip.Request, 1)
	p201 := newPhone(t, "201", &answerOpts{code: 486, gotMsg: got})
	if res, err := p201.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	p202 := newPhone(t, "202", nil)
	send := func(to, body string) int {
		t.Helper()
		req := sip.NewRequest(sip.MESSAGE, uri(ch, to))
		req.AppendHeader(sip.NewHeader("Content-Type", "text/plain"))
		req.SetBody([]byte(body))
		res, err := p202.cli.Do(ctx, req)
		if err == nil && res.StatusCode == 407 {
			res, err = p202.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "202", Password: "b"})
		}
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if code := send("201", "lunch?"); code != 200 {
		t.Fatalf("MESSAGE: %d", code)
	}
	select {
	case m := <-got:
		if string(m.Body()) != "lunch?" || m.From().Address.User != "202" || m.GetHeader("Content-Type").Value() != "text/plain" {
			t.Fatalf("relayed MESSAGE: %s", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the phone got no MESSAGE")
	}
	for to, want := range map[string]int{"999": 404, "203": 480} {
		if code := send(to, "hi"); code != want {
			t.Errorf("to %s: %d, want %d", to, code, want)
		}
	}
	if code := send("201", strings.Repeat("x", maxMessage+1)); code != 413 {
		t.Errorf("large body: %d, want 413", code)
	}
}

// fakeTexter records the texts that SIP gives to a trunk.
type fakeTexter struct {
	got chan string
	mu  sync.Mutex
	err error // the answer of SendText
}

// ModuleInfo, Scheme and Dial make the fake a channel of the switch.
func (*fakeTexter) ModuleInfo() module.Info { return module.Info{ID: "channel.gsm"} }

// Scheme returns "gsm".
func (*fakeTexter) Scheme() string { return "gsm" }

// Dial fails: the fake has no calls.
func (*fakeTexter) Dial(context.Context, string, module.DialOptions) (module.Leg, error) {
	return nil, &module.DialError{Cause: 34}
}

// SendText records the target and the message.
func (f *fakeTexter) SendText(_ context.Context, target string, t module.Text) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got <- target + " " + t.From + " " + t.ReplyTo + " " + t.Body
	return f.err
}

// fail sets the answer of SendText.
func (f *fakeTexter) fail(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

// TestMessageTrunk checks that a MESSAGE to a number goes to the text
// trunk, and that SendText gives a message from a number to a phone.
func TestMessageTrunk(t *testing.T) {
	ft := &fakeTexter{got: make(chan string, 1)}
	ch := startPBXChannels(t, Config{Users: map[string]string{"201": "a", "202": "b"}, TextTrunk: "gsm@sim1"},
		map[string]core.Context{core.ContextLocal: {Routes: testRoutes}}, ft)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan *sip.Request, 1)
	p201 := newPhone(t, "201", &answerOpts{gotMsg: got})
	if res, err := p201.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	send := func(to, ctype string) int {
		t.Helper()
		req := sip.NewRequest(sip.MESSAGE, uri(ch, to))
		req.AppendHeader(sip.NewHeader("Content-Type", ctype))
		req.SetBody([]byte("hello"))
		res, err := p201.cli.Do(ctx, req)
		if err == nil && res.StatusCode == 407 {
			res, err = p201.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "201", Password: "a"})
		}
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if code := send("+15551234", "text/plain; charset=UTF-8"); code != 200 {
		t.Fatalf("to a number: %d", code)
	}
	if g := <-ft.got; g != "gsm:+15551234@sim1 201 sip:201 hello" {
		t.Fatalf("trunk got %q", g)
	}
	// A message to the inbox of an app goes to the app.
	inbox := make(chan module.Text, 1)
	closeInbox, err := ch.inboxes.OpenInbox("tty-abc", func(t module.Text) { inbox <- t })
	if err != nil {
		t.Fatal(err)
	}
	if code := send("tty-abc", "text/plain"); code != 200 {
		t.Fatalf("to an inbox: %d", code)
	}
	if m := <-inbox; m.From != "201" || m.Body != "hello" || m.To != "tty-abc" {
		t.Errorf("inbox got %+v", m)
	}
	closeInbox()
	if code := send("tty-abc", "text/plain"); code != 404 {
		t.Errorf("to a closed inbox: %d, want 404", code)
	}
	if code := send("*100%23", "text/plain"); code != 200 {
		t.Fatalf("to a USSD code: %d", code)
	}
	if g := <-ft.got; g != "gsm:*100#@sim1 201 sip:201 hello" {
		t.Fatalf("trunk got %q", g)
	}
	if code := send("+15551234", "application/im-iscomposing+xml"); code != 415 {
		t.Errorf("not text: %d, want 415", code)
	}
	ft.fail(module.ErrTextForbidden)
	if code := send("5551234", "text/plain"); code != 403 {
		t.Errorf("forbidden: %d, want 403", code)
	}
	<-ft.got
	ft.fail(errors.New("no network"))
	if code := send("5551234", "text/plain"); code != 503 {
		t.Errorf("failure: %d, want 503", code)
	}
	<-ft.got
	if code := send("bob", "text/plain"); code != 404 {
		t.Errorf("not a number: %d, want 404", code)
	}

	// An SMS to the phone of 201.
	if err := ch.SendText(ctx, "sip:201", module.Text{From: "+15559876", Body: "Hi from GSM"}); err != nil {
		t.Fatal(err)
	}
	m := <-got
	if string(m.Body()) != "Hi from GSM" || m.From().Address.User != "+15559876" {
		t.Fatalf("MESSAGE to the phone: %s", m)
	}
	if err := ch.SendText(ctx, "sip:201", module.Text{From: "*100#", Body: "Balance 5"}); err != nil {
		t.Fatal(err)
	}
	if m := <-got; !strings.Contains(m.From().String(), "*100%23@") {
		t.Fatalf("From of a USSD answer: %s", m.From())
	}
	if err := ch.SendText(ctx, "sip:202", module.Text{From: "+1", Body: "x"}); err == nil {
		t.Error("a phone that is not registered gets a message")
	}
	if err := ch.SendText(ctx, "sip:999@nowhere", module.Text{}); !errors.Is(err, module.ErrNoText) {
		t.Errorf("not a local user: %v", err)
	}
}
