// Package sccp reads and writes the messages of the Skinny Client
// Control Protocol (SCCP), the protocol of Cisco IP phones such as the
// 7940, 7960 and 7970 with the SCCP firmware. The phone keeps a TCP
// connection to the call manager on port 2000. Each message has a
// 12-byte header: the length (4 bytes, little-endian), a reserved word
// (4 bytes) and the message ID (4 bytes). The length counts the
// message ID and the data. All numbers are little-endian. The channel
// driver is package modules/sccp.
package sccp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"
)

// HeaderSize is the size of the header of a message.
const HeaderSize = 12

// MaxData is the largest data part of a message that Read accepts.
const MaxData = 2000

// Port is the usual TCP port of SCCP.
const Port = 2000

// ID is the type of a message.
type ID uint32

// The messages from the phone.
const (
	KeepAlive              ID = 0x0000
	Register               ID = 0x0001
	IPPort                 ID = 0x0002
	KeypadButton           ID = 0x0003
	EnblocCall             ID = 0x0004
	Stimulus               ID = 0x0005
	OffHook                ID = 0x0006
	OnHook                 ID = 0x0007
	ForwardStatReq         ID = 0x0009
	SpeedDialStatReq       ID = 0x000A
	LineStatReq            ID = 0x000B
	ConfigStatReq          ID = 0x000C
	TimeDateReq            ID = 0x000D
	ButtonTemplateReq      ID = 0x000E
	VersionReq             ID = 0x000F
	CapabilitiesRes        ID = 0x0010
	ServerReq              ID = 0x0012
	Alarm                  ID = 0x0020
	OpenReceiveChannelAck  ID = 0x0022
	SoftKeySetReq          ID = 0x0025
	SoftKeyEvent           ID = 0x0026
	Unregister             ID = 0x0027
	SoftKeyTemplateReq     ID = 0x0028
	HeadsetStatus          ID = 0x002B
	RegisterAvailableLines ID = 0x002D
	ServiceURLStatReq      ID = 0x0033
)

// The messages from the call manager.
const (
	RegisterAck            ID = 0x0081
	StartTone              ID = 0x0082
	StopTone               ID = 0x0083
	SetRinger              ID = 0x0085
	SetLamp                ID = 0x0086
	SetSpeaker             ID = 0x0088
	StartMediaTransmission ID = 0x008A
	StopMediaTransmission  ID = 0x008B
	CallInfo               ID = 0x008F
	ForwardStat            ID = 0x0090
	SpeedDialStat          ID = 0x0091
	LineStat               ID = 0x0092
	ConfigStat             ID = 0x0093
	DefineTimeDate         ID = 0x0094
	ButtonTemplate         ID = 0x0097
	VersionRes             ID = 0x0098
	ClearDisplay           ID = 0x009A
	CapabilitiesReq        ID = 0x009B
	RegisterReject         ID = 0x009D
	ServerRes              ID = 0x009E
	Reset                  ID = 0x009F
	KeepAliveAck           ID = 0x0100
	OpenReceiveChannel     ID = 0x0105
	CloseReceiveChannel    ID = 0x0106
	SoftKeyTemplateRes     ID = 0x0108
	SoftKeySetRes          ID = 0x0109
	SelectSoftKeys         ID = 0x0110
	CallState              ID = 0x0111
	DisplayPromptStatus    ID = 0x0112
	ClearPromptStatus      ID = 0x0113
	DisplayNotify          ID = 0x0114
	ActivateCallPlane      ID = 0x0116
	DialedNumber           ID = 0x011D
)

// The call states of a CallState message.
const (
	StateOffHook    = 1
	StateOnHook     = 2
	StateRingOut    = 3
	StateRingIn     = 4
	StateConnected  = 5
	StateBusy       = 6
	StateCongestion = 7
	StateHold       = 8
	StateCallWait   = 9
	StateProceed    = 12
	StateInvalid    = 14
)

