//go:build linux

package qos

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// tos reads the IPv4 TOS octet of a socket.
func tos(t testing.TB, c syscall.Conn) int {
	t.Helper()
	rc, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var v int
	var gerr error
	rc.Control(func(fd uintptr) { v, gerr = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TOS) })
	if gerr != nil {
		t.Fatal(gerr)
	}
	return v
}

// listen opens a UDP socket on the loopback address.
func listen(t testing.TB) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// TestSetConn checks the TOS octet after SetConn: DSCP 46 is 0xb8.
func TestSetConn(t *testing.T) {
	c := listen(t)
	if err := SetConn(c, EF); err != nil {
		t.Fatal(err)
	}
	if got := tos(t, c); got != 0xb8 {
		t.Errorf("TOS %#x, want 0xb8", got)
	}
	if err := SetConn(struct{}{}, EF); err != nil {
		t.Errorf("a connection with no socket: %v", err)
	}
}

// TestPacketConn checks that each packet gets the mark of its address.
func TestPacketConn(t *testing.T) {
	c := listen(t)
	a, b := listen(t), listen(t)
	pc, err := NewPacketConn(c, func(addr net.Addr) int {
		if addr.String() == a.LocalAddr().String() {
			return CS3
		}
		return BestEffort
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		to   *net.UDPConn
		want int
	}{{a, CS3 << 2}, {b, 0}, {a, CS3 << 2}} {
		if _, err := pc.WriteTo([]byte("x"), tc.to.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		if got := tos(t, c); got != tc.want {
			t.Errorf("to %s: TOS %#x, want %#x", tc.to.LocalAddr(), got, tc.want)
		}
	}
}

// TestCheck checks the range of a value.
func TestCheck(t *testing.T) {
	if Check("x", 63) != nil || Check("x", 64) == nil || Check("x", -1) == nil {
		t.Error("Check")
	}
}

// BenchmarkWriteTo compares a plain UDP write with a PacketConn write:
// "same" has one mark, "alternate" changes the mark at each packet,
// the worst case (a socket option for each packet).
func BenchmarkWriteTo(b *testing.B) {
	pkt := make([]byte, 600) // about the size of a SIP request
	sink := listen(b)
	to := sink.LocalAddr()
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := sink.ReadFrom(buf); err != nil {
				return
			}
		}
	}()
	b.Run("plain", func(b *testing.B) {
		c := listen(b)
		for b.Loop() {
			c.WriteTo(pkt, to)
		}
	})
	b.Run("same", func(b *testing.B) {
		pc, _ := NewPacketConn(listen(b), func(net.Addr) int { return CS3 })
		for b.Loop() {
			pc.WriteTo(pkt, to)
		}
	})
	b.Run("alternate", func(b *testing.B) {
		n := 0
		pc, _ := NewPacketConn(listen(b), func(net.Addr) int { n++; return n % 2 * CS3 })
		for b.Loop() {
			pc.WriteTo(pkt, to)
		}
	})
}
