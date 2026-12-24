// Package serial opens serial ports in raw mode: the ports of USB
// modems, and the RS-232 and RS-485 links of other equipment.
package serial

import (
	"errors"
	"fmt"
	"slices"
)

// ErrUnsupported tells that this system has no serial ports for
// D-PBX.
var ErrUnsupported = errors.New("serial: not supported on this system")

// Mode is the format of the characters on the line.
type Mode struct {
	Baud     int  // the speed in bit/s, for example 9600
	DataBits int  // 7 or 8
	Parity   byte // 'N' (none), 'E' (even) or 'O' (odd)
	StopBits int  // 1 or 2
}

// Modem is the mode of a USB modem: 115200 bit/s, 8N1. The modem
// ignores the speed.
var Modem = Mode{Baud: 115200, DataBits: 8, Parity: 'N', StopBits: 1}

// ParseMode reads a format such as "7E2" (7 data bits, even parity,
// 2 stop bits) and adds the speed.
//
//   - format: data bits, parity (N, E or O) and stop bits.
//   - baud: the speed in bit/s.
func ParseMode(format string, baud int) (Mode, error) {
	if len(format) != 3 {
		return Mode{}, fmt.Errorf("serial: format %q is not like 8N1 or 7E2", format)
	}
	m := Mode{Baud: baud, DataBits: int(format[0] - '0'), Parity: format[1], StopBits: int(format[2] - '0')}
	return m, m.check()
}

// check makes sure that the system can set the mode.
func (m Mode) check() error {
	switch {
	case m.DataBits != 7 && m.DataBits != 8:
		return fmt.Errorf("serial: %d data bits; use 7 or 8", m.DataBits)
	case m.Parity != 'N' && m.Parity != 'E' && m.Parity != 'O':
		return fmt.Errorf("serial: parity %q; use N, E or O", m.Parity)
	case m.StopBits != 1 && m.StopBits != 2:
		return fmt.Errorf("serial: %d stop bits; use 1 or 2", m.StopBits)
	case !validBaud(m.Baud):
		return fmt.Errorf("serial: %d bit/s is not a standard speed", m.Baud)
	}
	return nil
}

// bauds are the standard speeds.
var bauds = []int{300, 600, 1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200}

// validBaud tells if b is a standard speed.
func validBaud(b int) bool { return slices.Contains(bauds, b) }
