// Package sfu is a selective forwarding unit for the video of a
// conference room. Each member sends one video stream. The room sends
// to each member the video of one other member, the focus, usually the
// person who speaks. The room does not decode video: it copies the RTP
// packets and changes their headers, so that each member gets one
// continuous stream with one SSRC, whatever the source.
//
// The room passes the feedback of a receiver (PLI, FIR and NACK) to the
// source of its stream, and asks a new source for a key frame (PLI)
// when the focus changes. It drops the other RTCP packets.
package sfu

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync"

	"github.com/D-Modem/pbx/media"
)

// tsGap is the timestamp step between the last packet of one source and
// the first packet of the next source: one frame at 30 frames a second
// with the 90 kHz video clock.
const tsGap = 3000

// Room is the video of one conference room. The zero Room is not
// usable; call NewRoom.
type Room struct {
	mu      sync.Mutex
	members map[int]*Member
	focus   int    // the member that the others see; 0 for none
	prev    int    // the focus before focus; the focus member sees it
	ssrc    uint32 // the SSRC of the room in the PLI that it sends
}

// NewRoom makes an empty room.
func NewRoom() *Room {
	return &Room{members: make(map[int]*Member), ssrc: randomSSRC()}
}

// Member is one video stream of the room.
type Member struct {
	room *Room
	id   int
	ep   media.PacketEndpoint
	pt   uint8 // the payload type of the video codec of the room for this member

	to []*Member // the receivers of one packet; used by Run only

	mu   sync.Mutex
	in   uint32 // the SSRC that the member sends; 0 until its first packet
	out  outStream
	sent int // the member whose video went last to this member; 0 for none
}

// outStream is the state of the stream to one member: the header that
// the room writes, and the offsets of the current source.
type outStream struct {
	ssrc      uint32 // fixed for the member
	started   bool
	seq       uint16 // the last sequence number sent
	ts        uint32 // the last timestamp sent
	seqOffset uint16 // added to the sequence numbers of the current source
	tsOffset  uint32 // added to the timestamps of the current source
}

// Join adds a member to the room. Run then forwards its packets.
//
//   - id: the member, not 0, unique in the room.
//   - ep: the video packets of the member, RTP and RTCP on one socket.
//   - pt: the payload type of the video codec of the room for the
//     member.
func (r *Room) Join(id int, ep media.PacketEndpoint, pt uint8) *Member {
	m := &Member{room: r, id: id, ep: ep, pt: pt, out: outStream{ssrc: randomSSRC()}}
	r.mu.Lock()
	r.members[id] = m
	switch {
	case r.focus == 0:
		r.focus = id
	case r.prev == 0:
		r.prev = id // the focus sees the second member
	}
	r.mu.Unlock()
	return m
}

// Leave removes a member. If it was the focus, the focus goes back to
// the member before it.
func (r *Room) Leave(m *Member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.members, m.id)
	switch m.id {
	case r.focus:
		r.focus, r.prev = r.prev, r.otherLocked(r.prev)
	case r.prev:
		r.prev = r.otherLocked(r.focus)
	}
}

// otherLocked returns the member with the lowest id, other than skip;
// 0 if there is none. r.mu is held.
func (r *Room) otherLocked(skip int) int {
	best := 0
	for id := range r.members {
		if id != skip && (best == 0 || id < best) {
			best = id
		}
	}
	return best
}

// SetFocus makes a member the focus: all other members see its video.
// The focus member keeps seeing the focus before it. The new focus gets
// a PLI, so that it sends a key frame at once.
//
//   - id: the member; an unknown member does nothing.
func (r *Room) SetFocus(id int) {
	r.mu.Lock()
	m, ok := r.members[id]
	if !ok || r.focus == id {
		r.mu.Unlock()
		return
	}
	r.prev, r.focus = r.focus, id
	r.mu.Unlock()
	m.askKeyFrame()
}

// Focus returns the member that the others see; 0 for none.
func (r *Room) Focus() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.focus
}

// viewLocked returns the member whose video a member sees. r.mu is
// held.
func (r *Room) viewLocked(id int) int {
	if r.focus != id {
		return r.focus
	}
	return r.prev
}

// Run reads the packets of the member until ctx ends or the endpoint
// fails: RTP goes to the members that see this member, RTCP feedback
// goes to the source of the stream of this member.
func (m *Member) Run(ctx context.Context) error {
	buf := make([]byte, media.MaxDatagram)
	out := make([]byte, media.MaxDatagram)
	for {
		n, err := m.ep.ReadDatagram(ctx, buf)
		if err != nil {
			return err
		}
		pkt := buf[:n]
		switch {
		case isRTCP(pkt):
			m.room.feedback(ctx, m, pkt, out)
		case len(pkt) >= rtpHeader && pkt[0]>>6 == 2:
			m.room.forward(ctx, m, pkt, out)
		}
	}
}

// rtpHeader is the size of the fixed RTP header.
const rtpHeader = 12

// isRTCP tells if a packet on a muxed socket is RTCP (RFC 5761): its
// packet type is 192 to 223.
func isRTCP(pkt []byte) bool {
	return len(pkt) >= 8 && pkt[0]>>6 == 2 && pkt[1] >= 192 && pkt[1] <= 223
}

