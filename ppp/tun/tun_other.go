//go:build !linux

package tun

import (
	"errors"
	"net/netip"
	"os"
)

// Device is an open TUN interface. This system has none.
type Device struct{ *os.File }

// Config is the configuration of an interface.
type Config struct {
	Name          string
	Local, Remote netip.Addr
	MTU           int
}

// Open returns an error: TUN interfaces are only on Linux in this
// version.
func Open(Config) (*Device, error) { return nil, errors.New("tun: only on Linux") }

// Name returns "".
func (*Device) Name() string { return "" }
