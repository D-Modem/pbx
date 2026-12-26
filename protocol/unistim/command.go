package unistim

import (
	"encoding/binary"
	"net/netip"
	"time"
)

// A command is the data of one request from the server: one or more
// commands of the managers. Each function here returns the data of one
// request.

// The display sizes.
const (
	TextWidth   = 24 // the characters of a text line
	TitleWidth  = 12 // the characters of the title
	StatusWidth = 28 // the characters of the status line
	LabelWidth  = 10 // the characters of the label of a programmable key
	SoftWidth   = 7  // the status line has 4 soft key labels of 7 characters
	SoftKeys    = 4  // the soft keys under the display
	FavKeys     = 6  // the programmable keys
)

// The audio outputs.
const (
	Handset byte = 0xc0
	Headset byte = 0xc1
	Speaker byte = 0xc2
)

// The volume levels of an output.
const (
	VolumeLow    byte = 0x01
	VolumeNormal byte = 0x02
	VolumeHigh   byte = 0x03
)

// The lamps (LED) of the phone. The value is the lamp and its state.
const (
	LampBarOff     byte = 0x00 // the message waiting bar
	LampBarOn      byte = 0x01
	LampBarBlink   byte = 0x05
	LampSpeakerOff byte = 0x08
	LampSpeakerOn  byte = 0x09
	LampHeadsetOff byte = 0x10
	LampHeadsetOn  byte = 0x11
	LampMuteOff    byte = 0x18
	LampMuteOn     byte = 0x19
)

// The icons of a programmable key.
const (
	IconNone       byte = 0x00
	IconOnHook     byte = 0x20
	IconOffHook    byte = 0x24
	IconSpeakerOff byte = 0x28 // the speaker is on, the handset is down
	IconPhone      byte = 0x2a
	IconHeadset    byte = 0x2e
	IconMailbox    byte = 0x36
)

// QueryMAC asks the phone for its MAC address. It answers the Resume
// event.
func QueryMAC() []byte { return []byte{0x1a, 0x04, 0x01, 0x08} }

// Init1 returns the requests after the MAC address: the phone answers
// with its firmware version.
//
//   - t: the local time, for the clock of the phone.
func Init1(t time.Time) [][]byte {
	dt := []byte{0x11, 0x09, 0x02, 0x0a, 0, 0, 0, 0, 0x32, 0x17, 0x04, 0x24, 0x07, 0x19,
		0x04, 0x07, 0x00, 0x19, 0x05, 0x09, 0x3e, 0x0f, 0x16, 0x05, 0x00, 0x80, 0x00, 0x1e,
		0x05, 0x12, 0x00, 0x78}
	putTime(dt[4:], t)
	return [][]byte{
		{0x1a, 0x07, 0x07, 0x00, 0x00, 0x00, 0x13},
		{0x1a, 0x04, 0x01, 0x04},
		{0x1a, 0x04, 0x01, 0x10},
		dt,
	}
}

// Init2 returns the requests after the firmware version: the audio and
// the display to their first state, the clock and the character set
// (ISO 8859-1).
//
//   - t: the local time.
//   - contrast: the contrast of the display, 0 to 15; 8 is normal.
func Init2(t time.Time, contrast byte) [][]byte {
	s7 := []byte{0x17, 0x06, 0x0f, 0x30, 0x07, 0x07}
	dt2 := []byte{0x17, 0x04, 0x17, 0x3d, 0x11, 0x09, 0x02, 0x0a, 0, 0, 0, 0, 0x32}
	putTime(dt2[8:], t)
	dt3 := []byte{0x11, 0x09, 0x02, 0x02, 0, 0, 0, 0, 0x32}
	putTime(dt3[4:], t)
	return [][]byte{
		{0x16, 0x04, 0x1a, 0x00, 0x16, 0x04, 0x11, 0x00, 0x16, 0x06, 0x32, 0xdf, 0x00, 0xff,
			0x16, 0x05, 0x1c, 0x00, 0x00, 0x17, 0x05, 0x0b, 0x00, 0x00, 0x19, 0x04, 0x00, 0x00,
			0x19, 0x04, 0x00, 0x08, 0x19, 0x04, 0x00, 0x10, 0x19, 0x04, 0x00, 0x18, 0x16, 0x05,
			0x31, 0x00, 0x00, 0x16, 0x05, 0x04, 0x00, 0x00},
		dt2,
		dt3,
		s7,
		{0x17, 0x04, 0x24, contrast & 0x0f},
		{0x16, 0x06, 0x32, 0xdf, 0x00, 0xff, 0x19, 0x04, 0x00, 0x10, 0x16, 0x05, 0x1c, 0x00, 0x00},
		NoRing(),
		s7,
		Lamp(LampBarOff),
		Ping(),
		{0x17, 0x08, 0x21, 0x1b, 0x2d, 0x41, 0x1b, 0x00},
	}
}

