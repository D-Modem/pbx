package dahdi

import (
	"time"

	"github.com/D-Modem/pbx/media"
)

// HookOp is a hook operation of an analog port (DAHDI_HOOK).
type HookOp int

// The hook operations that an FXS port uses.
const (
	HookOnHook  HookOp = 0 // remove the loop current for a moment: disconnect supervision
	HookOffHook HookOp = 1 // the usual state of a port with a call
	HookRing    HookOp = 5 // start the ring cadence
	HookRingOff HookOp = 6 // stop the ring
)

// EventKind is the kind of a signal event of an analog port.
type EventKind int

// The events of an FXS port (DAHDI_EVENT_*).
const (
	EventOnHook    EventKind = 1  // the phone went on hook
	EventOffHook   EventKind = 2  // the phone went off hook
	EventFlash     EventKind = 3  // a hook flash
	EventRingerOn  EventKind = 10 // a ring burst starts
	EventRingerOff EventKind = 11 // a ring burst ends
	EventBits      EventKind = 13 // the received ABCD bits of a CAS channel changed
	EventRemoved   EventKind = 20 // the card is gone
	EventPulse     EventKind = 1 << 16
)

// Event is a signal event of an analog port.
type Event struct {
	Kind EventKind
	// Digit is the digit of EventPulse: a key of a rotary dial.
	Digit byte
}

// decodeEvent reads the value of DAHDI_GETEVENT. The pulse and DTMF
// events carry the digit in the low bits.
func decodeEvent(v int) Event {
	switch {
	case v&int(EventPulse) != 0:
		return Event{Kind: EventPulse, Digit: byte(v & 0xff)}
	case v&(1<<17|1<<18) != 0:
		return Event{Kind: EventKind(v &^ 0xff)} // DTMF events: the module detects keys itself
	}
	return Event{Kind: EventKind(v)}
}

// MaxCadence is the largest number of on and off times of a ring
// cadence (DAHDI_MAX_CADENCE).
const MaxCadence = 16

// fxsFile is the part of a DAHDI channel file that an FXS port uses.
type fxsFile interface {
	file
	// hook does a hook operation.
	hook(op HookOp) error
	// cadence sets the ring cadence: times in ms, on and off in turn,
	// with 0 after the last.
	cadence(c *[MaxCadence]int32) error
	// onHookTransfer sends the audio to the phone while it is on hook,
	// for ms milliseconds.
	onHookTransfer(ms int) error
	// vmwi sets the message waiting lamp: the number of new messages.
	vmwi(n int) error
}

// FXS is an analog port that gives a phone a line: the loop current,
// the ring and the audio. It is an endpoint of G.711 audio in 20 ms
// frames (media.Endpoint). The signal events come on Events while a
// goroutine reads the audio.
type FXS struct {
	BChannel
	eventQueue
	ctl fxsFile
}

// newFXS makes a port on an open channel file.
func newFXS(f fxsFile, format media.Format) *FXS {
	return &FXS{BChannel: BChannel{f: f, format: format}, eventQueue: newEventQueue(), ctl: f}
}

// eventQueue is the queue of the signal events of a channel. FXS and
// CAS have one.
type eventQueue struct{ events chan Event }

// newEventQueue makes an empty queue.
func newEventQueue() eventQueue { return eventQueue{events: make(chan Event, 16)} }

// Events returns the signal events. They come only while a goroutine
// reads the audio, because the driver gives them with the reads.
func (q eventQueue) Events() <-chan Event { return q.events }

// event queues an event. If nobody takes the events, the oldest is
// kept and the new one is dropped.
//
//   - v: the value of DAHDI_GETEVENT.
func (q eventQueue) event(v int) {
	select {
	case q.events <- decodeEvent(v):
	default:
	}
}

// Hook does a hook operation: ring, stop the ring, or disconnect.
func (p *FXS) Hook(op HookOp) error { return p.ctl.hook(op) }

// SetCadence sets the ring cadence of the port: on and off times in
// turn, at most MaxCadence. Each time is rounded to whole ms.
func (p *FXS) SetCadence(c []time.Duration) error {
	var raw [MaxCadence]int32
	for i, d := range c[:min(len(c), MaxCadence)] {
		raw[i] = int32(max(d/time.Millisecond, 1))
	}
	return p.ctl.cadence(&raw)
}

// OnHookTransfer lets the audio go to the phone while it is on hook,
// for the data of the caller ID or the message waiting indication.
func (p *FXS) OnHookTransfer(d time.Duration) error {
	return p.ctl.onHookTransfer(int(d / time.Millisecond))
}

// SetVMWI sets the message waiting lamp of the port, on the cards that
// have a lamp voltage: n is the number of new messages; 0 turns it off.
func (p *FXS) SetVMWI(n int) error { return p.ctl.vmwi(n) }
