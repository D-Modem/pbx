//go:build linux

// Package tun opens a point-to-point TUN interface for one PPP link.
// The kernel then routes the IP packets of the caller as for pppd.
package tun

import (
	"fmt"
	"net/netip"
	"os"

	"golang.org/x/sys/unix"
)

// Device is an open TUN interface. Read returns one IPv4 packet and
// Write sends one.
type Device struct {
	*os.File
	name string
}

// Config is the configuration of an interface.
type Config struct {
	// Name is the interface name, for example "dpbx%d". The kernel
	// replaces %d with the first free number.
	Name string
	// Local is the address of the server side. Remote is the address
	// of the caller: the kernel adds a host route to it.
	Local, Remote netip.Addr
	// MTU is the MTU of the interface; 0 keeps the kernel default.
	MTU int
}

// Open makes the interface, sets its addresses and MTU and brings it
// up. It needs CAP_NET_ADMIN.
func Open(cfg Config) (*Device, error) {
	if !cfg.Local.Is4() || !cfg.Remote.Is4() {
		return nil, fmt.Errorf("tun: the addresses must be IPv4: %v %v", cfg.Local, cfg.Remote)
	}
	name := cfg.Name
	if name == "" {
		name = "dpbx%d"
	}
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0) // non-blocking: Close stops a Read
	if err != nil {
		return nil, fmt.Errorf("tun: %w", err)
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	ifr.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("tun: TUNSETIFF: %w", err)
	}
	d := &Device{File: os.NewFile(uintptr(fd), "/dev/net/tun"), name: ifr.Name()}
	if err := d.configure(cfg); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Name returns the name of the interface, for example "dpbx0".
func (d *Device) Name() string { return d.name }

// step is one ioctl call that configures the interface.
type step struct {
	req  uint
	what string                  // for the error message
	fill func(*unix.Ifreq) error // sets the value of the request
}

// configure sets the addresses, the MTU and the flags with ioctl calls
// on an IPv4 socket.
func (d *Device) configure(cfg Config) error {
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(s)
	local, remote := cfg.Local.As4(), cfg.Remote.As4()
	steps := []step{
		{unix.SIOCSIFADDR, "address", func(r *unix.Ifreq) error { return r.SetInet4Addr(local[:]) }},
		{unix.SIOCSIFDSTADDR, "peer address", func(r *unix.Ifreq) error { return r.SetInet4Addr(remote[:]) }},
		{unix.SIOCSIFNETMASK, "netmask", func(r *unix.Ifreq) error { return r.SetInet4Addr([]byte{255, 255, 255, 255}) }},
	}
	if cfg.MTU > 0 {
		steps = append(steps, step{unix.SIOCSIFMTU, "MTU", func(r *unix.Ifreq) error { r.SetUint32(uint32(cfg.MTU)); return nil }})
	}
	steps = append(steps, step{unix.SIOCSIFFLAGS, "flags", func(r *unix.Ifreq) error {
		r.SetUint16(unix.IFF_UP | unix.IFF_POINTOPOINT | unix.IFF_RUNNING)
		return nil
	}})
	for _, st := range steps {
		ifr, err := unix.NewIfreq(d.name)
		if err != nil {
			return err
		}
		if err := st.fill(ifr); err != nil {
			return err
		}
		if err := unix.IoctlIfreq(s, st.req, ifr); err != nil {
			return fmt.Errorf("tun: %s of %s: %w", st.what, d.name, err)
		}
	}
	return nil
}