// putTime writes the month, the day, the hour and the minute.
//
//   - b: the 4 bytes.
//   - t: the time.
func putTime(b []byte, t time.Time) {
	b[0], b[1], b[2], b[3] = byte(t.Month()), byte(t.Day()), byte(t.Hour()), byte(t.Minute())
}

// Clock sets the clock of the phone.
//
//   - t: the local time.
func Clock(t time.Time) []byte {
	b := []byte{0x11, 0x09, 0x02, 0x02, 0, 0, 0, 0, 0x32}
	putTime(b[4:], t)
	return b
}

// Ping asks the phone for an acknowledgement. The phone restarts when
// it gets no ping for 120 seconds.
func Ping() []byte { return []byte{0x1e, 0x05, 0x12, 0x00, 0x78} }

// Arrow shows the arrow of the main page.
func Arrow() []byte { return []byte{0x17, 0x04, 0x04, 0x00} }

// text appends s to b in a field of n characters. It fills the field
// with spaces, cuts a longer text, and writes ? for a character that
// is not in ISO 8859-1.
//
//   - b: the buffer.
//   - s: the text.
//   - n: the size of the field.
func text(b []byte, s string, n int) []byte {
	i := 0
	for _, r := range s {
		if i == n {
			break
		}
		if r > 0xff || r < 0x20 {
			r = '?'
		}
		b = append(b, byte(r))
		i++
	}
	for ; i < n; i++ {
		b = append(b, ' ')
	}
	return b
}

// Text writes a line of the display.
//
//   - line: the line, 0 to 2 from the top. The i2002 shows only line 0.
//   - s: the text; it is cut to TextWidth characters.
//   - inverse: true shows the line in inverse video.
func Text(line int, s string, inverse bool) []byte {
	attr := byte(0x05)
	if inverse {
		attr = 0x25
	}
	b := append(make([]byte, 0, 34), 0x17, 0x1e, 0x1b, 0x04, byte(line&3)*0x20, attr)
	b = text(b, s, TextWidth)
	return append(b, 0x17, 0x04, 0x10, 0x87)
}

// Title writes the title at the top of the display.
//
//   - s: the text; it is cut to TitleWidth characters.
func Title(s string) []byte {
	return text(append(make([]byte, 0, 16), 0x17, 0x10, 0x19, 0x02), s, TitleWidth)
}

// Status writes the status line: the labels of the soft keys.
//
//   - labels: the label of each soft key, from the left; each is cut to
//     SoftWidth characters.
func Status(labels [SoftKeys]string) []byte {
	b := append(make([]byte, 0, 32), 0x17, 0x20, 0x19, 0x08)
	for _, l := range labels {
		b = text(b, l, SoftWidth)
	}
	return b
}

// Fav writes the label and the icon of a programmable key.
//
//   - pos: the key, 0 to FavKeys-1.
//   - label: the label; it is cut to LabelWidth characters.
//   - icon: the icon, for example IconOnHook.
func Fav(pos int, label string, icon byte) []byte {
	b := append(make([]byte, 0, 20), 0x17, 0x0f, 0x19, 0x10, byte(pos))
	b = text(b, label, LabelWidth)
	return append(b, 0x19, 0x05, 0x0f, byte(pos), icon)
}

// FavIcon changes the icon of a programmable key.
//
//   - pos: the key, 0 to FavKeys-1.
//   - icon: the icon.
func FavIcon(pos int, icon byte) []byte { return []byte{0x19, 0x05, 0x0f, byte(pos), icon} }

// Lamp sets a lamp, for example LampSpeakerOn.
//
//   - v: the lamp and its state.
func Lamp(v byte) []byte { return []byte{0x19, 0x04, 0x00, v} }

// Output selects the audio output.
//
//   - out: Handset, Headset or Speaker.
//   - vol: the volume, for example VolumeNormal.
//   - mute: true mutes the microphone.
func Output(out, vol byte, mute bool) []byte {
	return []byte{0x16, 0x06, 0x32, out, vol, b2(mute)}
}

// Mute mutes or unmutes the microphone.
//
//   - on: true mutes.
func Mute(on bool) []byte { return []byte{0x16, 0x05, 0x04, b2(on), 0x00} }

