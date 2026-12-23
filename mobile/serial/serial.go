// Package serial opens the serial ports of USB modems in raw mode.
package serial

import "errors"

// ErrUnsupported tells that this system has no serial ports for
// D-PBX.
var ErrUnsupported = errors.New("serial: not supported on this system")
