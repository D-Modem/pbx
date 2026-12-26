package itelex

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// TestPackets writes and reads packets, and finds an ASCII peer.
func TestPackets(t *testing.T) {
	var b []byte
	b = Append(b, Packet{Type: DirectDial, Data: []byte{0}})
	b = Append(b, Packet{Type: BaudotData, Data: []byte{1, 2, 3}})
	b = Append(b, Packet{Type: End})
	r := bufio.NewReader(bytes.NewReader(b))
	for _, want := range []Packet{{DirectDial, []byte{0}}, {BaudotData, []byte{1, 2, 3}}, {End, []byte{}}} {
		p, err := Read(r)
		if err != nil || p.Type != want.Type || !bytes.Equal(p.Data, want.Data) {
			t.Fatalf("got %v %v, want %v", p, err, want)
		}
	}
	if _, err := Read(bufio.NewReader(bytes.NewReader([]byte("HELLO")))); err != ErrASCII {
		t.Fatalf("got %v", err)
	}
}

// TestFlip checks the bit order of the codes.
func TestFlip(t *testing.T) {
	// E is 00001 in the order of ITA2; i-Telex sends 10000.
	if got := Flip([]byte{0x01, 0x1f, 0x03}); !bytes.Equal(got, []byte{0x10, 0x1f, 0x18}) {
		t.Fatalf("got %x", got)
	}
}

// TestExtension checks the octet of a direct dial.
func TestExtension(t *testing.T) {
	for _, ext := range []string{"", "0", "5", "00", "07", "42", "99"} {
		b, err := EncodeExtension(ext)
		if err != nil || DecodeExtension(b) != ext {
			t.Errorf("%q: %d %v %q", ext, b, err, DecodeExtension(b))
		}
	}
	for _, bad := range []string{"123", "a"} {
		if _, err := EncodeExtension(bad); err == nil {
			t.Errorf("no error for %q", bad)
		}
	}
}

// reply makes the answer of a number server for a number.
func reply(number uint32) []byte {
	d := make([]byte, peerReplyLen)
	binary.LittleEndian.PutUint32(d, number)
	copy(d[4:], "Fab Lab")
	d[46] = 2
	copy(d[87:], []byte{192, 0, 2, 7})
	binary.LittleEndian.PutUint16(d[91:], 2342)
	d[93] = 110
	return Append(nil, Packet{Type: peerReplyV1, Data: d})
}

// TestQuery asks a fake number server.
func TestQuery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			q := make([]byte, 7)
			c.Read(q)
			n := binary.LittleEndian.Uint32(q[2:])
			if n == 234200 {
				c.Write(reply(n))
			} else {
				c.Write([]byte{peerNotFound, 0})
			}
			c.Close()
		}
	}()
	p, err := Query(ln.Addr().String(), 234200, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Fab Lab" || p.Target() != "192.0.2.7:2342" || p.Extension != "0" || !p.Baudot() {
		t.Fatalf("got %+v", p)
	}
	if _, err := Query(ln.Addr().String(), 1, time.Second); err != ErrNotFound {
		t.Fatalf("got %v", err)
	}
}

// BenchmarkPacket writes and reads one full BaudotData packet.
func BenchmarkPacket(b *testing.B) {
	data := bytes.Repeat([]byte{0x03, 0x18}, MaxData/2)
	buf := make([]byte, 0, 64)
	r := bufio.NewReader(nil)
	for b.Loop() {
		buf = Append(buf[:0], Packet{Type: BaudotData, Data: Flip(data)})
		r.Reset(bytes.NewReader(buf))
		if _, err := Read(r); err != nil {
			b.Fatal(err)
		}
	}
}
