package callerid

// The display commands of an ADSI server display control message
// (Telcordia SR-3004).
const (
	adsiLoadVirtualDisplay = 0x82 // put text on a line of a page
	adsiLineControl        = 0x83 // show a line of a page
	adsiSwitchToVoice      = 0x87 // go back to voice after the message
)

// ADSIScreenLines and ADSIScreenWidth are the size of the information
// page of an ADSI display.
const (
	ADSIScreenLines = 4
	ADSIScreenWidth = 20
)

// Align is the position of the text on a line of an ADSI display.
type Align byte

// The positions of the text.
const (
	AlignCenter Align = 0
	AlignRight  Align = 1
	AlignLeft   Align = 2
)

// ADSIScreen returns the payload of a server display control message
// that shows text on the information page of an ADSI phone, and then
// puts the phone back in voice mode. Send it with ADSI and
// TypeADSIDisplay.
//
//   - lines: at most ADSIScreenLines lines of at most ADSIScreenWidth
//     printable ASCII characters; the rest is dropped.
//   - align: the position of each line.
func ADSIScreen(lines []string, align Align) []byte {
	var b []byte
	for i, text := range lines[:min(len(lines), ADSIScreenLines)] {
		text = printable(text, ADSIScreenWidth)
		// Page 0 (information), no wrap, the line number from 1; the
		// alignment; no highlight; the text; an empty second column.
		cmd := []byte{adsiLoadVirtualDisplay, 0, byte(i + 1), byte(align&3) << 5, 0xff}
		cmd = append(append(cmd, text...), 0xff)
		cmd[1] = byte(len(cmd) - 2)
		b = append(b, cmd...)
	}
	b = append(b, adsiLineControl, 1, 1)      // show line 1 of page 0
	return append(b, adsiSwitchToVoice, 1, 0) // voice mode at once
}