// The tones of a StartTone message.
const (
	ToneDial     = 0x21
	ToneBusy     = 0x23
	ToneAlert    = 0x24 // the ringback
	ToneReorder  = 0x25
	ToneCallWait = 0x2D
	ToneZip      = 0x32
)

// The lamp modes of a SetLamp message.
const (
	LampOff   = 1
	LampOn    = 2
	LampWink  = 3
	LampFlash = 4
	LampBlink = 5
)

// The ring modes of a SetRinger message.
const (
	RingOff     = 1
	RingInside  = 2
	RingOutside = 3
)

// The stimuli: the kinds of buttons of the phone.
const (
	StimRedial    = 0x01
	StimSpeedDial = 0x02
	StimHold      = 0x03
	StimTransfer  = 0x04
	StimLine      = 0x09
	StimVoicemail = 0x0F
)

// The soft key events of a SoftKeyEvent message.
const (
	KeyRedial  = 0x01
	KeyNewCall = 0x02
	KeyHold    = 0x03
	KeyBkspc   = 0x08
	KeyEndCall = 0x09
	KeyResume  = 0x0A
	KeyAnswer  = 0x0B
	KeyDial    = 0x15
)

// The codecs of SCCP (the payload capability numbers).
const (
	CodecALaw = 2
	CodecULaw = 4
	CodecG722 = 6
)

// The call directions of a CallInfo message.
const (
	Inbound  = 1
	Outbound = 2
)

// Message is one SCCP message.
type Message struct {
	ID   ID
	Data []byte
}

// ErrTooLong tells that a message is longer than MaxData.
var ErrTooLong = errors.New("sccp: message too long")

// Read reads one message. The data of the result is in buf, so the
// next Read changes it.
//
//   - r: the TCP connection.
//   - buf: a buffer of at least HeaderSize + MaxData bytes.
func Read(r io.Reader, buf []byte) (Message, error) {
	if _, err := io.ReadFull(r, buf[:8]); err != nil {
		return Message{}, err
	}
	n := binary.LittleEndian.Uint32(buf)
	if n < 4 || n > MaxData+4 {
		return Message{}, fmt.Errorf("%w: %d bytes", ErrTooLong, n)
	}
	body := buf[8 : 8+n]
	if _, err := io.ReadFull(r, body); err != nil {
		return Message{}, err
	}
	return Message{ID: ID(binary.LittleEndian.Uint32(body)), Data: body[4:]}, nil
}

// Append appends the message with its header to b.
func (m Message) Append(b []byte) []byte {
	b = binary.LittleEndian.AppendUint32(b, uint32(len(m.Data)+4))
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(m.ID))
	return append(b, m.Data...)
}

// enc builds the data of a message.
type enc []byte

// u32 appends a number.
func (e enc) u32(v ...uint32) enc {
	for _, x := range v {
		e = binary.LittleEndian.AppendUint32(e, x)
	}
	return e
}

// str appends a text in a field of n bytes, cut and padded with NUL.
// The last byte is always NUL.
func (e enc) str(s string, n int) enc {
	if len(s) > n-1 {
		s = s[:n-1]
	}
	e = append(e, s...)
	return append(e, make([]byte, n-len(s))...)
}

// zero appends n zero bytes.
func (e enc) zero(n int) enc { return append(e, make([]byte, n)...) }

// msg makes the message.
func (e enc) msg(id ID) Message { return Message{ID: id, Data: e} }

// dec reads the data of a message. A field past the end reads as zero,
// because older phones send shorter messages.
type dec struct{ b []byte }

// u32 reads a number.
func (d *dec) u32() uint32 {
	if len(d.b) < 4 {
		d.b = nil
		return 0
	}
	v := binary.LittleEndian.Uint32(d.b)
	d.b = d.b[4:]
	return v
}

