package r2

// The line signals in the A and B bits of a timeslot (Q.421). The
// forward signals come from the calling side, the backward signals
// from the called side. The C and D bits come from the variant.
const (
	// Forward.
	LineIdle         byte = 0b10 // also clear forward
	LineSeize        byte = 0b00
	LineClearForward byte = 0b10
	// Backward.
	LineIdleBack   byte = 0b10
	LineSeizeAck   byte = 0b11
	LineAnswer     byte = 0b01
	LineClearBack  byte = 0b11
	LineBlocked    byte = 0b11
	LineForcedDrop byte = 0b00 // forced release
)

// Bits gives the ABCD bits of a line signal.
//
//   - ab: the A and B bits.
func (v *Variant) Bits(ab byte) byte { return ab&0b11<<2 | v.CD&0b11 }

// AB gives the A and B bits of the ABCD bits.
//
//   - abcd: the four bits.
func AB(abcd byte) byte { return abcd >> 2 & 0b11 }
