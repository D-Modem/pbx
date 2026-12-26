// Package callerid makes the data signals of an analog phone line: the
// caller ID (Telcordia GR-30 and ETSI EN 300 659), the message waiting
// indication, and the ADSI display messages (Telcordia SR-3004). The
// signals are 1200 bit/s FSK, Bell 202 in North America and V.23 in
// Europe, with the alert tones that come before them.
package callerid

import (
	"math"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/tone"
)

// rate is the sample rate of all the sound, in Hz.
const rate = 8000

// baud is the bit rate of the FSK signal.
const baud = 1200

// FSK is a 1200 bit/s FSK modulation: the frequency of a 1 bit (mark)
// and of a 0 bit (space), in Hz.
type FSK struct {
	Mark, Space float64
}

// The two modulations.
var (
	Bell202 = FSK{Mark: 1200, Space: 2200} // North America (GR-30)
	V23     = FSK{Mark: 1300, Space: 2100} // Europe (EN 300 659)
)

// level is the level of the FSK signal: -13.5 dBm0 (GR-30).
var level = tone.Amplitude(-13.5)

// The preambles of the data, in bits.
const (
	// SeizureBits is the channel seizure: alternate 0 and 1 bits,
	// before the data of an on-hook signal (Type I).
	SeizureBits = 300
	// OnHookMarks are the mark bits after the channel seizure.
	OnHookMarks = 180
	// OffHookMarks are the mark bits before the data of an off-hook
	// signal (Type II and ADSI). There is no channel seizure.
	OffHookMarks = 80
)

// Modulate appends the sound of a data signal to dst.
//
//   - seizure: the bits of channel seizure (SeizureBits or 0).
//   - marks: the mark bits before the data.
//   - data: the bytes, each with a start bit (0), the 8 bits from the
//     lowest, and a stop bit (1). A few mark bits follow the last
//     byte, so that the receiver gets the last stop bit.
func (m FSK) Modulate(dst []int16, seizure, marks int, data []byte) []int16 {
	g := modulator{fsk: m, out: dst}
	for i := range seizure {
		g.bit(i%2 == 1)
	}
	for range marks {
		g.bit(true)
	}
	for _, b := range data {
		g.bit(false)
		for i := range 8 {
			g.bit(b>>i&1 == 1)
		}
		g.bit(true)
	}
	for range 5 {
		g.bit(true)
	}
	return g.out
}

// modulator makes continuous-phase FSK at 8000 samples per second.
type modulator struct {
	fsk   FSK
	phase float64 // the phase of the carrier, in radians
	bits  int     // the bits made
	out   []int16
}

// bit appends the sound of one bit. A bit takes 6.67 samples, so the
// bits take 6 or 7 samples: bit n ends at sample ceil(n * 20 / 3).
func (g *modulator) bit(one bool) {
	f := g.fsk.Space
	if one {
		f = g.fsk.Mark
	}
	step := 2 * math.Pi * f / rate
	g.bits++
	for range bitEnd(g.bits) - bitEnd(g.bits-1) {
		g.out = append(g.out, int16(level*math.Sin(g.phase)))
		g.phase = math.Mod(g.phase+step, 2*math.Pi)
	}
}

// bitEnd returns the sample where bit n ends: ceil(n * 8000 / 1200).
func bitEnd(n int) int { return (n*rate + baud - 1) / baud }

// Samples returns the number of samples that Modulate makes for the
// same arguments, without the sound.
func Samples(seizure, marks, dataBytes int) int {
	return bitEnd(seizure + marks + dataBytes*10 + 5)
}

// Duration returns how long a signal of n samples takes.
func Duration(n int) time.Duration { return time.Duration(n) * time.Second / rate }

// tones makes the sum of some sines for a time.
//
//   - freqs: the frequencies in Hz.
//   - dbm0: the level of each sine.
func tones(d time.Duration, dbm0 float64, freqs ...float64) []int16 {
	a := tone.Amplitude(dbm0)
	out := make([]int16, int(d*rate/time.Second))
	for i := range out {
		v := 0.0
		for _, f := range freqs {
			v += math.Sin(2 * math.Pi * f * float64(i) / rate)
		}
		out[i] = int16(a * v)
	}
	return out
}

// CAS returns the CPE alerting signal: 2130 Hz and 2750 Hz for 80 ms.
// It asks the phone to mute its handset and to send a DTMF key that
// tells what it can receive: 'A' (ADSI) or 'D' (caller ID only).
func CAS() []int16 { return tones(80*time.Millisecond, -15, 2130, 2750) }

