package sip

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// echoEvent sends the packets of one DTMF digit on m and checks that
// each one comes back as the same event.
func echoEvent(t *testing.T, m *rtp.Session, digit byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, _ := media.EventCode(digit)
	for i, e := range []media.Event{{Code: code, Volume: 10, Duration: 160}, {Code: code, Volume: 10, Duration: 320}, {Code: code, End: true, Volume: 10, Duration: 480}} {
		f := media.NewFrame(m.Format(), 0)
		f.Payload = e.Append(f.Payload)
		f.Event, f.Marker = true, i == 0
		f.Seq, f.Timestamp = uint16(1000+i), 8000 // one timestamp for all packets of an event
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ev, err := media.ParseEvent(got.Payload)
		if !got.Event || err != nil || ev != e || got.Marker != (i == 0) {
			t.Fatalf("packet %d: event %v %+v marker %v, want %+v", i, got.Event, ev, got.Marker, e)
		}
		got.Release()
	}
}

// TestDTMFEcho sends a digit to the echo app.
func TestDTMFEcho(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201", nil)
	dlg, m, err := dataCall(t, ch, p, "600", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 3)
	echoEvent(t, m, '5')
	echoFrames(t, m, 3)
}

// TestDTMFBridge sends digits through a bridged call: 201 calls 202,
// and 202 echoes the events back through D-PBX.
func TestDTMFBridge(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200})
	dlg, m, err := dataCall(t, ch, p1, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	echoFrames(t, m, 3)
	for _, d := range []byte("1#") {
		echoEvent(t, m, d)
	}
}
