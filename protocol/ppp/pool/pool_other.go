//go:build !unix

// Package pool gives each PPP link an IP address from a range. This
// system has no file locks for it.
package pool

import (
	"errors"
	"net/netip"
)

// ErrFull tells that all addresses of the pool are in use.
var ErrFull = errors.New("pool: all addresses are in use")

// Pool is a range of IPv4 addresses.
type Pool struct{}

// Lease is an address that a link uses.
type Lease struct{ Addr netip.Addr }

// New returns an error on this system.
func New(string, netip.Addr, netip.Addr) (*Pool, error) {
	return nil, errors.New("pool: only on Unix systems")
}

// Take returns ErrFull.
func (*Pool) Take() (*Lease, error) { return nil, ErrFull }

// Release does nothing.
func (*Lease) Release() error { return nil }
