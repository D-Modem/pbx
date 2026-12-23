package dial

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// setupFax loads app.dial with fax detection in a mode, and a target
// 201 that answers at once with leg.
func setupFax(t *testing.T, mode string, leg module.Leg) *App {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sw.AddChannel(&fakeChannel{targets: map[string]behaviour{"sip:201": answerAfter(0, leg)}})
	raw := `{"fax": {"context": "fax", "mode": "` + mode + `"}}`
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(raw), v) }))
	if err != nil {
		t.Fatal(err)
	}
	return m.(*App)
}

// sendCNG writes the calling tone of a fax into the audio of the call
// until ctx ends.
func sendCNG(ctx context.Context, ep media.Endpoint) {
	amp := tone.Amplitude(-15)
	for n := 0; ctx.Err() == nil; n++ {
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			f.Payload[i] = g711.EncodeULaw(int16(amp * math.Sin(2*math.Pi*tone.FaxCNG*float64(n*160+i)/8000)))
		}
		if ep.WriteFrame(ctx, f) != nil {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// runDialled runs the app with 201 as the dialled number.
func runDialled(a *App, call module.Call, args ...string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- a.Run(module.WithDialled(context.Background(), "201"), call, args) }()
	return done
}

// wantFax checks that the app sent the call to the fax context.
func wantFax(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		var g *module.Goto
		if !errors.As(err, &g) || g.Context != "fax" || g.Exten != "201" {
			t.Fatalf("result %v, want goto fax,201", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the app did not return")
	}
}

// TestFaxOnHangup checks that a fax caller goes to the fax context when
// the person hangs up, and not before.
func TestFaxOnHangup(t *testing.T) {
	leg := newLeg("phone")
	a := setupFax(t, FaxOnHangup, leg)
	call := newCall()
	done := runDialled(a, call, "sip:201", "nocn")
	waitAnswer(t, call)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sendCNG(ctx, call.pipe)
	// The tone lasts long enough for the detector; the call stays up.
	select {
	case err := <-done:
		t.Fatalf("the app returned before the hang-up: %v", err)
	case <-time.After(time.Second):
	}
	leg.drop() // the person hangs up
	wantFax(t, done)
	if call.Cause != 0 {
		t.Errorf("the incoming call was hung up with cause %d", call.Cause)
	}
}

// TestFaxNow checks that mode "now" ends the leg of the person at the
// tone.
func TestFaxNow(t *testing.T) {
	leg := newLeg("phone")
	a := setupFax(t, FaxNow, leg)
	call := newCall()
	done := runDialled(a, call, "sip:201", "nocn")
	waitAnswer(t, call)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sendCNG(ctx, call.pipe)
	wantFax(t, done)
	select {
	case <-leg.hung:
	case <-time.After(2 * time.Second):
		t.Fatal("the leg of the person was not hung up")
	}
}

// TestFaxConfig checks the defaults and a bad mode.
func TestFaxConfig(t *testing.T) {
	c := FaxConfig{Context: "fax"}
	if err := c.check(); err != nil || c.Listen != defaultFaxListen || c.Mode != FaxOnHangup {
		t.Errorf("defaults: %+v %v", c, err)
	}
	if err := (&FaxConfig{Context: "fax", Mode: "later"}).check(); err == nil {
		t.Error("a bad mode is accepted")
	}
}
