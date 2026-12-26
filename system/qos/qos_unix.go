//go:build unix

package qos

import (
	"errors"

	"golang.org/x/sys/unix"
)

// setTOS sets the IPv4 TOS octet and the IPv6 traffic class of a
// socket. One of the two fails on a socket of one family only.
//
//   - fd: the socket.
//   - tos: the octet: the DSCP value in the 6 high bits.
func setTOS(fd uintptr, tos int) error {
	e4 := unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TOS, tos)
	e6 := unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_TCLASS, tos)
	if e4 != nil && e6 != nil {
		return errors.Join(e4, e6)
	}
	return nil
}
