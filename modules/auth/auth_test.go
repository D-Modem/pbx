package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/otp"
	"github.com/D-Modem/pbx/service/pin"
)

// testHost is a host with a directory of one user, 201.
type testHost struct{ creds module.Credentials }

func (testHost) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (testHost) Decode(any) error     { return nil }
func (h testHost) Credentials(user string) (module.Credentials, bool) {
	return h.creds, user == "201"
}

// run starts the app on a test call. When the first sound arrives, the
// caller keys the digits. It returns the error of Run and the call.
func run(t *testing.T, a *App, keys string) (error, *moduletest.MediaCall) {
	t.Helper()
	return runArgs(context.Background(), a, keys, "local", "600")
}

// runArgs is run with a context and the arguments of the app.
func runArgs(parent context.Context, a *App, keys string, args ...string) (error, *moduletest.MediaCall) {
	c := moduletest.NewMediaCall()
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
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
		for { // drain the sound of the app
			f, err := c.M.Out.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	return a.Run(ctx, c, args), c
}

// newApp makes an app with short waits and its own checker.
func newApp(t *testing.T, creds module.Credentials, now time.Time) *App {
	a := new(App)
	if err := a.Provision(testHost{creds}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Tries, a.wait, a.failTime = 1, 300*time.Millisecond, 20*time.Millisecond
	a.pin, a.now = new(pin.Checker), func() time.Time { return now }
	return a
}

func TestLogin(t *testing.T) {
	secret := otp.NewSecret()
	key, _ := otp.ParseSecret(secret)
	now := time.Now()
	a := newApp(t, module.Credentials{PIN: "4321", TOTP: secret}, now)

	err, c := run(t, a, "201#4321"+otp.TOTP(key, now)+"#")
	g, ok := errors.AsType[*module.Goto](err)
	if !ok {
		t.Fatalf("err %v, want a Goto", err)
	}
	if g.Context != "local" || g.Exten != "600" || g.Caller == nil || !g.Caller.Authenticated || g.Caller.User != "201" {
		t.Errorf("goto %+v caller %+v", g, g.Caller)
	}
	if !c.Answered {
		t.Error("the call was not answered")
	}
}

func TestLoginFails(t *testing.T) {
	now := time.Now()
	for _, keys := range []string{"201#1111#", "202#4321#", ""} {
		a := newApp(t, module.Credentials{PIN: "4321"}, now)
		err, c := run(t, a, keys)
		if err != nil || c.Cause != causeRejected {
			t.Errorf("keys %q: err %v, cause %d", keys, err, c.Cause)
		}
	}
}
