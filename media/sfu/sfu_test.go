package sfu

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// peer is a fake video endpoint: the test writes the packets that the
// peer sends into in, and reads the packets that the room sends from
// out.
type peer struct {
	in  chan []byte
	out chan []byte
}

func newPeer() *peer { return &peer{in: make(chan []byte, 64), out: make(chan []byte, 64)} }

func (p *peer) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	select {
	case b := <-p.in:
		return copy(buf, b), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (p *peer) WriteDatagram(_ context.Context, pkt []byte) error {
	p.out <- append([]byte(nil), pkt...)
	return nil
}

// next returns the next packet that the room sent to the peer.
func (p *peer) next(t *testing.T) []byte {
	t.Helper()
	select {
	case b := <-p.out:
		return b
	case <-time.After(2 * time.Second):
		t.Fatal("no packet")
	}
	return nil
}

// none checks that the room sent nothing to the peer.
func (p *peer) none(t *testing.T) {
	t.Helper()
	select {
	case b := <-p.out:
		t.Fatalf("unexpected packet % x", b[:12])
	case <-time.After(50 * time.Millisecond):
	}
}

// rtpPacket makes a video RTP packet.
func rtpPacket(pt uint8, seq uint16, ts, ssrc uint32, marker bool) []byte {
	p := make([]byte, 20)
	p[0] = 0x80
	p[1] = pt
	if marker {
		p[1] |= 0x80
	}
	binary.BigEndian.PutUint16(p[2:], seq)
	binary.BigEndian.PutUint32(p[4:], ts)
	binary.BigEndian.PutUint32(p[8:], ssrc)
	return p
}

// header returns the payload type, sequence number, timestamp and SSRC
// of an RTP packet.
func header(p []byte) (uint8, uint16, uint32, uint32) {
	return p[1] & 0x7f, binary.BigEndian.Uint16(p[2:]), binary.BigEndian.Uint32(p[4:]), binary.BigEndian.Uint32(p[8:])
}

// threePeers starts a room with members 1, 2 and 3. Their payload
// types for the codec of the room are 96, 97 and 98.
func threePeers(t *testing.T) (*Room, [4]*peer) {
	t.Helper()
	r := NewRoom()
	var peers [4]*peer
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for id := 1; id <= 3; id++ {
		peers[id] = newPeer()
		m := r.Join(id, peers[id], uint8(95+id))
		go m.Run(ctx)
	}
	return r, peers
}

// TestForward checks the forwarding with three peers: the focus goes to
// the others with their payload type and one SSRC for each receiver,
// the focus sees the member before it, and a change of focus keeps the
// sequence numbers of each receiver in order.
func TestForward(t *testing.T) {
	r, p := threePeers(t)
	if r.Focus() != 1 {
		t.Fatalf("focus %d, want the first member", r.Focus())
	}
	p[1].in <- rtpPacket(100, 500, 9000, 0xaaaa, true)
	got2, got3 := p[2].next(t), p[3].next(t)
	pt2, _, _, ssrc2 := header(got2)
	pt3, _, _, ssrc3 := header(got3)
	if pt2 != 97 || pt3 != 98 || got2[1]&0x80 == 0 {
		t.Errorf("payload types %d %d, want 97 98 with the marker", pt2, pt3)
	}
	if ssrc2 == 0xaaaa || ssrc2 == ssrc3 {
		t.Errorf("SSRC not rewritten: %x %x", ssrc2, ssrc3)
	}
	p[1].none(t) // a member does not get its own video

	// The focus (1) sees member 2, the member after it.
	p[2].in <- rtpPacket(100, 7, 100, 0xbbbb, false)
	if _, _, _, s := header(p[1].next(t)); s == 0xbbbb {
		t.Error("the focus got the SSRC of the source")
	}
	p[3].none(t)

	// Member 2 speaks: members 1 and 3 see 2, member 2 sees 1.
	r.SetFocus(2)
	p[2].in <- rtpPacket(100, 8, 3100, 0xbbbb, false)
	_, seq3, ts3, s3 := header(p[3].next(t))
	if seq3 != 501 || s3 != ssrc3 || ts3 != 9000+tsGap {
		t.Errorf("member 3 after the change: seq %d ts %d ssrc %x, want 501 %d %x", seq3, ts3, s3, 9000+tsGap, ssrc3)
	}
	// The stream of member 1 was already from member 2: no new offset.
	if _, seq1, _, _ := header(p[1].next(t)); seq1 != 8 {
		t.Errorf("member 1: seq %d, want 8", seq1)
	}
}

// TestFeedback checks the RTCP of the room: a PLI to a new focus, a
// PLI and a NACK of a receiver go to its source with the SSRC and the
// sequence numbers of the source, and a receiver report is dropped.
func TestFeedback(t *testing.T) {
	r, p := threePeers(t)
	p[1].in <- rtpPacket(100, 500, 9000, 0xaaaa, true)
	p[2].next(t)
	p[3].next(t)
	p[2].in <- rtpPacket(100, 40, 100, 0xbbbb, false) // 2 is known; 1 sees it
	p[1].next(t)

	r.SetFocus(2)
	pli := p[2].next(t)
	if pli[1] != rtcpPSFB || pli[0]&0x1f != fmtPLI || binary.BigEndian.Uint32(pli[8:]) != 0xbbbb {
		t.Fatalf("no PLI to the new focus: % x", pli)
	}
	p[2].in <- rtpPacket(100, 41, 3100, 0xbbbb, false)
	_, seq3, _, _ := header(p[3].next(t)) // 501
	p[1].next(t)

	// Member 3 lost its packet 501 and asks for a key frame. Its
	// receiver report is dropped.
	rr := make([]byte, 8)
	rr[0], rr[1] = 0x80, 201
	binary.BigEndian.PutUint16(rr[2:], 1)
	nack := make([]byte, 16)
	nack[0], nack[1] = 0x80|fmtNACK, rtcpRTPFB
	binary.BigEndian.PutUint16(nack[2:], 3)
	binary.BigEndian.PutUint32(nack[8:], 0x1234) // the SSRC of the stream of 3
	binary.BigEndian.PutUint16(nack[12:], seq3)
	pli3 := make([]byte, 12)
	pli3[0], pli3[1] = 0x80|fmtPLI, rtcpPSFB
	binary.BigEndian.PutUint16(pli3[2:], 2)
	p[3].in <- append(append(rr, nack...), pli3...)
	fb := p[2].next(t)
	if len(fb) != 28 {
		t.Fatalf("feedback of %d bytes, want the NACK and the PLI: % x", len(fb), fb)
	}
	if ssrc, pid := binary.BigEndian.Uint32(fb[8:]), binary.BigEndian.Uint16(fb[12:]); ssrc != 0xbbbb || pid != 41 {
		t.Errorf("NACK: ssrc %x pid %d, want bbbb 41", ssrc, pid)
	}
	if binary.BigEndian.Uint32(fb[16+8:]) != 0xbbbb {
		t.Error("PLI: not the SSRC of the source")
	}
	p[1].none(t)
}

// TestLeave checks that the focus goes back to the member before it,
// and that the new focus sees a member.
func TestLeave(t *testing.T) {
	r := NewRoom()
	a, b, c := r.Join(1, newPeer(), 96), r.Join(2, newPeer(), 96), r.Join(3, newPeer(), 96)
	r.SetFocus(3)
	r.Leave(c)
	if r.Focus() != 1 {
		t.Fatalf("focus %d, want 1", r.Focus())
	}
	r.mu.Lock()
	view := r.viewLocked(1)
	r.mu.Unlock()
	if view != 2 {
		t.Errorf("the focus sees %d, want 2", view)
	}
	r.Leave(a)
	r.Leave(b)
	if r.Focus() != 0 {
		t.Errorf("empty room: focus %d", r.Focus())
	}
}

// sink is an endpoint that drops all packets, for the benchmark.
type sink struct{}

func (sink) ReadDatagram(ctx context.Context, _ []byte) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}
func (sink) WriteDatagram(context.Context, []byte) error { return nil }

// BenchmarkForward measures one video packet of 1200 bytes from the
// focus to the 11 other members of a room of 12. Packets a second for
// one core = 1e9 / ns/op × 11.
func BenchmarkForward(b *testing.B) {
	r := NewRoom()
	src := r.Join(1, sink{}, 96)
	for id := 2; id <= 12; id++ {
		r.Join(id, sink{}, 96)
	}
	pkt := make([]byte, 1200)
	copy(pkt, rtpPacket(96, 1, 1, 0xaaaa, false))
	out := make([]byte, media.MaxDatagram)
	ctx := context.Background()
	b.ReportAllocs()
	b.SetBytes(int64(len(pkt) * 11))
	for b.Loop() {
		r.forward(ctx, src, pkt, out)
	}
}
