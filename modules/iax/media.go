package iax

import (
	"context"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/iax"
)

// frameDepth is the number of received frames that wait for the reader.
const frameDepth = 50

// endpoint is the audio of an IAX2 call (media.Endpoint). Voice goes in
// mini frames, with a full voice frame at the start and when the
// timestamp passes a multiple of 65536 ms. DTMF goes in DTMF frames.
type endpoint struct {
	p      *pcall
	format media.Format
	bit    uint64 // the IAX2 format bit of format

	in       chan *media.Frame
	done     chan struct{}
	stop     sync.Once
	seq      uint16 // the sequence number of the next received frame
	eventSeq uint32 // the timestamp of the last DTMF frame received

	wmu       sync.Mutex // for the write direction
	sentFull  bool       // a full voice frame was sent
	lastVoice uint32     // the timestamp of the last voice frame sent
	lastEvent uint32     // the timestamp of the last event sent, to send each key once
	buf       []byte
}

// newEndpoint makes the audio of a call in one IAX2 format.
func newEndpoint(p *pcall, bit uint64) *endpoint {
	f, _ := iax.MediaFormat(bit)
	return &endpoint{p: p, format: f, bit: bit, in: make(chan *media.Frame, frameDepth), done: make(chan struct{})}
}

// Format returns the format of the call.
func (e *endpoint) Format() media.Format { return e.format }

// ReadFrame returns the next voice or DTMF frame.
func (e *endpoint) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case f := <-e.in:
		return f, nil
	case <-e.done:
		return nil, media.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// put gives a frame to the reader. If the reader is late, the frame is
// dropped. The pcall lock is held.
func (e *endpoint) put(f *media.Frame) {
	select {
	case e.in <- f:
	default:
		f.Release()
	}
}

// voice gives received audio to the reader.
//
//   - data: the payload; voice copies it.
//   - ts: the timestamp of the frame, in milliseconds.
func (e *endpoint) voice(data []byte, ts uint32) {
	if len(data) == 0 || len(data) > media.MaxPayload {
		return
	}
	f := media.NewFrame(e.format, len(data))
	copy(f.Payload, data)
	f.Seq, f.Timestamp = e.seq, ts*uint32(e.format.Clock()/1000)
	e.seq++
	e.put(f)
}

// digit gives a received DTMF key to the reader as an RFC 4733 end
// event.
func (e *endpoint) digit(d byte) {
	code, ok := media.EventCode(d)
	if !ok {
		return
	}
	f := media.NewFrame(e.format, 0)
	e.eventSeq++
	f.Event, f.Marker, f.Timestamp = true, true, e.eventSeq
	f.Payload = media.Event{Code: code, End: true, Volume: 10, Duration: 800}.Append(f.Payload)
	e.put(f)
}

// WriteFrame sends a frame to the far end. A frame in another codec
// and a comfort noise frame are dropped.
func (e *endpoint) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	select {
	case <-e.done:
		return media.ErrClosed
	default:
	}
	if f.Event {
		e.writeEvent(f)
		return nil
	}
	if f.CN || f.Format.Codec != e.format.Codec {
		return nil
	}
	e.wmu.Lock()
	defer e.wmu.Unlock()
	p := e.p
	p.mu.Lock()
	ts := p.ts()
	if !e.sentFull || ts>>16 != e.lastVoice>>16 {
		// The far end needs the full timestamp and the format.
		e.sentFull = true
		e.lastVoice = ts
		p.sendLocked(iax.TypeVoice, e.bit, append([]byte(nil), f.Payload...), ts)
		p.mu.Unlock()
		return nil
	}
	e.lastVoice = ts
	local := p.local
	p.mu.Unlock()
	e.buf = iax.Mini{Src: local, TS: uint16(ts), Data: f.Payload}.Append(e.buf[:0])
	p.ch.write(e.buf, p.addr)
	return nil
}

// writeEvent sends the DTMF key of an end event, one time for each
// event.
func (e *endpoint) writeEvent(f *media.Frame) {
	ev, err := media.ParseEvent(f.Payload)
	if err != nil || !ev.End {
		return
	}
	e.wmu.Lock()
	dup := e.lastEvent == f.Timestamp && e.lastEvent != 0
	e.lastEvent = f.Timestamp
	e.wmu.Unlock()
	if dup {
		return // the repeated end packets of RFC 4733
	}
	e.p.send(iax.TypeDTMFEnd, uint64(ev.Digit()), nil)
}

// close stops the reader. The pcall lock is held.
func (e *endpoint) close() { e.stop.Do(func() { close(e.done) }) }
