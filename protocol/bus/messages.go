package bus

import (
	"encoding/binary"
	"time"

	"github.com/D-Modem/pbx/media"
)

// Role tells which side of the bus sent a Hello.
type Role uint8

// The roles.
const (
	RoleCore   Role = 1
	RoleWorker Role = 2
)

// Hello is the first message in each direction. Each side closes the
// connection if the other side's version is not Version.
type Hello struct {
	Role Role
	Caps uint32 // capability bits; 0 in version 1
	Name string // the program and its version, for the logs

	// Apps lists the applications of a worker, with a space between
	// them, for example "modem fax". It is a field after version 1:
	// empty means that the worker did not send it, and the worker
	// takes all applications.
	Apps string
}

// Open starts a call on a worker.
type Open struct {
	Format media.Format
	Mode   media.Mode
	App    string // what the worker does: "modem", "fax", ...
	Args   string // the arguments, for example a dmodem.conf profile name

	// The fields after version 1. A body without them gives empty
	// strings.
	Caller     string // the caller ID
	CallerName string // the caller ID name
	Dialled    string // the number that the caller dialled
	// Bearer is the protocol of an ISDN data call on its channel: "v110
	// <rate> async", "v110 <rate> sync", "v120", or empty when the call
	// does not tell (usually X.75). Added after Dialled.
	Bearer string
}

// Audio is one frame. Payload refers to the reader's buffer and is
// valid only until the next call to Reader.Next.
type Audio struct {
	Seq       uint16
	Timestamp uint32
	Payload   []byte
}

// EventKind is the kind of an Event.
type EventKind uint16

// The event kinds of version 1.
const (
	EventProgress   EventKind = 1 // a training step, for the logs
	EventConnect    EventKind = 2 // the modems connected; Text is the CONNECT line
	EventDisconnect EventKind = 3 // the modems disconnected; Text is the reason
	EventStats      EventKind = 4 // line statistics as "key=value" pairs
)

// Event tells the core about a state change of a call.
type Event struct {
	Kind EventKind
	Text string
}

// Close ends a call.
type Close struct {
	Cause  uint16 // the Q.850 cause code
	Reason string
}

// Ping asks the other side to answer with a Pong with the same Nonce.
type Ping struct{ Nonce uint64 }

// Pong answers a Ping.
type Pong struct{ Nonce uint64 }

// Type returns the message type.
func (*Hello) Type() Type { return TypeHello }

// Type returns the message type.
func (*Open) Type() Type { return TypeOpen }

// Type returns the message type.
func (*Audio) Type() Type { return TypeAudio }

// Type returns the message type.
func (*Event) Type() Type { return TypeEvent }

// Type returns the message type.
func (*Close) Type() Type { return TypeClose }

// Type returns the message type.
func (*Ping) Type() Type { return TypePing }

// Type returns the message type.
func (*Pong) Type() Type { return TypePong }

func (m *Hello) appendBody(b []byte) []byte {
	b = append(b, byte(m.Role))
	b = binary.BigEndian.AppendUint32(b, m.Caps)
	b = appendString(b, m.Name)
	return appendString(b, m.Apps)
}

func (m *Hello) parseBody(b []byte) error {
	d := decoder{b: b}
	m.Role = Role(d.u8())
	m.Caps = d.u32()
	m.Name = d.str()
	m.Apps = d.optStr()
	return d.err
}

func (m *Open) appendBody(b []byte) []byte {
	b = append(b, byte(m.Format.Codec))
	b = binary.BigEndian.AppendUint32(b, uint32(m.Format.Rate))
	b = binary.BigEndian.AppendUint32(b, uint32(m.Format.Ptime/time.Microsecond))
	b = append(b, byte(m.Mode))
	b = appendString(b, m.App)
	b = appendString(b, m.Args)
	b = appendString(b, m.Caller)
	b = appendString(b, m.CallerName)
	b = appendString(b, m.Dialled)
	if m.Bearer == "" {
		return b // the body of the workers that do not know Bearer
	}
	return appendString(b, m.Bearer)
}

func (m *Open) parseBody(b []byte) error {
	d := decoder{b: b}
	m.Format.Codec = media.Codec(d.u8())
	m.Format.Rate = int(d.u32())
	m.Format.Ptime = time.Duration(d.u32()) * time.Microsecond
	m.Mode = media.Mode(d.u8())
	m.App = d.str()
	m.Args = d.str()
	m.Caller = d.optStr()
	m.CallerName = d.optStr()
	m.Dialled = d.optStr()
	m.Bearer = d.optStr()
	return d.err
}

func (m *Audio) appendBody(b []byte) []byte {
	b = binary.BigEndian.AppendUint16(b, m.Seq)
	b = binary.BigEndian.AppendUint32(b, m.Timestamp)
	return append(b, m.Payload...)
}

// parseBody keeps a slice of b in Payload (no copy).
func (m *Audio) parseBody(b []byte) error {
	d := decoder{b: b}
	m.Seq = d.u16()
	m.Timestamp = d.u32()
	m.Payload = d.rest()
	return d.err
}

func (m *Event) appendBody(b []byte) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(m.Kind))
	return appendString(b, m.Text)
}

func (m *Event) parseBody(b []byte) error {
	d := decoder{b: b}
	m.Kind = EventKind(d.u16())
	m.Text = d.str()
	return d.err
}

func (m *Close) appendBody(b []byte) []byte {
	b = binary.BigEndian.AppendUint16(b, m.Cause)
	return appendString(b, m.Reason)
}

func (m *Close) parseBody(b []byte) error {
	d := decoder{b: b}
	m.Cause = d.u16()
	m.Reason = d.str()
	return d.err
}

func (m *Ping) appendBody(b []byte) []byte { return binary.BigEndian.AppendUint64(b, m.Nonce) }
func (m *Ping) parseBody(b []byte) error   { d := decoder{b: b}; m.Nonce = d.u64(); return d.err }
func (m *Pong) appendBody(b []byte) []byte { return binary.BigEndian.AppendUint64(b, m.Nonce) }
func (m *Pong) parseBody(b []byte) error   { d := decoder{b: b}; m.Nonce = d.u64(); return d.err }

// appendString appends a uint16 length and the bytes of s. A string
// longer than 65535 bytes is cut to that length.
func appendString(b []byte, s string) []byte {
	s = s[:min(len(s), 0xffff)]
	b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

// decoder reads fields from a body. After the first error, each read
// returns a zero value, and err keeps the first error. This keeps the
// parse functions free of an error check after each field.
type decoder struct {
	b   []byte
	err error
}

// take returns the next n bytes, or nil and sets err if there are not
// enough bytes.
func (d *decoder) take(n int) []byte {
	if d.err != nil || len(d.b) < n {
		d.err = ErrShort
		return nil
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

func (d *decoder) u8() uint8 {
	if v := d.take(1); v != nil {
		return v[0]
	}
	return 0
}

func (d *decoder) u16() uint16 {
	if v := d.take(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}
	return 0
}

func (d *decoder) u32() uint32 {
	if v := d.take(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}

func (d *decoder) u64() uint64 {
	if v := d.take(8); v != nil {
		return binary.BigEndian.Uint64(v)
	}
	return 0
}

func (d *decoder) str() string { return string(d.take(int(d.u16()))) }

// optStr reads a string field that a later version added. If the body
// ends before the field, it returns "" and it does not set err.
func (d *decoder) optStr() string {
	if d.err == nil && len(d.b) == 0 {
		return ""
	}
	return d.str()
}

// rest returns the bytes that are left.
func (d *decoder) rest() []byte {
	v := d.b
	d.b = nil
	return v
}
