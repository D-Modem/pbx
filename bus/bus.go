// Package bus is the media bus of D-PBX: the protocol between the core
// and a worker process (tier 2 module) on a unix socket.
//
// Each message has a 12-byte header and a body. docs/media-bus.md is the
// specification; a worker in another language (for example the C++
// modem worker of D-Modem) follows it. The header:
//
//	offset size field
//	0      1    version (Version)
//	1      1    message type (Type)
//	2      2    flags, 0 in version 1
//	4      4    call ID, 0 for a message about the connection
//	8      4    body length, at most MaxBody
//
// All integers are big-endian. A string is a uint16 length and that
// many bytes of UTF-8.
package bus

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Version is the protocol version that this package writes and reads.
const Version = 1

// HeaderSize is the size of the message header in bytes.
const HeaderSize = 12

// MaxBody is the largest body that a reader accepts.
const MaxBody = 64 * 1024

// Type is the message type.
type Type uint8

// The message types of version 1.
const (
	TypeHello Type = 1 // first message in each direction
	TypeOpen  Type = 2 // core to worker: start a call
	TypeAudio Type = 3 // one frame of audio or data, both directions
	TypeEvent Type = 4 // worker to core: a state change of a call
	TypeClose Type = 5 // either direction: end a call
	TypePing  Type = 6 // either direction: are you there?
	TypePong  Type = 7 // the answer to a Ping
)

// String returns the name of the type.
func (t Type) String() string {
	switch t {
	case TypeHello:
		return "Hello"
	case TypeOpen:
		return "Open"
	case TypeAudio:
		return "Audio"
	case TypeEvent:
		return "Event"
	case TypeClose:
		return "Close"
	case TypePing:
		return "Ping"
	case TypePong:
		return "Pong"
	}
	return fmt.Sprintf("Type(%d)", uint8(t))
}

// Header is the fixed part of each message.
type Header struct {
	Type Type
	Call uint32 // the call ID; 0 for the connection itself
}

// Message is the body of one message type. Each type in messages.go
// implements it.
type Message interface {
	// Type returns the message type.
	Type() Type
	// appendBody appends the encoded body to b.
	appendBody(b []byte) []byte
	// parseBody decodes the body. It must not keep b after it returns,
	// except where the type says so (Audio).
	parseBody(b []byte) error
}

// Errors that the reader returns.
var (
	ErrVersion = errors.New("bus: unsupported protocol version")
	ErrTooLong = errors.New("bus: body is too long")
	ErrShort   = errors.New("bus: body is too short")
	ErrType    = errors.New("bus: unknown message type")
)

// putHeader writes the header of a message into the first HeaderSize
// bytes of b.
//
//   - h: the header.
//   - bodyLen: the length of the body that follows.
func putHeader(b []byte, h Header, bodyLen int) {
	b[0] = Version
	b[1] = byte(h.Type)
	binary.BigEndian.PutUint16(b[2:], 0)
	binary.BigEndian.PutUint32(b[4:], h.Call)
	binary.BigEndian.PutUint32(b[8:], uint32(bodyLen))
}

// parseHeader decodes a header and returns it with the body length.
//
//   - b: at least HeaderSize bytes.
func parseHeader(b []byte) (Header, int, error) {
	if b[0] != Version {
		return Header{}, 0, fmt.Errorf("%w: %d", ErrVersion, b[0])
	}
	n := binary.BigEndian.Uint32(b[8:])
	if n > MaxBody {
		return Header{}, 0, fmt.Errorf("%w: %d bytes", ErrTooLong, n)
	}
	return Header{Type: Type(b[1]), Call: binary.BigEndian.Uint32(b[4:])}, int(n), nil
}
