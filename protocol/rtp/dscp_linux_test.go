package rtp

import (
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"
)

// TestListenDSCP checks that a session with DSCP 46 marks its socket:
// the TOS octet is 0xb8.
func TestListenDSCP(t *testing.T) {
	s, err := Listen(netip.MustParseAddrPort("127.0.0.1:0"), SessionConfig{DSCP: 46})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rc, err := s.conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var tos int
	rc.Control(func(fd uintptr) { tos, err = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TOS) })
	if err != nil || tos != 0xb8 {
		t.Errorf("TOS %#x %v, want 0xb8", tos, err)
	}
}
