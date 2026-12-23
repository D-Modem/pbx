package media

import "sync"

// MaxPayload is the largest payload a pooled frame holds: 60 ms of
// G.711 or CLEARMODE at 8000 bytes per second.
const MaxPayload = 480

// Frame is one packet of audio or data, or one telephone event.
//
// A frame has one owner at a time. ReadFrame gives the frame to the
// caller; WriteFrame takes it. The last owner calls Release.
type Frame struct {
	Format    Format
	Seq       uint16 // the RTP sequence number
	Timestamp uint32 // the RTP timestamp, in samples
	Payload   []byte // len is the payload size; cap is MaxPayload
	Event     bool   // the payload is a telephone event (RFC 4733), not audio
	// CN tells that the payload is comfort noise (RFC 3389): the first
	// byte is the noise level in -dBov, and the far end sent no audio.
	// Only voice-mode calls get CN frames.
	CN     bool
	Marker bool // the RTP marker bit: the first packet of an event or of a talkspurt

	buf [MaxPayload]byte
}

// framePool reuses frames, so that the media path makes almost no
// garbage.
var framePool = sync.Pool{New: func() any {
	f := new(Frame)
	f.Payload = f.buf[:0]
	return f
}}

// NewFrame returns an empty frame from the pool.
//
//   - format: the format of the frame.
//   - n: the payload length. It must not be more than MaxPayload.
func NewFrame(format Format, n int) *Frame {
	f := framePool.Get().(*Frame)
	f.Format = format
	f.Payload = f.buf[:n]
	return f
}

// Release gives the frame back to the pool. Do not use the frame after
// Release.
func (f *Frame) Release() {
	f.Seq, f.Timestamp = 0, 0
	f.Event, f.CN, f.Marker = false, false, false
	f.Payload = f.buf[:0]
	framePool.Put(f)
}
