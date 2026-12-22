//go:build unix

// Package pool gives each PPP link an IP address from a range. Each
// modem call runs its own dpbx process, so the pool keeps its state in
// lock files: one file for each address in a directory. A process
// holds the lock of its address while the link runs, and the kernel
// releases the lock when the process ends, also after a crash.
package pool

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrFull tells that all addresses of the pool are in use.
var ErrFull = errors.New("pool: all addresses are in use")

// Pool is a range of IPv4 addresses.
type Pool struct {
	dir         string
	first, last netip.Addr
}

// New makes a pool. It makes the directory if it does not exist.
//
//   - dir: the directory of the lock files, for example /run/dpbx/ppp.
//   - first, last: the range of addresses, both included.
func New(dir string, first, last netip.Addr) (*Pool, error) {
	if !first.Is4() || !last.Is4() || last.Less(first) {
		return nil, fmt.Errorf("pool: the range %v-%v is not valid", first, last)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	return &Pool{dir: dir, first: first, last: last}, nil
}

// Lease is an address that a link uses. Release gives it back.
type Lease struct {
	Addr netip.Addr
	f    *os.File
}

// Release gives the address back to the pool.
func (l *Lease) Release() error { return l.f.Close() }

// Take returns the first free address of the pool.
func (p *Pool) Take() (*Lease, error) {
	for a := p.first; a.IsValid() && !p.last.Less(a); a = a.Next() {
		f, err := os.OpenFile(filepath.Join(p.dir, a.String()), os.O_RDWR|os.O_CREATE, 0o640)
		if err != nil {
			return nil, err
		}
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return &Lease{Addr: a, f: f}, nil
		}
		f.Close()
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("pool: lock %v: %w", a, err)
		}
	}
	return nil, ErrFull
}