// SAS returns the subscriber alerting signal of call waiting: 440 Hz
// for 300 ms.
func SAS() []int16 { return tones(300*time.Millisecond, -13, 440) }

// The message types.
const (
	TypeSDMFCallerID = 0x04 // single data message: date, time and number
	TypeMDMFCallerID = 0x80 // multiple data message: call setup
	TypeMDMFMWI      = 0x82 // multiple data message: message waiting
	TypeADSIDisplay  = 0x84 // ADSI server display control
	TypeADSIDownload = 0x85 // ADSI feature download
)

// The parameters of an MDMF message.
const (
	paramTime         = 0x01 // MMDDHHMM
	paramNumber       = 0x02
	paramNumberAbsent = 0x04 // 'O' or 'P'
	paramName         = 0x07
	paramNameAbsent   = 0x08 // 'O' or 'P'
	paramMWI          = 0x0b // 0xff on, 0x00 off
)

// The reasons that a number or a name is absent.
const (
	Unavailable = 'O' // out of area: the network does not know it
	Private     = 'P' // the caller hides it
)

// Info is the caller ID of one call.
type Info struct {
	Time time.Time // the local time of the call
	// Number is the calling number. Only the digits and the "+" are
	// sent, at most 20.
	Number string
	// Name is the calling name. At most 15 characters are sent.
	Name string
	// Private tells that the caller hides the number and the name.
	Private bool
}

// MDMF returns the call setup message (multiple data message format)
// with its checksum. An empty number or name goes as "out of area",
// or as "private" when Private is set.
func (i Info) MDMF() []byte {
	b := []byte{TypeMDMFCallerID, 0}
	b = appendParam(b, paramTime, []byte(i.Time.Format("01021504")))
	reason := byte(Unavailable)
	if i.Private {
		reason = Private
	}
	if n := number(i.Number); n != "" && !i.Private {
		b = appendParam(b, paramNumber, []byte(n))
	} else {
		b = appendParam(b, paramNumberAbsent, []byte{reason})
	}
	if n := name(i.Name); n != "" && !i.Private {
		b = appendParam(b, paramName, []byte(n))
	} else {
		b = appendParam(b, paramNameAbsent, []byte{reason})
	}
	return finish(b)
}

// number keeps the digits and the "+" of a number, at most 20.
func number(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '+' || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s)
	return s[:min(len(s), 20)]
}

// name keeps the printable ASCII characters of a name, at most 15.
func name(s string) string { return printable(s, 15) }

// printable keeps the printable ASCII characters of a text, at most n,
// with no spaces at the ends.
func printable(s string, n int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r >= 0x20 && r < 0x7f {
			return r
		}
		return -1
	}, s))
	return strings.TrimSpace(s[:min(len(s), n)])
}

// MWI returns the message waiting message (MDMF) with its checksum.
//
//   - on: true lights the lamp and gives a stutter dial tone on the
//     phone; false turns them off.
func MWI(on bool) []byte {
	v := byte(0)
	if on {
		v = 0xff
	}
	return finish(appendParam([]byte{TypeMDMFMWI, 0}, paramMWI, []byte{v}))
}

// ADSI returns one ADSI message with its checksum: the type, the
// length, the message number and the payload (SR-3004).
//
//   - msgType: TypeADSIDisplay or TypeADSIDownload.
//   - seq: the number of the message in its group, from 1.
//   - payload: at most 254 bytes; the rest is dropped.
func ADSI(msgType byte, seq int, payload []byte) []byte {
	payload = payload[:min(len(payload), 254)]
	b := append([]byte{msgType, byte(len(payload) + 1), byte(seq)}, payload...)
	return append(b, checksum(b))
}

// appendParam appends one MDMF parameter.
func appendParam(b []byte, p byte, v []byte) []byte {
	return append(append(b, p, byte(len(v))), v...)
}

// finish sets the length of an MDMF message and appends its checksum.
func finish(b []byte) []byte {
	b[1] = byte(len(b) - 2)
	return append(b, checksum(b))
}

// checksum returns the two's complement of the sum of the bytes, so
// that the sum of a message and its checksum is 0 modulo 256.
func checksum(b []byte) byte {
	var s byte
	for _, c := range b {
		s += c
	}
	return -s
}