// bytes reads a field of n bytes; nil past the end.
func (d *dec) bytes(n int) []byte {
	if len(d.b) < n {
		d.b = nil
		return nil
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

// str reads a text field of n bytes, up to its first NUL.
func (d *dec) str(n int) string {
	v := d.bytes(n)
	for i, c := range v {
		if c == 0 {
			return string(v[:i])
		}
	}
	return string(v)
}

// ipv4 reads an IPv4 address in network order.
func (d *dec) ipv4() netip.Addr {
	v := d.bytes(4)
	if v == nil {
		return netip.Addr{}
	}
	return netip.AddrFrom4([4]byte(v))
}

// RegisterMsg is the Register message of a phone.
type RegisterMsg struct {
	Name       string // the device name, for example "SEP001122334455"
	UserID     uint32
	Instance   uint32
	IP         netip.Addr // the address that the phone gives; can be behind NAT
	Type       uint32     // the device type, for example 7 for a 7960
	MaxStreams uint32
	Version    uint8 // the protocol version of the phone
}

// ParseRegister reads a Register message.
func ParseRegister(data []byte) (RegisterMsg, error) {
	if len(data) < 16 {
		return RegisterMsg{}, errors.New("sccp: short register")
	}
	d := dec{data}
	r := RegisterMsg{Name: d.str(16), UserID: d.u32(), Instance: d.u32(), IP: d.ipv4(), Type: d.u32(), MaxStreams: d.u32()}
	d.u32() // reserved
	if v := d.bytes(1); v != nil {
		r.Version = v[0]
	}
	return r, nil
}

// Line is the line instance and the call reference of a message about a
// call. 0 is "the active line" or "no call".
type Line struct {
	Instance uint32
	Ref      uint32
}

// ParseHook reads an OffHook or OnHook message. Some phones send them
// with no data.
func ParseHook(data []byte) Line {
	d := dec{data}
	return Line{Instance: d.u32(), Ref: d.u32()}
}

// Key is a KeypadButton, SoftKeyEvent or Stimulus message: a code, and
// the line and the call.
type Key struct {
	Code uint32
	Line
}

// ParseKey reads a KeypadButton, SoftKeyEvent or Stimulus message.
func ParseKey(data []byte) Key {
	d := dec{data}
	return Key{Code: d.u32(), Line: Line{Instance: d.u32(), Ref: d.u32()}}
}

// Digit returns the character of a keypad button: '0'-'9', '*' or '#';
// 0 for another button.
func Digit(button uint32) byte {
	switch {
	case button <= 9:
		return '0' + byte(button)
	case button == 0x0e:
		return '*'
	case button == 0x0f:
		return '#'
	}
	return 0
}

// ParseUint reads the first number of a message, for example the line
// of a LineStatReq or the instance of a SpeedDialStatReq.
func ParseUint(data []byte) uint32 {
	d := dec{data}
	return d.u32()
}

// ParseEnbloc reads the number of an EnblocCall message: the number
// that the user keyed before off hook.
func ParseEnbloc(data []byte) string {
	d := dec{data}
	return d.str(len(data))
}

// ParseCapabilities reads the codecs of a CapabilitiesRes message.
func ParseCapabilities(data []byte) []uint32 {
	d := dec{data}
	n := min(d.u32(), 18)
	var out []uint32
	for range n {
		c := d.u32()
		d.bytes(12) // the frames and the payload details
		if d.b == nil && c == 0 {
			break
		}
		out = append(out, c)
	}
	return out
}

// OpenAck is an OpenReceiveChannelAck message: the address where the
// phone receives the RTP of a call.
type OpenAck struct {
	Status uint32 // 0 is OK
	Addr   netip.AddrPort
	Ref    uint32
}

// ParseOpenAck reads an OpenReceiveChannelAck message. Phones with
// protocol version 17 or later send a field for an IPv6 address.
//
//   - version: the protocol version of the phone.
func ParseOpenAck(data []byte, version uint8) OpenAck {
	d := dec{data}
	a := OpenAck{Status: d.u32()}
	var ip netip.Addr
	if version >= 17 {
		v6 := d.u32() == 1
		b := d.bytes(16)
		switch {
		case b == nil:
		case v6:
			ip = netip.AddrFrom16([16]byte(b))
		default:
			ip = netip.AddrFrom4([4]byte(b[:4]))
		}
	} else {
		ip = d.ipv4()
	}
	port := d.u32()
	a.Ref = d.u32()
	if ip.IsValid() && port > 0 && port < 65536 {
		a.Addr = netip.AddrPortFrom(ip, uint16(port))
	}
	return a
}

// NewRegisterAck makes the answer to a good Register.
//
//   - keepAlive: the time between two KeepAlive messages of the phone.
func NewRegisterAck(keepAlive time.Duration) Message {
	s := uint32(keepAlive / time.Second)
	e := enc(nil).u32(s).str("M/D/Y", 6)
	e = append(e, '0', 0)
	e = e.u32(s)
	e = append(e, '0', 0, 0, 0)
	return e.msg(RegisterAck)
}

// NewRegisterReject makes the answer to a Register of an unknown phone.
func NewRegisterReject(text string) Message { return enc(nil).str(text, 33).msg(RegisterReject) }

// Button is one button of the button template of a phone.
type Button struct {
	Instance uint8 // the line or speed dial number, from 1
	Kind     uint8 // StimLine or StimSpeedDial
}

// NewButtonTemplate makes the button template: the line and speed dial
// buttons of the phone, in order.
func NewButtonTemplate(buttons []Button) Message {
	buttons = buttons[:min(len(buttons), 42)]
	n := uint32(len(buttons))
	e := enc(nil).u32(0, n, n)
	for _, b := range buttons {
		e = append(e, b.Instance, b.Kind)
	}
	return e.zero(2 * (42 - len(buttons))).msg(ButtonTemplate)
}

// NewLineStat makes the LineStat answer: the number and the label of a
// line.
func NewLineStat(instance uint32, number, label string) Message {
	return enc(nil).u32(instance).str(number, 24).str(label, 24).zero(60).msg(LineStat)
}

// NewSpeedDialStat makes the SpeedDialStat answer.
func NewSpeedDialStat(instance uint32, number, label string) Message {
	return enc(nil).u32(instance).str(number, 24).str(label, 40).msg(SpeedDialStat)
}

// NewForwardStat makes the ForwardStat answer of a line with no
// forward.
func NewForwardStat(instance uint32) Message {
	return enc(nil).u32(0, instance, 0).zero(24).u32(0).zero(24).u32(0).zero(24).msg(ForwardStat)
}

// NewDefineTimeDate makes the message that sets the clock of the phone.
func NewDefineTimeDate(t time.Time) Message {
	return enc(nil).u32(uint32(t.Year()), uint32(t.Month()), uint32(t.Weekday()), uint32(t.Day()),
		uint32(t.Hour()), uint32(t.Minute()), uint32(t.Second()), uint32(t.Nanosecond()/1e6),
		uint32(t.Unix())).msg(DefineTimeDate)
}

// NewVersionRes makes the answer to a VersionReq.
func NewVersionRes(v string) Message { return enc(nil).str(v, 16).msg(VersionRes) }

// NewServerRes makes the answer to a ServerReq: the one call manager.
//
//   - name: the name of the server.
//   - addr: its IPv4 address and port.
func NewServerRes(name string, addr netip.AddrPort) Message {
	e := enc(nil).str(name, 48).zero(48 * 4).u32(uint32(addr.Port())).zero(16)
	ip := addr.Addr().Unmap()
	if ip.Is4() {
		a := ip.As4()
		e = append(e, a[:]...)
	} else {
		e = e.zero(4)
	}
	return e.zero(16).msg(ServerRes)
}

// The soft key sets of the phone: the keys that show in each state of a
// call. The index is the set number of SelectSoftKeys.
const (
	SetOnHook    = 0
	SetConnected = 1
	SetRingIn    = 3
	SetOffHook   = 4
	SetDigits    = 6 // digits after the first digit
	SetRingOut   = 8
)

// softKeys are the soft keys of the template, in order: the label
// (the codes "\x80\x01" and so on are the labels in the language of the
// phone) and the event.
var softKeys = []struct {
	label string
	event uint32
}{
	{"\x80\x01", KeyRedial}, {"\x80\x02", KeyNewCall}, {"\x80\x08", KeyBkspc},
	{"\x80\x09", KeyEndCall}, {"\x80\x0b", KeyAnswer}, {"Dial", KeyDial},
}

// softKeySets are the keys of each set, as events.
var softKeySets = map[int][]uint32{
	SetOnHook:    {KeyRedial, KeyNewCall},
	SetConnected: {KeyEndCall},
	SetRingIn:    {KeyAnswer, KeyEndCall},
	SetOffHook:   {KeyRedial, KeyEndCall},
	SetDigits:    {KeyBkspc, KeyEndCall, KeyDial},
	SetRingOut:   {0, KeyEndCall},
}

// NewSoftKeyTemplate makes the soft key template of the phone.
func NewSoftKeyTemplate() Message {
	n := uint32(len(softKeys))
	e := enc(nil).u32(0, n, n)
	for _, k := range softKeys {
		e = e.str(k.label, 16).u32(k.event)
	}
	return e.zero(20 * (32 - len(softKeys))).msg(SoftKeyTemplateRes)
}

// templateIndex returns the place of an event in the soft key template,
// from 1; 0 for none.
func templateIndex(event uint32) uint8 {
	for i, k := range softKeys {
		if k.event == event {
			return uint8(i + 1)
		}
	}
	return 0
}

// NewSoftKeySets makes the soft key sets of the phone.
func NewSoftKeySets() Message {
	const sets = 16
	e := enc(nil).u32(0, sets, sets)
	for s := range sets {
		keys := softKeySets[s]
		var idx [16]uint8
		var info [16]uint16
		for i, ev := range keys {
			if t := templateIndex(ev); t > 0 {
				idx[i], info[i] = t, uint16(300+int(t))
			}
		}
		e = append(e, idx[:]...)
		for _, v := range info {
			e = binary.LittleEndian.AppendUint16(e, v)
		}
	}
	return e.u32(0).msg(SoftKeySetRes)
}

// NewSelectSoftKeys shows a soft key set on the phone.
func NewSelectSoftKeys(l Line, set int) Message {
	return enc(nil).u32(l.Instance, l.Ref, uint32(set), 0xffffffff).msg(SelectSoftKeys)
}

// NewCallState sets the state of a call on the phone.
func NewCallState(state int, l Line) Message {
	return enc(nil).u32(uint32(state), l.Instance, l.Ref, 0, 0, 0).msg(CallState)
}

// NewStartTone plays a tone of the phone.
func NewStartTone(tone int, l Line) Message {
	return enc(nil).u32(uint32(tone), 0, l.Instance, l.Ref).msg(StartTone)
}

// NewStopTone stops the tone of the phone.
func NewStopTone(l Line) Message { return enc(nil).u32(l.Instance, l.Ref, 0).msg(StopTone) }

// NewSetRinger starts or stops the ringer.
//
//   - mode: RingOff, RingInside or RingOutside.
func NewSetRinger(mode int) Message {
	// The second word is 1: the phone rings until the next message.
	return enc(nil).u32(uint32(mode), 1, 1, 0, 0).msg(SetRinger)
}

// NewSetLamp sets the lamp of a button.
//
//   - stimulus: the button kind, for example StimLine or StimVoicemail.
//   - instance: the button number; 0 for the message waiting lamp.
//   - mode: LampOff, LampOn, LampBlink and so on.
func NewSetLamp(stimulus, instance uint32, mode int) Message {
	return enc(nil).u32(stimulus, instance, uint32(mode)).msg(SetLamp)
}

// NewSetSpeaker turns the speaker on (1) or off (2).
func NewSetSpeaker(on bool) Message {
	m := uint32(2)
	if on {
		m = 1
	}
	return enc(nil).u32(m).msg(SetSpeaker)
}

// Party is a name and a number of a CallInfo message.
type Party struct{ Name, Number string }

// NewCallInfo shows the caller and the called party of a call.
//
//   - dir: Inbound or Outbound.
func NewCallInfo(from, to Party, l Line, dir uint32) Message {
	e := enc(nil).str(from.Name, 40).str(from.Number, 24).str(to.Name, 40).str(to.Number, 24).
		u32(l.Instance, l.Ref, dir)
	// The redirect fields, the reasons, the mailboxes and the spare
	// words.
	return e.zero(2*(40+24) + 8 + 4*24 + 12).msg(CallInfo)
}

// NewDialedNumber shows the dialled number of a call.
func NewDialedNumber(number string, l Line) Message {
	return enc(nil).str(number, 24).u32(l.Instance, l.Ref).msg(DialedNumber)
}

// NewDisplayPrompt shows a text in the prompt line of the phone.
//
//   - timeout: the display time; 0 keeps the text.
func NewDisplayPrompt(text string, timeout time.Duration, l Line) Message {
	return enc(nil).u32(uint32(timeout/time.Second)).str(text, 32).u32(l.Instance, l.Ref, 0, 0, 0).msg(DisplayPromptStatus)
}

// NewClearPrompt clears the prompt line.
func NewClearPrompt(l Line) Message {
	return enc(nil).u32(l.Instance, l.Ref).msg(ClearPromptStatus)
}

// NewActivateCallPlane selects the line on the display.
func NewActivateCallPlane(instance uint32) Message {
	return enc(nil).u32(instance).msg(ActivateCallPlane)
}

// Stream tells the phone how to send or receive the RTP of a call.
type Stream struct {
	Ref    uint32 // the conference and party ID: the call reference
	Codec  uint32 // CodecULaw, CodecALaw or CodecG722
	Ptime  uint32 // the packet time in ms, usually 20
	Remote netip.AddrPort
}

// NewOpenReceiveChannel asks the phone to open its RTP port. The phone
// answers with OpenReceiveChannelAck.
func NewOpenReceiveChannel(s Stream) Message {
	return enc(nil).u32(s.Ref, s.Ref, s.Ptime, s.Codec, 0, 0).zero(36 * 4).msg(OpenReceiveChannel)
}

// NewCloseReceiveChannel closes the RTP port of the phone.
func NewCloseReceiveChannel(ref uint32) Message {
	return enc(nil).u32(ref, ref, 0, 0).msg(CloseReceiveChannel)
}

// NewStartMedia tells the phone where to send its RTP.
//
//   - version: the protocol version of the phone; 17 and later have a
//     field for an IPv6 address.
func NewStartMedia(s Stream, version uint8) Message {
	e := enc(nil).u32(s.Ref, s.Ref)
	ip := s.Remote.Addr().Unmap()
	if version >= 17 {
		if ip.Is4() {
			a := ip.As4()
			e = e.u32(0)
			e = append(e, a[:]...)
			e = e.zero(12)
		} else {
			a := ip.As16()
			e = e.u32(1)
			e = append(e, a[:]...)
		}
	} else {
		a := ip.As4()
		e = append(e, a[:]...)
	}
	// The precedence, the voice activity detection, the packets and the
	// bit rate; then the spare words.
	return e.u32(uint32(s.Remote.Port()), s.Ptime, s.Codec, 127, 0, 0, 0).zero(19 * 4).msg(StartMediaTransmission)
}

// NewStopMedia stops the RTP of the phone.
func NewStopMedia(ref uint32) Message {
	return enc(nil).u32(ref, ref, 0, 0, 0).msg(StopMediaTransmission)
}

// NewEmpty makes a message with no data, for example KeepAliveAck or
// CapabilitiesReq.
func NewEmpty(id ID) Message { return Message{ID: id} }
