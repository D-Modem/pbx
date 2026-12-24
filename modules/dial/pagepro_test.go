package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// pressKey sends one key of the caller as an RFC 4733 end packet.
func pressKey(c *testCall, key byte) {
	code, _ := media.EventCode(key)
	f := media.NewFrame(media.G711u20, 0)
	f.Event = true
	f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
	c.pipe.WriteFrame(context.Background(), f)
}

// TestValetPage checks "valet": the caller records, presses "#" and
// hangs up; then the phones get the recording.
func TestValetPage(t *testing.T) {
	l := newDuplexLeg("201")
	a, _, _, _ := setup(t, "app.page", map[string]behaviour{"sip:201": answerAfter(10*time.Millisecond, l)})
	call := newCall()
	done := run(a, call, "sip:201", "valet")
	waitAnswer(t, call)
	// The caller hears the beep. The pipe of the call is one loop, so
	// the test stops to read before it speaks.
	dctx, stopDrain := context.WithCancel(context.Background())
	go func() {
		for {
			f, err := call.pipe.ReadFrame(dctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	time.Sleep(400 * time.Millisecond)
	stopDrain()
	sendFrames(call, 3, 0x42)
	pressKey(call, '#')
	time.Sleep(100 * time.Millisecond) // the app reads the key
	drainCall(call)                    // the two beeps at the end
	if err := wait(t, done); err != nil || call.Cause != 16 {
		t.Fatalf("valet: %v, cause %d", err, call.Cause)
	}
	readLeg(t, l, 0x42)
	a.Close()
	select {
	case <-l.hung:
	case <-time.After(time.Second):
		t.Fatal("the phone was not hung up after the page")
	}
}

// TestPageIntro checks that "sound=" fails softly: a missing file
// gives a page with no sound before it.
func TestPageIntro(t *testing.T) {
	pa := parsePageArgs([]string{"sip:201&sip:202", "say=Attention: the store closes", "sound=/x.wav", "valet"})
	if len(pa.targets) != 2 || pa.say != "Attention: the store closes" || pa.sound != "/x.wav" || !pa.valet {
		t.Fatalf("args: %+v", pa)
	}
	a, _, _, _ := setup(t, "app.page", nil)
	if src, err := a.intro(context.Background(), "", ""); src != nil || err != nil {
		t.Fatal("a sound with no sound and no text")
	}
	if _, err := a.intro(context.Background(), "/no/such.wav", ""); err == nil {
		t.Fatal("no error for a missing file")
	}
}

// TestScheduledPage checks the times of a scheduled page, the errors
// of the configuration, and one page sent by the scheduler.
func TestScheduledPage(t *testing.T) {
	sp := ScheduledPage{Name: "bell", At: "08:30", Days: []string{"mon", "Fri"}, Targets: "sip:201", Say: "Bell"}
	if err := sp.check(); err != nil {
		t.Fatal(err)
	}
	wed := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC) // a Wednesday
	if got, want := sp.next(wed), time.Date(2026, 12, 25, 8, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("next %v, want %v", got, want)
	}
	if got, want := sp.next(time.Date(2026, 12, 25, 8, 30, 0, 0, time.UTC)), time.Date(2026, 12, 28, 8, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("next after the page %v, want %v", got, want)
	}
	for _, bad := range []ScheduledPage{
		{At: "8", Targets: "sip:201", Say: "x"},
		{At: "25:00", Targets: "sip:201", Say: "x"},
		{At: "08:00", Days: []string{"someday"}, Targets: "sip:201", Say: "x"},
		{At: "08:00", Say: "x"},
		{At: "08:00", Targets: "sip:201"},
	} {
		if err := bad.check(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}

	// The scheduler sends a page one second after now.
	l := newDuplexLeg("201")
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: map[string]behaviour{"sip:201": answerAfter(0, l)}}
	sw.AddChannel(ch)
	at := time.Now().Add(time.Second)
	cfg, _ := json.Marshal(map[string]any{"pages": []map[string]any{{"name": "bell", "at": at.Format("15:04"), "targets": "sip:201", "say": "Bell"}}})
	m, err := module.Load("app.page", sw.Host("app.page", func(v any) error { return json.Unmarshal(cfg, v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	// The clock starts just before the page time.
	start := time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, time.Local).Add(-50 * time.Millisecond)
	offset := time.Since(start)
	a.stopPages()
	a.running.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	a.running.Go(func() { a.schedulePages(ctx, func() time.Time { return time.Now().Add(-offset) }) })
	select {
	case <-l.hung:
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduled page did not ring the phone")
	}
	cancel()
	a.running.Wait()
	if len(ch.auto) != 1 || !ch.auto[0] {
		t.Fatalf("auto answer: %v", ch.auto)
	}
}
