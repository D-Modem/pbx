package rtp

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

// TestDatagrams sends whole packets in two directions with no RTP
// processing. An audio packet must not latch the session.
func TestDatagrams(t *testing.T) {
	a, b := pair(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// A late audio packet from another socket is dropped.
	late, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(lo))
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	rtpPkt := make([]byte, 172)
	rtpPkt[0], rtpPkt[1] = 0x80, 8
	late.WriteToUDPAddrPort(rtpPkt, b.LocalAddr())

	udptl := []byte{0, 1, 2, 3, 4}
	if err := a.WriteDatagram(ctx, udptl); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	n, err := b.ReadDatagram(ctx, buf)
	if err != nil || !bytes.Equal(buf[:n], udptl) {
		t.Fatalf("b got %x %v, want %x", buf[:n], err, udptl)
	}
	// b latched on a, not on the late packet.
	if err := b.WriteDatagram(ctx, []byte{9, 8}); err != nil {
		t.Fatal(err)
	}
	n, err = a.ReadDatagram(ctx, buf)
	if err != nil || !bytes.Equal(buf[:n], []byte{9, 8}) {
		t.Fatalf("a got %x %v", buf[:n], err)
	}
}

// TestReadKeepsLatePacket checks that a packet that arrives after the
// context of a reader ends goes to the next reader.
func TestReadKeepsLatePacket(t *testing.T) {
	a, b := pair(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := b.ReadDatagram(ctx, make([]byte, 1500))
		done <- err
	}()
	<-started
	time.Sleep(10 * time.Millisecond) // the reader waits in the socket
	cancel()
	a.WriteDatagram(context.Background(), []byte{7, 7, 7})
	if err := <-done; err == nil {
		t.Fatal("the old reader got the packet")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	buf := make([]byte, 1500)
	n, err := b.ReadDatagram(ctx2, buf)
	if err != nil || !bytes.Equal(buf[:n], []byte{7, 7, 7}) {
		t.Fatalf("new reader got %x %v", buf[:n], err)
	}
}
