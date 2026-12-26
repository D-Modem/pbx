package dahdi

import "github.com/D-Modem/pbx/media"

// casFile is the part of a DAHDI channel file that a CAS channel uses.
type casFile interface {
	file
	// setTxBits sets the ABCD bits that the channel sends.
	setTxBits(abcd int) error
	// rxBits gives the ABCD bits that the channel receives.
	rxBits() (int, error)
}

// CAS is a timeslot of an E1 or T1 line with channel associated
// signalling: the audio, and the ABCD bits of the timeslot in each
// direction. It is an endpoint of G.711 audio in 20 ms frames
// (media.Endpoint). EventBits comes on Events when the received bits
// change, while a goroutine reads the audio.
type CAS struct {
	BChannel
	eventQueue
	ctl casFile
}

// newCAS makes a CAS channel on an open channel file.
func newCAS(f casFile, format media.Format) *CAS {
	return &CAS{BChannel: BChannel{f: f, format: format}, eventQueue: newEventQueue(), ctl: f}
}

// SetBits sets the ABCD bits that the channel sends.
//
//   - abcd: the four bits, A in bit 3.
func (c *CAS) SetBits(abcd byte) error { return c.ctl.setTxBits(int(abcd & 0x0f)) }

// Bits returns the ABCD bits that the channel receives, A in bit 3.
func (c *CAS) Bits() (byte, error) {
	v, err := c.ctl.rxBits()
	return byte(v & 0x0f), err
}
