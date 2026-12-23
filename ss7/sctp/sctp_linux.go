//go:build linux

package sctp

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The SCTP socket constants of Linux (linux/sctp.h).
const (
	ipprotoSCTP   = 132
	sctpInitMsg   = 2  // SCTP_INITMSG
	sctpNoDelay   = 3  // SCTP_NODELAY
	sctpEvents    = 11 // SCTP_EVENTS
	sctpSndRcv    = 1  // SCTP_SNDRCV, the ancillary data type
	sndRcvInfoLen = 32 // sizeof(struct sctp_sndrcvinfo)
)

// kernelConn is a one-to-one SCTP socket of the Linux kernel.
type kernelConn struct {
	f       *os.File // the socket; its methods use the Go poller
	streams uint16
	ppid    uint32
	wmu     sync.Mutex
}

// Supported tells if the kernel has SCTP. Without it, use SCTP over UDP.
func Supported() bool {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, ipprotoSCTP)
	if err != nil {
		return false
	}
	unix.Close(fd)
	return true
}

// socket makes an SCTP socket for an address family, with the stream
// counts, no Nagle delay and the receive information of each message.
func socket(addr netip.AddrPort) (int, error) {
	family := unix.AF_INET
	if addr.Addr().Is6() && !addr.Addr().Is4In6() {
		family = unix.AF_INET6
	}
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, ipprotoSCTP)
	if err != nil {
		return -1, fmt.Errorf("sctp: sctp socket: %w", err)
	}
	// struct sctp_initmsg: out streams, max in streams, attempts, timeout.
	var init [8]byte
	binary.NativeEndian.PutUint16(init[0:], streamCount)
	binary.NativeEndian.PutUint16(init[2:], streamCount)
	// struct sctp_event_subscribe: the first byte is data_io_event.
	events := [14]byte{1}
	for _, o := range []struct {
		name int
		val  []byte
	}{{sctpInitMsg, init[:]}, {sctpEvents, events[:]}} {
		if err := setsockopt(fd, o.name, o.val); err != nil {
			unix.Close(fd)
			return -1, err
		}
	}
	unix.SetsockoptInt(fd, ipprotoSCTP, sctpNoDelay, 1)
	return fd, nil
}

// setsockopt sets an SCTP socket option from bytes.
func setsockopt(fd, name int, val []byte) error {
	_, _, e := unix.Syscall6(unix.SYS_SETSOCKOPT, uintptr(fd), ipprotoSCTP, uintptr(name),
		uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)), 0)
	if e != 0 {
		return fmt.Errorf("sctp: sctp option %d: %w", name, e)
	}
	return nil
}

// sockaddr returns the socket address of an address and port.
func sockaddr(a netip.AddrPort) unix.Sockaddr {
	if a.Addr().Is4() || a.Addr().Is4In6() {
		return &unix.SockaddrInet4{Port: int(a.Port()), Addr: a.Addr().Unmap().As4()}
	}
	return &unix.SockaddrInet6{Port: int(a.Port()), Addr: a.Addr().As16()}
}

// DialSCTP makes an SCTP association with the kernel, as a client.
//
//   - local: the local address; a zero value lets the kernel choose.
//   - remote: the far end.
//   - ppid: the payload protocol identifier of the messages.
func DialSCTP(local, remote netip.AddrPort, ppid uint32) (Conn, error) {
	fd, err := socket(remote)
	if err != nil {
		return nil, err
	}
	if local.IsValid() {
		if err := unix.Bind(fd, sockaddr(local)); err != nil {
			unix.Close(fd)
			return nil, fmt.Errorf("sctp: bind %s: %w", local, err)
		}
	}
	if err := unix.Connect(fd, sockaddr(remote)); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("sctp: connect %s: %w", remote, err)
	}
	return newKernelConn(fd, ppid)
}

// Listener accepts SCTP associations of the kernel.
type Listener struct {
	f    *os.File
	ppid uint32
}

