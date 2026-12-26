//go:build !(linux && (amd64 || arm64 || 386 || arm || riscv64))

package dahdi

import "log/slog"

// OpenD is only on Linux.
func OpenD(n int, log *slog.Logger) (*DChannel, error) { return nil, ErrNotSupported }

// OpenB is only on Linux.
func OpenB(n int, ulaw, data bool, log *slog.Logger) (*BChannel, error) {
	return nil, ErrNotSupported
}

// OpenFXS is only on Linux.
func OpenFXS(n int, ulaw bool, log *slog.Logger) (*FXS, error) { return nil, ErrNotSupported }

// OpenCAS is only on Linux.
func OpenCAS(n int, ulaw bool, log *slog.Logger) (*CAS, error) { return nil, ErrNotSupported }
