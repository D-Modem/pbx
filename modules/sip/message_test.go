package sip

import (
	"context"
	"strings"
	"testing"
	"time"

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
