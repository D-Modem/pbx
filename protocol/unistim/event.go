package unistim

import (
	"bytes"
	"encoding/hex"
)

// EventKind is the kind of an event from a phone.
type EventKind int

// The kinds of events.
const (
	// Other is an event that D-PBX does not use.
	Other EventKind = iota
	// Resume: the phone starts a session with the server.
	Resume
	// MAC gives the MAC address of the phone.
	MAC
	// Firmware gives the firmware version of the phone.
	Firmware
	// Model gives the type of the phone (Event.Model).
	Model
	// Key: the user pushed a key (Event.Key).
	Key
	// OffHook: the user lifted the handset.
	OffHook
	// OnHook: the user put the handset down.
	OnHook
)

// The prefixes of the events: the data after the header.
var (
	prefixResume   = []byte{0xff, 0xff, 0xff, 0xff, 0x9e, 0x03, 0x08}
	prefixMAC      = []byte{0xff, 0xff, 0xff, 0xff, 0x9a, 0x0d, 0x07}
	prefixFirmware = []byte{0x00, 0x00, 0x00, 0x13, 0x9a, 0x0a, 0x02}
	prefixModel    = []byte{0x00, 0x00, 0x00, 0x13, 0x9a, 0x04, 0x03}
	prefixKey      = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x04, 0x00}
	prefixOffHook  = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x03, 0x04}
	prefixOnHook   = []byte{0x00, 0x00, 0x00, 0x13, 0x99, 0x03, 0x03}
)

// Event is a request from a phone.
type Event struct {
	Kind     EventKind
	Key      byte   // the key code of a Key event
	MAC      string // the MAC address of a MAC event: 12 lowercase hex digits
	Firmware string // the version of a Firmware event
	Model    byte   // the type of a Model event; ModelI2002 has one line of text
}

// ModelI2002 is the type of the i2002 phone, which shows one line of
// text.
const ModelI2002 = 0x03

// ParseEvent reads the event in the data of a request from a phone.
// It returns an Other event for data that it does not know.
//
//   - d: the data after the header.
func ParseEvent(d []byte) Event {
	switch {
	case bytes.HasPrefix(d, prefixResume):
		return Event{Kind: Resume}
	case bytes.HasPrefix(d, prefixMAC) && len(d) >= 15:
		return Event{Kind: MAC, MAC: hex.EncodeToString(d[9:15])}
	case bytes.HasPrefix(d, prefixFirmware):
		v, _, _ := bytes.Cut(d[len(prefixFirmware):], []byte{0})
		return Event{Kind: Firmware, Firmware: string(v)}
	case bytes.HasPrefix(d, prefixModel) && len(d) > 7:
		return Event{Kind: Model, Model: d[7]}
	case bytes.HasPrefix(d, prefixKey) && len(d) > 7:
		return Event{Kind: Key, Key: d[7]}
	case bytes.HasPrefix(d, prefixOffHook):
		return Event{Kind: OffHook}
	case bytes.HasPrefix(d, prefixOnHook):
		return Event{Kind: OnHook}
	}
	return Event{Kind: Other}
}

// The key codes.
const (
	Key0       = 0x40 // Key0 to Key0+9 are the digits 0 to 9
	KeyStar    = 0x4a
	KeyHash    = 0x4b
	KeyUp      = 0x4c
	KeyDown    = 0x4d
	KeyRight   = 0x4e
	KeyLeft    = 0x4f
	KeyQuit    = 0x50
	KeyCopy    = 0x51
	KeySoft0   = 0x54 // KeySoft0 to KeySoft0+3 are the soft keys under the display
	KeyHold    = 0x5b
	KeyRelease = 0x5c // the release (hang up) key
	KeyMute    = 0x5d
	KeyHeadset = 0x5e
	KeySpeaker = 0x5f
	KeyFav0    = 0x60 // KeyFav0 to KeyFav0+5 are the programmable keys
)

// Digit returns the character of a keypad key: '0' to '9', '*' or
// '#'; 0 for another key.
//
//   - k: the key code.
func Digit(k byte) byte {
	switch {
	case k >= Key0 && k <= Key0+9:
		return '0' + k - Key0
	case k == KeyStar:
		return '*'
	case k == KeyHash:
		return '#'
	}
	return 0
}
