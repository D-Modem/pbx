package dial

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module/moduletest"
)

// sendFrames sends n voice frames of the caller, with one payload
// byte of value v.
func sendFrames(c *testCall, n int, v byte) {
	for i := range n {
		f := media.NewFrame(media.G711u20, 160)
		for j := range f.Payload {
			f.Payload[j] = v
		}
		f.Seq = uint16(i)
		c.pipe.WriteFrame(context.Background(), f)
	}
}

// duplexLeg is a leg with one pipe in each direction, so that the test
// reads what the app writes, and the app reads what the phone sends.
type duplexLeg struct {
	*fakeLeg
	m moduletest.Duplex
}

func newDuplexLeg(id string) *duplexLeg {
	return &duplexLeg{fakeLeg: newLeg(id), m: moduletest.Duplex{In: media.NewPipe(media.G711u20, 4), Out: media.NewPipe(media.G711u20, 100)}}
}

func (l *duplexLeg) Media() media.Endpoint { return l.m }

// Hangup ends the leg: the app reads no more.
func (l *duplexLeg) Hangup(ctx context.Context, cause int) error {
	l.dropOnce.Do(l.m.In.Close)
	return l.fakeLeg.Hangup(ctx, cause)
}

// readLeg reads frames that the app wrote to a leg, until it finds one
// with payload byte v.
func readLeg(t *testing.T, l *duplexLeg, v byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		f, err := l.m.Out.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("leg %s: no page audio: %v", l.id, err)
		}
		got := f.Payload[0]
		f.Release()
		if got == v {
			return
		}
	}
}

// TestPage checks that the phones that answer hear the caller, that
// each Dial asks for auto answer, and that the page ends when the
// caller hangs up.
func TestPage(t *testing.T) {
	l1, l2 := newDuplexLeg("201"), newDuplexLeg("202")
	a, _, ch, _ := setup(t, "app.page", map[string]behaviour{
		"sip:201": answerAfter(10*time.Millisecond, l1),
		"sip:202": answerAfter(30*time.Millisecond, l2),
		"sip:203": fails(17),
	})
	call := newCall()
	done := run(a, call, "sip:201&sip:202", "sip:203")
	waitAnswer(t, call)
	// The beep of the caller.
	go func() {
		for {
			f, err := call.pipe.ReadFrame(context.Background())
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	time.Sleep(400 * time.Millisecond) // both phones answer; the beep ends
	go sendFrames(call, 3, 0x55)
	readLeg(t, l1, 0x55)
	readLeg(t, l2, 0x55)
	call.pipe.Close() // the caller hangs up
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	for _, l := range []*duplexLeg{l1, l2} {
		select {
		case <-l.hung:
		case <-time.After(time.Second):
			t.Fatalf("leg %s not hung up", l.id)
		}
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.auto) != 3 || slices.Contains(ch.auto, false) {
		t.Fatalf("auto answer: %v", ch.auto)
	}
}

// TestPageNoAnswer checks that a page that no phone answers ends with
// "no answer", and that the page ends when all phones hang up.
func TestPageNoAnswer(t *testing.T) {
	a, _, _, _ := setup(t, "app.page", map[string]behaviour{"sip:201": fails(17)})
	call := newCall()
	if err := wait(t, run(a, call, "sip:201", "sip:202")); err != nil || call.Cause != causeNoAnswer {
		t.Fatalf("no answer: %v, cause %d", err, call.Cause)
	}

	l := newLeg("201")
	a, _, _, _ = setup(t, "app.page", map[string]behaviour{"sip:201": answerAfter(0, l)})
	call = newCall()
	done := run(a, call, "sip:201")
	waitAnswer(t, call)
	go func() {
		for {
			f, err := call.pipe.ReadFrame(context.Background())
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	time.Sleep(400 * time.Millisecond)
	l.drop() // the phone hangs up
	if err := wait(t, done); err != nil || call.Cause != 16 {
		t.Fatalf("all phones gone: %v, cause %d", err, call.Cause)
	}
}

// TestIntercom checks that the option "intercom" of app.dial asks for
// auto answer.
func TestIntercom(t *testing.T) {
	l := newLeg("201")
	a, _, ch, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, l)})
	call := newCall()
	done := run(a, call, "sip:201", "intercom", "nocn")
	waitAnswer(t, call)
	l.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if len(ch.auto) != 1 || !ch.auto[0] {
		t.Fatalf("auto answer: %v", ch.auto)
	}
}
