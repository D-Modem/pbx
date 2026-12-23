package iax

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// host is a test module host with a JSON configuration.
type host struct{ cfg any }

// Logger returns the default logger.
func (host) Logger() *slog.Logger { return slog.Default() }

// Decode copies the configuration into v.
func (h host) Decode(v any) error {
	b, err := json.Marshal(h.cfg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// echoRouter answers each call and sends its audio back.
type echoRouter struct {
	dests   chan string
	callers chan module.Call
}

// Route answers and echoes until the call ends.
func (r *echoRouter) Route(ctx context.Context, call module.Call, dest string) error {
	r.dests <- dest
	r.callers <- call
	if dest == "busy" {
		return &module.DialError{Cause: 17, Text: "busy"}
	}
	if err := call.Ring(ctx); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	m := call.Media()
	for {
		f, err := m.ReadFrame(ctx)
		if err != nil {
			return nil
		}
		m.WriteFrame(ctx, f)
	}
}

// start makes a channel on a free loopback port and receives calls.
func start(t *testing.T, cfg Config) (*Channel, *echoRouter) {
	t.Helper()
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	c := new(Channel)
	if err := c.Provision(host{cfg}); err != nil {
		t.Fatal(err)
	}
	r := &echoRouter{dests: make(chan string, 10), callers: make(chan module.Call, 10)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, r); close(done) }()
	t.Cleanup(func() { cancel(); c.Close(); <-done })
	return c, r
}

// echo sends n frames on m and checks that each comes back.
func echo(t *testing.T, m media.Endpoint, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := range n {
		f := media.NewFrame(m.Format(), 160)
		for j := range f.Payload {
			f.Payload[j] = byte(i + j)
		}
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if len(got.Payload) != 160 || got.Payload[5] != byte(i+5) {
			t.Fatalf("frame %d: wrong payload", i)
		}
		got.Release()
	}
}

// pair starts a PBX with user "b", and a second channel with a trunk
// "pbx" to it as user "b".
func pair(t *testing.T, register bool, secret string) (pbx, phone *Channel, pr, phr *echoRouter) {
	pbx, pr = start(t, Config{Users: map[string]string{"b": "secret-b"}})
	phone, phr = start(t, Config{Trunks: map[string]TrunkConfig{
		"pbx": {Host: pbx.LocalAddr().String(), User: "b", Secret: secret, Register: register},
	}})
	return
}

// TestCallToTrunk makes a call with a call token and MD5
// authentication, and checks the audio both ways.
func TestCallToTrunk(t *testing.T) {
	_, phone, pr, _ := pair(t, false, "secret-b")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	leg, err := phone.Dial(ctx, "iax:600@pbx", module.DialOptions{From: "201"})
	if err != nil {
		t.Fatal(err)
	}
	if d := <-pr.dests; d != "600" {
		t.Errorf("dest %q, want 600", d)
	}
	in := <-pr.callers
	if c := in.Caller(); !c.Authenticated || c.User != "b" {
		t.Errorf("caller %+v, want user b", c)
	}
	echo(t, leg.Media(), 20)
	leg.Hangup(ctx, 16)
	select {
	case <-in.(*call).Ended():
	case <-time.After(5 * time.Second):
		t.Fatal("the PBX did not see the hangup")
	}
}

// TestWrongSecret checks that a wrong secret fails the call.
func TestWrongSecret(t *testing.T) {
	_, phone, _, _ := pair(t, false, "wrong")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := phone.Dial(ctx, "iax:600@pbx", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 21 {
		t.Fatalf("err %v, want cause 21", err)
	}
}

// TestBusy checks the cause of a route that fails before the answer.
func TestBusy(t *testing.T) {
	_, phone, _, _ := pair(t, false, "secret-b")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := phone.Dial(ctx, "iax:busy@pbx", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 41 {
		t.Fatalf("err %v, want cause 41", err)
	}
}

// TestRegisterAndCallPhone registers a phone, and calls it from the
// PBX.
func TestRegisterAndCallPhone(t *testing.T) {
	pbx, _, _, phr := pair(t, true, "secret-b")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := pbx.Registered("b"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not registered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	leg, err := pbx.Dial(ctx, "iax:b", module.DialOptions{From: "300"})
	if err != nil {
		t.Fatal(err)
	}
	if d := <-phr.dests; d != "b" {
		t.Errorf("dest %q, want b", d)
	}
	if c := (<-phr.callers).Caller(); c.Trunk != "pbx" || c.User != "300" {
		t.Errorf("caller %+v, want trunk pbx, user 300", c)
	}
	echo(t, leg.Media(), 10)
	if _, err := pbx.Dial(ctx, "iax:c", module.DialOptions{}); err == nil {
		t.Error("a call to a phone that is not registered did not fail")
	}
}

// TestDTMF sends a key from a leg to the echo app and back.
func TestDTMF(t *testing.T) {
	_, phone, _, _ := pair(t, false, "secret-b")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	leg, err := phone.Dial(ctx, "iax:600@pbx", module.DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := leg.Media()
	f := media.NewFrame(m.Format(), 0)
	f.Event, f.Timestamp = true, 1234
	f.Payload = media.Event{Code: 5, End: true, Duration: 800}.Append(f.Payload)
	m.WriteFrame(ctx, f)
	for {
		got, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.Event {
			if e, _ := media.ParseEvent(got.Payload); e.Digit() != '5' {
				t.Fatalf("got key %c, want 5", e.Digit())
			}
			return
		}
	}
}

// TestUnknownUser checks that an unknown user gets a challenge, then a
// refusal.
func TestUnknownUser(t *testing.T) {
	pbx, _ := start(t, Config{Users: map[string]string{"b": "secret-b"}})
	phone, _ := start(t, Config{Trunks: map[string]TrunkConfig{"pbx": {Host: pbx.LocalAddr().String(), User: "nobody", Secret: "x"}}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := phone.Dial(ctx, "iax:600@pbx", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 21 {
		t.Fatalf("err %v, want cause 21", err)
	}
	if _, err := phone.register(phone.trunks["pbx"]); err == nil {
		t.Fatal("an unknown user registered")
	}
}
