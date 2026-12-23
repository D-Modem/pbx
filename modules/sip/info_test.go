package sip

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
)

// TestInfoKeys checks the bodies of SIP INFO DTMF.
func TestInfoKeys(t *testing.T) {
	for body, want := range map[string]byte{
		"Signal=5\r\nDuration=160\r\n": '5',
		"signal= *\r\n":                '*',
		"Signal=11\r\nDuration=100":    '#',
		"Signal=d":                     'D',
		"Duration=160":                 0,
		"Signal=16":                    0,
		"Signal=x":                     0,
	} {
		if got := relayKey(body); got != want {
			t.Errorf("relayKey(%q) = %q, want %q", body, got, want)
		}
	}
}

// TestInfoDTMF sends a key with SIP INFO to the echo app, and checks
// that it comes back as an RFC 4733 event.
func TestInfoDTMF(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	dlg, m, err := dataCall(t, ch, p, "600", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	send := func(ctype, body string) int {
		t.Helper()
		req := sip.NewRequest(sip.INFO, dlg.InviteRequest.Recipient)
		if ctype != "" {
			req.AppendHeader(sip.NewHeader("Content-Type", ctype))
		}
		req.SetBody([]byte(body))
		res, err := dlg.Do(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if code := send("application/dtmf-relay", "Signal=7\r\nDuration=160\r\n"); code != 200 {
		t.Fatalf("INFO: %d", code)
	}
	for {
		f, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatal("no event back")
		}
		if f.Event {
			e, err := media.ParseEvent(f.Payload)
			if err != nil || e.Digit() != '7' || !e.End {
				t.Fatalf("event %+v %v", e, err)
			}
			f.Release()
			break
		}
		f.Release()
	}
	if code := send("application/media_control+xml", "<x/>"); code != 415 {
		t.Errorf("other body: %d, want 415", code)
	}
	if code := send("", ""); code != 200 {
		t.Errorf("empty INFO: %d, want 200", code)
	}
}