// b2 returns 1 for true and 0 for false.
func b2(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// Ring rings the phone.
//
//   - style: the melody, 0 to 7.
//   - vol: the volume, 0 to 7.
func Ring(style, vol byte) []byte {
	return []byte{0x16, 0x06, 0x32, 0xdf, 0x00, 0xff, 0x16, 0x05, 0x1c, 0x00, 0x00,
		0x16, 0x04, 0x1a, 0x01, 0x16, 0x05, 0x12, 0x10 + style&7, 0x18, 0x16, 0x04, 0x18,
		(vol & 7) * 0x10, 0x16, 0x04, 0x10, 0x00}
}

// NoRing stops the ring.
func NoRing() []byte { return []byte{0x16, 0x04, 0x1a, 0x00, 0x16, 0x04, 0x11, 0x00} }

// Tone plays a continuous tone of one or two frequencies on the audio
// output. Tone(0, 0) stops the tone.
//
//   - f1: the first frequency in Hz; 0 stops the tone.
//   - f2: the second frequency in Hz; 0 for one frequency.
func Tone(f1, f2 uint16) []byte {
	if f1 == 0 {
		return []byte{0x16, 0x05, 0x1c, 0x00, 0x00}
	}
	b := make([]byte, 0, 14)
	if f2 == 0 {
		b = append(b, 0x16, 0x06, 0x1d, 0x00)
		b = binary.BigEndian.AppendUint16(b, f1*8)
	} else {
		b = append(b, 0x16, 0x08, 0x1d, 0x00)
		b = binary.BigEndian.AppendUint16(b, f1*8)
		b = binary.BigEndian.AppendUint16(b, f2*8)
	}
	return append(b, 0x16, 0x06, 0x1b, 0x00, 0x00, 0x05)
}

// The offsets in the request of OpenAudio.
const (
	offCodec     = 34
	offPhoneRTP  = 39
	offPhoneRTCP = 41
	offDestRTP   = 43
	offDestRTCP  = 45
	offDestIP    = 47
)

// OpenAudio returns the requests that start the RTP of a call: the
// packet size, the jitter buffer, and the stream. The phone sends its
// RTP from its port to the address of D-PBX, and gets RTP on its port.
//
//   - pt: the RTP payload type of the codec: 0 (PCMU) or 8 (PCMA). The
//     packets are of 20 ms.
//   - phonePort: the RTP port of the phone.
//   - dest: the IPv4 address and the RTP port of D-PBX.
func OpenAudio(pt byte, phonePort uint16, dest netip.AddrPort) [][]byte {
	call := []byte{0x16, 0x04, 0x1a, 0x00, 0x16, 0x04, 0x11, 0x00, 0x16, 0x06, 0x32, 0xdf,
		0x00, 0xff, 0x16, 0x05, 0x1c, 0x00, 0x00, 0x16, 0x0a, 0x38, 0x00, 0x12, 0xca, 0x03,
		0xc0, 0xc3, 0xc5, 0x16, 0x16, 0x30, 0x00, 0x00, 0, 0, 0x01, 0x5c, 0x00, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	call[offCodec], call[offCodec+1] = pt, pt
	binary.BigEndian.PutUint16(call[offPhoneRTP:], phonePort)
	binary.BigEndian.PutUint16(call[offPhoneRTCP:], dest.Port()+1)
	binary.BigEndian.PutUint16(call[offDestRTP:], dest.Port())
	binary.BigEndian.PutUint16(call[offDestRTCP:], dest.Port()+1)
	ip := dest.Addr().Unmap().As4()
	copy(call[offDestIP:], ip[:])
	return [][]byte{
		{0x16, 0x08, 0x38, 0x00, pt, 0xe0, 0x00, 0xa0},
		{0x16, 0x0e, 0x3a, 0x00, 0x02, 0x04, 0x00, 0x00, 0x3e, 0x80, 0x00, 0x00, 0x3e, 0x80},
		call,
	}
}

// AudioDest returns the RTP address of D-PBX in a request of
// OpenAudio; false for another request.
//
//   - d: the data of the request.
func AudioDest(d []byte) (netip.AddrPort, bool) {
	if len(d) != offDestIP+4 || d[29] != 0x16 || d[31] != 0x30 {
		return netip.AddrPort{}, false
	}
	ip := netip.AddrFrom4([4]byte(d[offDestIP:]))
	return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(d[offDestRTP:])), true
}

// CloseAudio stops the RTP of a call.
func CloseAudio() []byte {
	return []byte{0x16, 0x06, 0x32, 0xdf, 0x00, 0xff, 0x16, 0x05, 0x31, 0x00, 0x00, 0x16, 0x04, 0x37, 0x10}
}