// forward sends an RTP packet of src to each member that sees src,
// with the header of the stream of that member.
//
//   - out: a work buffer of media.MaxDatagram bytes.
func (r *Room) forward(ctx context.Context, src *Member, pkt, out []byte) {
	src.mu.Lock()
	src.in = binary.BigEndian.Uint32(pkt[8:])
	src.mu.Unlock()
	r.mu.Lock()
	to := src.to[:0]
	for id, m := range r.members {
		if id != src.id && r.viewLocked(id) == src.id {
			to = append(to, m)
		}
	}
	r.mu.Unlock()
	src.to = to
	for _, m := range to {
		p := out[:len(pkt)]
		copy(p, pkt)
		m.rewrite(src.id, p)
		_ = m.ep.WriteDatagram(ctx, p) // a slow member loses the packet
	}
}

// rewrite changes the header of a packet from src for the stream of m:
// its payload type, SSRC, sequence number and timestamp. A new source
// starts after the last packet of the old source.
func (m *Member) rewrite(src int, p []byte) {
	seq := binary.BigEndian.Uint16(p[2:])
	ts := binary.BigEndian.Uint32(p[4:])
	m.mu.Lock()
	o := &m.out
	if m.sent != src {
		m.sent = src
		if o.started {
			o.seqOffset = o.seq + 1 - seq
			o.tsOffset = o.ts + tsGap - ts
		} else {
			o.seqOffset, o.tsOffset = 0, 0
		}
	}
	nseq, nts := seq+o.seqOffset, ts+o.tsOffset
	if !o.started || int16(nseq-o.seq) > 0 {
		o.seq, o.ts, o.started = nseq, nts, true // a late packet does not move the stream back
	}
	ssrc := o.ssrc
	m.mu.Unlock()
	p[1] = p[1]&0x80 | m.pt&0x7f
	binary.BigEndian.PutUint16(p[2:], nseq)
	binary.BigEndian.PutUint32(p[4:], nts)
	binary.BigEndian.PutUint32(p[8:], ssrc)
}

// The RTCP feedback packets (RFC 4585, RFC 5104).
const (
	rtcpRTPFB = 205 // transport layer feedback
	rtcpPSFB  = 206 // payload-specific feedback
	fmtNACK   = 1   // RTPFB: generic NACK
	fmtPLI    = 1   // PSFB: picture loss indication
	fmtFIR    = 4   // PSFB: full intra request
)

// feedback passes the PLI, FIR and NACK packets of a compound RTCP
// packet from a receiver to the source of its stream. It drops the
// other packets, for example the receiver reports.
//
//   - out: a work buffer of media.MaxDatagram bytes.
func (r *Room) feedback(ctx context.Context, rcv *Member, pkt, out []byte) {
	rcv.mu.Lock()
	srcID, seqOffset := rcv.sent, rcv.out.seqOffset
	rcv.mu.Unlock()
	r.mu.Lock()
	src := r.members[srcID]
	r.mu.Unlock()
	if src == nil {
		return
	}
	src.mu.Lock()
	ssrc := src.in
	src.mu.Unlock()
	n := 0
	for len(pkt) >= 4 {
		size := (int(binary.BigEndian.Uint16(pkt[2:])) + 1) * 4
		if size > len(pkt) {
			return // a bad packet
		}
		p, fmtc := pkt[:size], pkt[0]&0x1f
		pkt = pkt[size:]
		keep := (p[1] == rtcpPSFB && (fmtc == fmtPLI || fmtc == fmtFIR) || p[1] == rtcpRTPFB && fmtc == fmtNACK) && size >= 12
		if !keep || n+size > len(out) {
			continue
		}
		q := out[n : n+size]
		copy(q, p)
		binary.BigEndian.PutUint32(q[8:], ssrc)
		switch {
		case p[1] == rtcpPSFB && fmtc == fmtFIR:
			// The FCI of a FIR names the SSRC of the source too.
			for i := 12; i+8 <= size; i += 8 {
				binary.BigEndian.PutUint32(q[i:], ssrc)
			}
		case p[1] == rtcpRTPFB:
			// The lost packets have the sequence numbers of the stream
			// of the receiver: give them in the numbers of the source.
			for i := 12; i+4 <= size; i += 4 {
				pid := binary.BigEndian.Uint16(q[i:])
				binary.BigEndian.PutUint16(q[i:], pid-seqOffset)
			}
		}
		n += size
	}
	if n > 0 {
		_ = src.ep.WriteDatagram(ctx, out[:n])
	}
}

// askKeyFrame sends a PLI to the member, from the room.
func (m *Member) askKeyFrame() {
	m.mu.Lock()
	ssrc := m.in
	m.mu.Unlock()
	if ssrc == 0 {
		return // no packet yet: its first packets start with a key frame
	}
	var p [12]byte
	p[0] = 0x80 | fmtPLI
	p[1] = rtcpPSFB
	binary.BigEndian.PutUint16(p[2:], 2) // the length in words, minus one
	binary.BigEndian.PutUint32(p[4:], m.room.ssrc)
	binary.BigEndian.PutUint32(p[8:], ssrc)
	_ = m.ep.WriteDatagram(context.Background(), p[:])
}

// randomSSRC returns a random SSRC that is not 0.
func randomSSRC() uint32 {
	var b [4]byte
	for {
		_, _ = rand.Read(b[:])
		if v := binary.BigEndian.Uint32(b[:]); v != 0 {
			return v
		}
	}
}
