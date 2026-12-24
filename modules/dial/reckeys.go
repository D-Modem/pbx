package dial

import (
	"context"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
)

// The sides that can control the recording with keys (option
// "reckeys").
const (
	recKeysNone   = 0
	recKeysCaller = 1 << 0 // the incoming call
	recKeysCalled = 1 << 1 // the leg that answered
	recKeysBoth   = recKeysCaller | recKeysCalled
)

// defaultRecordKeys is the key sequence that starts, pauses and
// resumes a recording when the configuration sets none.
const defaultRecordKeys = "*1"

// keyGap is the longest time between two keys of one sequence.
const keyGap = 2 * time.Second

// keyTap is an endpoint that watches the RFC 4733 keys that it reads
// for one key sequence. The frames do not change: the far side hears
// the keys too.
type keyTap struct {
	media.Endpoint
	seq   string
	got   chan<- struct{}
	keys  []byte
	last  time.Time // the time of the last key
	stamp uint32    // the timestamp of the last event
	seen  bool
}

// newKeyTap watches ep for seq. Each time the keys of seq come, in
// order and with no more than keyGap between two keys, got gets a
// value. A full got drops the value.
func newKeyTap(ep media.Endpoint, seq string, got chan<- struct{}) *keyTap {
	return &keyTap{Endpoint: ep, seq: seq, got: got}
}

// ReadFrame reads a frame and checks it for a key.
func (t *keyTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err != nil || !f.Event {
		return f, err
	}
	// An event has many packets with one timestamp; the key counts at
	// the first end packet.
	e, perr := media.ParseEvent(f.Payload)
	if perr != nil || !e.End || (t.seen && f.Timestamp == t.stamp) {
		return f, err
	}
	t.stamp, t.seen = f.Timestamp, true
	if d := e.Digit(); d != 0 {
		t.key(d, time.Now())
	}
	return f, err
}

// key adds a key, and signals when the last keys are the sequence.
func (t *keyTap) key(d byte, now time.Time) {
	if now.Sub(t.last) > keyGap {
		t.keys = t.keys[:0]
	}
	t.last = now
	t.keys = append(t.keys, d)
	if len(t.keys) > len(t.seq) {
		t.keys = t.keys[len(t.keys)-len(t.seq):]
	}
	if string(t.keys) == t.seq {
		t.keys = t.keys[:0]
		select {
		case t.got <- struct{}{}:
		default:
		}
	}
}

// parseRecKeys reads the value of the option "reckeys": "" or "both"
// for the two sides, "caller", or "called".
func parseRecKeys(v string) int {
	switch strings.ToLower(v) {
	case "", "both":
		return recKeysBoth
	case "caller":
		return recKeysCaller
	case "called":
		return recKeysCalled
	}
	return recKeysNone
}
