package capture

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/protocol/pcap"
	"github.com/D-Modem/pbx/protocol/siptrace"
)

// invite makes a SIP INVITE from user 201 to 300.
func invite(callID string) []byte {
	return []byte("INVITE sip:300@pbx SIP/2.0\r\nVia: SIP/2.0/UDP 192.0.2.10;branch=z9hG4bK1\r\nFrom: <sip:201@pbx>;tag=a\r\nTo: <sip:300@pbx>\r\nCall-ID: " +
		callID + "\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n")
}

// rtpPacket makes a PCMU packet of 160 samples of one value.
func rtpPacket(ssrc uint32, seq uint16, ts uint32, v byte) []byte {
	b := make([]byte, 12, 172)
	b[0], b[1] = 0x80, 0
	binary.BigEndian.PutUint16(b[2:], seq)
	binary.BigEndian.PutUint32(b[4:], ts)
	binary.BigEndian.PutUint32(b[8:], ssrc)
	return append(b, bytes.Repeat([]byte{v}, 160)...)
}

var (
	pbxAddr   = netip.MustParseAddrPort("192.0.2.1:20000")
	phoneAddr = netip.MustParseAddrPort("192.0.2.10:30000")
)

// TestCapture captures one call by user, plays its audio and deletes
// it.
func TestCapture(t *testing.T) {
	rec := siptrace.New(0, 0)
	m, err := New(t.TempDir(), rec)
	if err != nil {
		t.Fatal(err)
	}
	m.RTP("c0", true, pbxAddr, phoneAddr, rtpPacket(1, 1, 0, 0xff)) // no capture runs
	info, err := m.Start(Filter{User: "300"}, time.Minute, 0, "ann")
	if err != nil {
		t.Fatal(err)
	}
	rec.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.10:5060", invite("c1"))
	rec.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.11:5060", []byte(string(invite("c2"))[:0])) // nothing
	loud := g711.EncodeULaw(8000)
	for i := range 10 {
		m.RTP("c1", false, pbxAddr, phoneAddr, rtpPacket(7, uint16(i), uint32(160*i), loud))
		m.RTP("c1", true, pbxAddr, phoneAddr, rtpPacket(9, uint16(i), uint32(1000+160*i), 0xff))
		m.RTP("c9", true, pbxAddr, phoneAddr, rtpPacket(5, uint16(i), 0, 0xff)) // another call
	}
	if _, err := m.Open(info.ID); err == nil {
		t.Error("a running capture opened")
	}
	if l := m.List(); len(l) != 1 || !l[0].Running || l[0].Packets != 21 || l[0].Calls != 1 {
		t.Fatalf("list = %+v", l)
	}
	if err := m.Stop(info.ID); err != nil {
		t.Fatal(err)
	}
	m.RTP("c1", true, pbxAddr, phoneAddr, rtpPacket(9, 99, 0, 0xff)) // after the stop
	got, err := m.Get(info.ID)
	if err != nil || got.Running || got.Reason != "stopped" || got.Packets != 21 || got.By != "ann" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	f, err := m.Open(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := pcap.NewReader(f)
	var n int
	for {
		if _, err := r.Next(); err != nil {
			break
		}
		n++
	}
	if n != 21 {
		t.Errorf("the file has %d packets", n)
	}
	f.Seek(0, 0)
	var out bytes.Buffer
	if err := Audio(&out, f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	chans, rate, err := wav.DecodeChannels(&out)
	if err != nil || rate != 8000 || len(chans) != 2 || len(chans[0]) != 1600 {
		t.Fatalf("wav: %d channels, %d Hz, %v", len(chans), rate, err)
	}
	if chans[0][100] < 7000 || chans[1][100] != g711.DecodeULaw(0xff) {
		t.Errorf("samples %d %d", chans[0][100], chans[1][100])
	}
	if err := m.Delete(info.ID); err != nil || len(m.List()) != 0 {
		t.Errorf("delete: %v, %d left", err, len(m.List()))
	}
}

// TestLimits checks the size limit, the time limit and Close.
func TestLimits(t *testing.T) {
	m, _ := New(t.TempDir(), nil)
	a, _ := m.Start(Filter{Addr: phoneAddr.Addr()}, time.Minute, 1000, "")
	b, _ := m.Start(Filter{}, 20*time.Millisecond, 0, "")
	c, _ := m.Start(Filter{CallID: "x"}, time.Minute, 0, "")
	for i := range 10 {
		m.RTP("c1", true, pbxAddr, phoneAddr, rtpPacket(1, uint16(i), 0, 0xff))
	}
	time.Sleep(100 * time.Millisecond)
	m.Close()
	reasons := map[string]string{}
	for _, i := range m.List() {
		reasons[i.ID] = i.Reason
	}
	if reasons[a.ID] != "size" || reasons[b.ID] != "time" || reasons[c.ID] != "shutdown" {
		t.Errorf("reasons = %v", reasons)
	}
	if _, err := m.Start(Filter{}, 48*time.Hour, 0, ""); err == nil {
		t.Error("a capture of 48 hours started")
	}
	// A file with no info, as after a crash.
	os.WriteFile(filepath.Join(m.dir, "lost.pcap"), make([]byte, 24), 0o640)
	m2, _ := New(m.dir, nil)
	if i, err := m2.Get("lost"); err != nil || i.Reason != "interrupted" || i.Bytes != 24 {
		t.Errorf("lost = %+v, %v", i, err)
	}
}

// BenchmarkRTPIdle measures the tap of a packet with no capture.
func BenchmarkRTPIdle(b *testing.B) {
	m, _ := New(b.TempDir(), nil)
	pkt := rtpPacket(1, 1, 0, 0xff)
	for b.Loop() {
		m.RTP("c1", true, pbxAddr, phoneAddr, pkt)
	}
}

// BenchmarkRTP measures the write of a packet to a running capture.
func BenchmarkRTP(b *testing.B) {
	m, _ := New(b.TempDir(), nil)
	m.Start(Filter{Addr: phoneAddr.Addr()}, time.Hour, MaxBytes, "")
	defer m.Close()
	pkt := rtpPacket(1, 1, 0, 0xff)
	for b.Loop() {
		m.RTP("c1", true, pbxAddr, phoneAddr, pkt)
	}
}
