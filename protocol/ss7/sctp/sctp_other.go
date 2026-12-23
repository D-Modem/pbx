//go:build !linux

package sctp

import (
	"errors"
	"net/netip"
)

// errNoKernelSCTP tells that this system has no kernel SCTP in D-PBX.
var errNoKernelSCTP = errors.New("sctp: kernel SCTP needs Linux; use SCTP over UDP")

// Supported tells if the kernel has SCTP: only on Linux.
func Supported() bool { return false }

// DialSCTP is only on Linux.
func DialSCTP(local, remote netip.AddrPort, ppid uint32) (Conn, error) { return nil, errNoKernelSCTP }

// Listener accepts SCTP associations of the kernel; only on Linux.
type Listener struct{}

// ListenSCTP is only on Linux.
func ListenSCTP(addr netip.AddrPort, ppid uint32) (*Listener, error) { return nil, errNoKernelSCTP }

// Accept is only on Linux.
func (l *Listener) Accept() (Conn, netip.AddrPort, error) {
	return nil, netip.AddrPort{}, errNoKernelSCTP
}

// Close is only on Linux.
func (l *Listener) Close() error { return nil }
