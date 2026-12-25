package pcap

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/netip"
	"testing"
	"time"
)

// TestWriteUDP writes one IPv4 and one IPv6 packet and checks the
// record headers, the IP header checksum and the UDP checksum.
func TestWriteUDP(t *testing.T) {
	var f bytes.Buffer
	w, err := NewWriter(&f)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(1766400000, 123456000)
	payload := []byte{0x80, 0x00, 0x00, 0x01, 0, 0, 0, 160, 1, 2, 3, 4, 0xff}
	v4s, v4d := netip.MustParseAddrPort("192.0.2.1:10000"), netip.MustParseAddrPort("198.51.100.2:20000")
	v6s, v6d := netip.MustParseAddrPort("[2001:db8::1]:10000"), netip.MustParseAddrPort("[2001:db8::2]:20000")
	if err := w.WriteUDP(ts, v4s, v4d, payload); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteUDP(ts, v6s, v6d, payload); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteUDP(ts, v4s, v6d, payload); err != ErrFamily {
		t.Fatalf("mixed families: err = %v", err)
	}

	b := f.Bytes()
	if binary.LittleEndian.Uint32(b) != 0xa1b2c3d4 || binary.LittleEndian.Uint32(b[20:]) != LinkTypeRaw {
		t.Fatalf("file header % x", b[:24])
	}
	b = b[24:]

	// The IPv4 record.
	if sec, us := binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:]); sec != 1766400000 || us != 123456 {
		t.Fatalf("time %d.%06d", sec, us)
	}
	n := int(binary.LittleEndian.Uint32(b[8:]))
	if n != 20+8+len(payload) {
		t.Fatalf("IPv4 record length %d", n)
	}
	ip := b[16 : 16+n]
	if checksum(0, ip[:20]) != 0 {
		t.Fatal("IPv4 header checksum is wrong")
	}
	if !bytes.Equal(ip[28:], payload) || binary.BigEndian.Uint16(ip[22:]) != 20000 {
		t.Fatalf("IPv4 UDP: % x", ip[20:])
	}
	b = b[16+n:]

	// The IPv6 record: the UDP checksum over the pseudo-header must
	// verify to 0.
	n = int(binary.LittleEndian.Uint32(b[8:]))
	ip = b[16 : 16+n]
	if n != 40+8+len(payload) || ip[0]>>4 != 6 {
		t.Fatalf("IPv6 record: length %d, version %d", n, ip[0]>>4)
	}
	var sum uint32
	sum = sumWords(sum, ip[8:40])
	sum += uint32(n-40) + 17
	if checksum(sum, ip[40:]) != 0 {
		t.Fatal("UDP checksum over IPv6 is wrong")
	}
}

func BenchmarkWriteUDP(b *testing.B) {
	w, _ := NewWriter(discard{})
	src, dst := netip.MustParseAddrPort("192.0.2.1:10000"), netip.MustParseAddrPort("198.51.100.2:20000")
	payload := make([]byte, 172)
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		w.WriteUDP(now, src, dst, payload)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// TestReader reads back what Writer writes, for IPv4 and IPv6.
func TestReader(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewWriter(&buf)
	t0 := time.Unix(1700000000, 123000)
	pairs := [][2]string{{"192.0.2.1:5060", "198.51.100.2:5070"}, {"[2001:db8::1]:10000", "[2001:db8::2]:20000"}}
	for i, p := range pairs {
		if err := w.WriteUDP(t0.Add(time.Duration(i)*time.Second), netip.MustParseAddrPort(p[0]), netip.MustParseAddrPort(p[1]), []byte{byte(i), 1, 2}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range pairs {
		pkt, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if pkt.Src.String() != p[0] || pkt.Dst.String() != p[1] || !bytes.Equal(pkt.Payload, []byte{byte(i), 1, 2}) || !pkt.Time.Equal(t0.Add(time.Duration(i)*time.Second)) {
			t.Errorf("packet %d = %+v", i, pkt)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Errorf("end: %v", err)
	}
	if _, err := NewReader(bytes.NewReader(make([]byte, 24))); err != ErrFormat {
		t.Errorf("bad header: %v", err)
	}
}
