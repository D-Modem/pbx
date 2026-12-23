//go:build !linux

package m3ua

import (
	"errors"
	"net/netip"
)

// errNoKernelSCTP tells that this system has no kernel SCTP in D-PBX.
var errNoKernelSCTP = errors.New("m3ua: kernel SCTP needs Linux; use SCTP over UDP")

// Supported tells if the kernel has SCTP: only on Linux.
func Supported() bool { return false }

// DialSCTP is only on Linux.
func DialSCTP(local, remote netip.AddrPort) (Conn, error) { return nil, errNoKernelSCTP }

// Listener accepts SCTP associations of the kernel; only on Linux.
type Listener struct{}

// ListenSCTP is only on Linux.
func ListenSCTP(addr netip.AddrPort) (*Listener, error) { return nil, errNoKernelSCTP }

// Accept is only on Linux.
func (l *Listener) Accept() (Conn, netip.AddrPort, error) {
	return nil, netip.AddrPort{}, errNoKernelSCTP
}

// Close is only on Linux.
func (l *Listener) Close() error { return nil }