// ListenSCTP listens for SCTP associations on an address.
//
//   - ppid: the payload protocol identifier of the messages.
func ListenSCTP(addr netip.AddrPort, ppid uint32) (*Listener, error) {
	fd, err := socket(addr)
	if err != nil {
		return nil, err
	}
	unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
	if err := unix.Bind(fd, sockaddr(addr)); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("sctp: bind %s: %w", addr, err)
	}
	if err := unix.Listen(fd, 16); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &Listener{f: os.NewFile(uintptr(fd), "sctp-listen"), ppid: ppid}, nil
}

// Accept waits for the next association and returns it with the
// address of the far end.
func (l *Listener) Accept() (Conn, netip.AddrPort, error) {
	rc, err := l.f.SyscallConn()
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	var nfd int
	var sa unix.Sockaddr
	var aerr error
	err = rc.Read(func(fd uintptr) bool {
		nfd, sa, aerr = unix.Accept4(int(fd), unix.SOCK_CLOEXEC)
		return aerr != unix.EAGAIN
	})
	if err == nil {
		err = aerr
	}
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	var from netip.AddrPort
	switch a := sa.(type) {
	case *unix.SockaddrInet4:
		from = netip.AddrPortFrom(netip.AddrFrom4(a.Addr), uint16(a.Port))
	case *unix.SockaddrInet6:
		from = netip.AddrPortFrom(netip.AddrFrom16(a.Addr), uint16(a.Port))
	}
	c, err := newKernelConn(nfd, l.ppid)
	return c, from, err
}

// Close stops the listener.
func (l *Listener) Close() error { return l.f.Close() }

// newKernelConn wraps a connected socket for the Go poller.
func newKernelConn(fd int, ppid uint32) (Conn, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &kernelConn{f: os.NewFile(uintptr(fd), "sctp"), streams: streamCount, ppid: ppid}, nil
}

// Recv reads one message and the stream of its receive information.
func (c *kernelConn) Recv(buf []byte) (int, uint16, error) {
	rc, err := c.f.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	oob := make([]byte, unix.CmsgSpace(sndRcvInfoLen))
	var n, oobn, flags int
	var rerr error
	err = rc.Read(func(fd uintptr) bool {
		n, oobn, flags, _, rerr = unix.Recvmsg(int(fd), buf, oob, 0)
		return rerr != unix.EAGAIN
	})
	if err == nil {
		err = rerr
	}
	if err != nil {
		return 0, 0, err
	}
	if n == 0 && flags&unix.MSG_EOR == 0 {
		return 0, 0, ErrClosed
	}
	var stream uint16
	if msgs, err := unix.ParseSocketControlMessage(oob[:oobn]); err == nil {
		for _, m := range msgs {
			if m.Header.Level == ipprotoSCTP && m.Header.Type == sctpSndRcv && len(m.Data) >= 2 {
				stream = binary.NativeEndian.Uint16(m.Data)
			}
		}
	}
	return n, stream, nil
}

// Send sends one message on a stream with the payload protocol
// identifier of the association.
func (c *kernelConn) Send(stream uint16, b []byte) error {
	// struct sctp_sndrcvinfo: stream, ssn, flags, pad, ppid (network
	// order), context, timetolive, tsn, cumtsn, assoc_id.
	info := make([]byte, sndRcvInfoLen)
	binary.NativeEndian.PutUint16(info[0:], stream)
	binary.BigEndian.PutUint32(info[8:], c.ppid)
	oob := make([]byte, unix.CmsgSpace(sndRcvInfoLen))
	h := (*unix.Cmsghdr)(unsafe.Pointer(&oob[0]))
	h.Level, h.Type = ipprotoSCTP, sctpSndRcv
	h.SetLen(unix.CmsgLen(sndRcvInfoLen))
	copy(oob[unix.CmsgLen(0):], info)

	rc, err := c.f.SyscallConn()
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	var werr error
	err = rc.Write(func(fd uintptr) bool {
		werr = unix.Sendmsg(int(fd), b, oob, nil, 0)
		return werr != unix.EAGAIN
	})
	if err == nil {
		err = werr
	}
	return err
}

// Streams returns the number of outbound streams that D-PBX asked for.
func (c *kernelConn) Streams() uint16 { return c.streams }

// Close ends the association.
func (c *kernelConn) Close() error { return c.f.Close() }
