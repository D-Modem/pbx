package sip

import (
	"context"
	"testing"
	"time"
)

// TestMeetPass checks the one-time password of the meeting page: it
// is good for one INVITE, not for a REGISTER, and not after its time.
func TestMeetPass(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pass := ch.MeetPass("201")
	if res, err := p.register(ctx, ch, pass); err != nil || res.StatusCode == 200 {
		t.Fatalf("REGISTER with the pass: %v %v", res, err)
	}
	dlg, _, err := dataCall(t, ch, p, "600", pass)
	if err != nil {
		t.Fatalf("INVITE with the pass: %v", err)
	}
	dlg.Bye(ctx)
	if _, _, err := dataCall(t, ch, p, "600", pass); err == nil {
		t.Fatal("the pass is good for a second INVITE")
	}

	pass = "old-pass"
	ch.passes.Store("201", &meetPass{password: pass, expires: time.Now().Add(-time.Second)})
	if _, _, err := dataCall(t, ch, p, "600", pass); err == nil {
		t.Fatal("an old pass is good")
	}
	if _, ok := ch.passes.Load("201"); ok {
		t.Error("the old pass is not removed")
	}
}
