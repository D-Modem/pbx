package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/pin"
)

// newDISA makes app.disa with short waits.
func newDISA(t *testing.T, cfg Config) *App {
	t.Helper()
	a := &App{info: disaInfo}
	if err := a.Provision(testHost{module.Credentials{PIN: "4321"}}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Callers = cfg.Callers
	a.cfg.Tries, a.wait, a.failTime = 1, 300*time.Millisecond, 20*time.Millisecond
	a.pin = new(pin.Checker)
	return a
}

// runDISA runs app.disa on a call from a trunk caller. The caller keys
// the digits after the first sound.
func runDISA(t *testing.T, a *App, from string, keys string, args ...string) (error, *moduletest.MediaCall) {
	t.Helper()
	return runAs(t, a, guard.Caller{User: from, Trunk: "pstn"}, keys, args...)
}

// runAs runs the app on a call from a caller. The caller keys the
// digits after the first sound.
func runAs(t *testing.T, a *App, from guard.Caller, keys string, args ...string) (error, *moduletest.MediaCall) {
	t.Helper()
	c := moduletest.NewMediaCall()
	c.From = &from
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		f, err := c.M.Out.ReadFrame(ctx)
		if err != nil {
			return
		}
		f.Release()
		for i := range len(keys) {
			code, _ := media.EventCode(keys[i])
			fr := media.NewFrame(media.G711u20, 0)
			fr.Event, fr.Timestamp = true, uint32(i*1000)
			fr.Payload = media.Event{Code: code, End: true}.Append(fr.Payload)
			c.M.In.WriteFrame(ctx, fr)
		}
		for {
			f, err := c.M.Out.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	return a.Run(ctx, c, args), c
}

// TestDISA checks a log-in and a number, a shared PIN, and an empty
// number.
func TestDISA(t *testing.T) {
	a := newDISA(t, Config{})
	err, _ := runDISA(t, a, "+15551234567", "201#4321#15559876543#", "out")
	g, ok := errors.AsType[*module.Goto](err)
	if !ok || g.Context != "out" || g.Exten != "15559876543" || !g.Caller.Authenticated || g.Caller.User != "201" || g.Caller.Context != "out" {
		t.Fatalf("goto %+v %v", g, err)
	}
	// A shared PIN: only the PIN, for user 201.
	err, _ = runDISA(t, a, "+15551234567", "4321#600#", "out", "user=201")
	if g, ok := errors.AsType[*module.Goto](err); !ok || g.Exten != "600" || g.Caller.User != "201" {
		t.Fatalf("shared PIN: goto %+v %v", g, err)
	}
	// "#" at the dial tone: no number, the call ends.
	if err, c := runDISA(t, a, "+15551234567", "201#4321##", "out"); err != nil || c.Cause != 16 {
		t.Fatalf("no number: %v cause %d", err, c.Cause)
	}
	if err, _ := runDISA(t, a, "+1", "", "user=201"); err == nil {
		t.Error("no context passed")
	}
}

// TestDISABan checks that a caller number that fails two calls is
// refused with no answer, and the list of caller numbers.
func TestDISABan(t *testing.T) {
	a := newDISA(t, Config{})
	for range 2 {
		if err, c := runDISA(t, a, "+15550000000", "201#1111#", "out"); err != nil || c.Cause != causeRejected {
			t.Fatalf("failed log-in: %v cause %d", err, c.Cause)
		}
	}
	err, c := runDISA(t, a, "+15550000000", "201#4321#600#", "out")
	if err != nil || c.Cause != causeRejected || c.Answered {
		t.Fatalf("banned: %v cause %d answered %v", err, c.Cause, c.Answered)
	}
	// Another number still works.
	if err, _ := runDISA(t, a, "+15551111111", "201#4321#600#", "out"); err == nil {
		t.Error("another number: no goto")
	}

	b := newDISA(t, Config{Callers: []string{"+1555123"}})
	if err, c := runDISA(t, b, "+16660000000", "201#4321#600#", "out"); err != nil || c.Answered || c.Cause != causeRejected {
		t.Errorf("not in callers: %v cause %d", err, c.Cause)
	}
	if _, ok := errors.AsType[*module.Goto](func() error { err, _ := runDISA(t, b, "+15551234567", "201#4321#600#", "out"); return err }()); !ok {
		t.Error("in callers: no goto")
	}
}
