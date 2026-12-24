package voicemail

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// dialer is an Originator that records the calls. The first noAnswer
// calls fail; the next calls answer and end at once.
type dialer struct {
	mu       sync.Mutex
	noAnswer int
	calls    []string // "target dest user context"
	answered chan struct{}
}

func (d *dialer) originate(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, target+" "+dest+" "+c.User+" "+c.Context)
	if len(d.calls) <= d.noAnswer {
		return "", nil, &module.DialError{Cause: 18, Text: "no answer"}
	}
	done := make(chan error, 1)
	done <- nil
	close(d.answered)
	return "leg", done, nil
}

func (d *dialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

// notifySpool makes a spool with notify on box 201, and short units of
// time.
func notifySpool(t *testing.T, d *dialer, n Notify) *Spool {
	t.Helper()
	s, _ := newSpool(t, Config{Boxes: map[string]Box{"201": {Notify: &n}, "202": {}}})
	s.SetOriginator(d.originate)
	s.notify.retry, s.notify.delay = time.Millisecond, time.Millisecond
	t.Cleanup(func() { s.Close() })
	return s
}

// TestNotifyCalls checks the tries: two calls with no answer, then a
// call that answers. A second message during the series gives no new
// series, and a box with no notify gets no call.
func TestNotifyCalls(t *testing.T) {
	d := &dialer{noAnswer: 2, answered: make(chan struct{})}
	s := notifySpool(t, d, Notify{Target: "sip:+15551234567@pstn", Delay: 5, Retry: 5})
	ctx := context.Background()
	for range 2 {
		if err := s.Save(ctx, "201", module.VoicemailMessage{From: "202", Time: time.Now()}, tone(8000)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Save(ctx, "202", module.VoicemailMessage{From: "201", Time: time.Now()}, tone(8000)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.answered:
	case <-time.After(5 * time.Second):
		t.Fatalf("no answered call; %d calls", d.count())
	}
	s.Close()
	if d.count() != 3 {
		t.Fatalf("%d calls, want 3: %q", d.count(), d.calls)
	}
	if want := "sip:+15551234567@pstn 201 vmnotify vmnotify"; d.calls[0] != want {
		t.Fatalf("call %q, want %q", d.calls[0], want)
	}
}

// TestNotifyHeard checks that the calls stop when the user hears the
// messages from another phone.
func TestNotifyHeard(t *testing.T) {
	d := &dialer{noAnswer: 100, answered: make(chan struct{})}
	s := notifySpool(t, d, Notify{Target: "sip:+15551234567@pstn", Tries: 5, Retry: 50})
	ctx := context.Background()
	if err := s.Save(ctx, "201", module.VoicemailMessage{From: "202", Time: time.Now()}, tone(8000)); err != nil {
		t.Fatal(err)
	}
	for d.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	ms, _ := s.Messages("201")
	if err := s.MarkOld("201", ms[0].ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if n := d.count(); n != 1 {
		t.Fatalf("%d calls after the message was heard, want 1", n)
	}
}

// TestNotifyConfig checks the defaults and the errors of the setting.
func TestNotifyConfig(t *testing.T) {
	n := Notify{Target: "sip:201"}
	if err := n.defaults("201"); err != nil {
		t.Fatal(err)
	}
	if n != (Notify{Target: "sip:201", Context: "vmnotify", Tries: 3, Retry: 10, Ring: 45}) {
		t.Fatalf("defaults: %+v", n)
	}
	for _, bad := range []Notify{{}, {Target: "201"}, {Target: "sip:201", Tries: -1}} {
		if err := bad.defaults("201"); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	boxes := map[string]Box{"201": {Notify: &Notify{Target: "sip:201"}}}
	if _, err := New(Config{Dir: t.TempDir(), Boxes: boxes}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if boxes["201"].Notify.Tries != 0 {
		t.Fatal("New changed the configuration of the caller")
	}
}
