//go:build !linux

package serial

import "io"

// Open returns ErrUnsupported: D-PBX opens serial ports only on Linux.
func Open(path string) (io.ReadWriteCloser, error) { return nil, ErrUnsupported }

// OpenMode returns ErrUnsupported: D-PBX opens serial ports only on
// Linux.
func OpenMode(path string, m Mode) (io.ReadWriteCloser, error) { return nil, ErrUnsupported }
