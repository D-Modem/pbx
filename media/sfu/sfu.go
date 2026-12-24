// Package sfu is a selective forwarding unit for the video of a
// conference room. Each member sends the video of its camera, and can
// also send a shared screen. The room sends to each member a main
// stream: the screen that a member shares, else the person who speaks
// (the focus). A member that can receive more streams, as the meeting
// page of a browser can, also gets the cameras of the other members in
// its tiles, in the order that they joined.
//
// The room does not decode video: it copies the RTP packets and changes
// their headers, so that each stream of a member is one continuous
// stream with one SSRC, whatever the source. It passes the feedback of
// a receiver (PLI, FIR and NACK) to the source of the stream that the
// feedback is about, and asks a source for a key frame (PLI) when it
// goes to a new stream. It drops the other RTCP packets.
package sfu

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
)

// tsGap is the timestamp step between the last packet of one source and
// the first packet of the next source: one frame at 30 frames a second
// with the 90 kHz video clock.
const tsGap = 3000

// screenIdle is the time without a packet of the shared screen after
// which Update ends the screen share. A browser sends no packets after
// the screen share stops.
const screenIdle = 5 * time.Second

// source is a video stream that comes into the room: the camera or the
// shared screen of a member.
type source struct {
	id     int  // the member; 0 for none
	screen bool // the shared screen, else the camera
}

// route is one stream that gets the packets of a source: stream out of
// member m.
type route struct {
	m   *Member
	out int
}

// Room is the video of one conference room. The zero Room is not
// usable; call NewRoom.
type Room struct {
	mu      sync.Mutex
	members map[int]*Member
	order   []int  // the members in the order that they joined
	focus   int    // the member that the others see; 0 for none
	prev    int    // the focus before focus; the focus member sees it
	screen  int    // the member whose shared screen the others see; 0 for none
	ssrc    uint32 // the SSRC of the room in the PLI that it sends

	// routes gives the streams that get each source. layoutLocked
	// makes it again after each change.
	routes map[source][]route
}

// NewRoom makes an empty room.
func NewRoom() *Room {
	return &Room{members: make(map[int]*Member), routes: make(map[source][]route), ssrc: randomSSRC()}
}

// Streams are the video streams of a member, as its SDP gives them.
// The zero Streams is one main stream, with no tiles and no screen.
type Streams struct {
	// Out are the SSRCs of the streams that the member gets: the main
	// stream, then the tiles. Empty is one main stream with a random
	// SSRC.
	Out []uint32
	// Screen is the SSRC of the shared screen that the member sends,
	// or 0 if it cannot share a screen.
	Screen uint32
}

// Member is one member of the room, with its video streams.
type Member struct {
	room   *Room
	id     int
	ep     media.PacketEndpoint
	pt     uint8  // the payload type of the video codec of the room for this member
	screen uint32 // the SSRC of its shared screen; 0 for none

	to         []route      // the receivers of one packet; used by Run only
	lastScreen atomic.Int64 // the time of the last packet of its screen, in Unix nanoseconds

	view []source // the source of each stream in out; r.mu guards it

	mu  sync.Mutex
	in  uint32      // the SSRC of its camera; 0 until its first packet
	out []outStream // the main stream, then the tiles
}

// outStream is the state of one stream to a member: the header that
// the room writes, and the offsets of the current source.
type outStream struct {
	ssrc      uint32 // fixed for the stream
	sent      source // the source of the last packet; zero for none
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
//   - st: the streams of the member.
func (r *Room) Join(id int, ep media.PacketEndpoint, pt uint8, st Streams) *Member {
	m := &Member{room: r, id: id, ep: ep, pt: pt, screen: st.Screen}
	ssrcs := st.Out
	if len(ssrcs) == 0 {
		ssrcs = []uint32{randomSSRC()}
	}
	for _, s := range ssrcs {
		m.out = append(m.out, outStream{ssrc: s})
	}
	r.mu.Lock()
	r.members[id] = m
	r.order = append(r.order, id)
	switch {
	case r.focus == 0:
		r.focus = id
	case r.prev == 0:
		r.prev = id // the focus sees the second member
	}
	r.relayout()
	return m
}

// Leave removes a member. If it was the focus, the focus goes back to
// the member before it. If it shared its screen, the screen share ends.
func (r *Room) Leave(m *Member) {
	r.mu.Lock()
	delete(r.members, m.id)
	r.order = slices.DeleteFunc(r.order, func(id int) bool { return id == m.id })
	switch m.id {
	case r.focus:
		r.focus, r.prev = r.prev, r.otherLocked(r.prev)
	case r.prev:
		r.prev = r.otherLocked(r.focus)
	}
	if r.screen == m.id {
		r.screen = 0
	}
	r.relayout()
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

// SetFocus makes a member the focus: all other members see its camera
// in their main stream, unless a member shares its screen. The focus
// member keeps seeing the focus before it. A source that goes to a new
// stream gets a PLI, so that it sends a key frame at once.
//
//   - id: the member; an unknown member does nothing.
func (r *Room) SetFocus(id int) {
	r.mu.Lock()
	if _, ok := r.members[id]; !ok || r.focus == id {
		r.mu.Unlock()
		return
	}
	r.prev, r.focus = r.focus, id
	r.relayout()
}

// Focus returns the member that the others see; 0 for none.
func (r *Room) Focus() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.focus
}

// Screen returns the member whose shared screen the others see; 0 for
// none.
func (r *Room) Screen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.screen
}

// Update ends the screen share when its member sent no screen packet
// for screenIdle. Call it about every second.
//
//   - now: the current time.
func (r *Room) Update(now time.Time) {
	r.mu.Lock()
	m := r.members[r.screen]
	if m == nil || now.UnixNano()-m.lastScreen.Load() < int64(screenIdle) {
		r.mu.Unlock()
		return
	}
	r.screen = 0
	r.relayout()
}

// relayout makes the routes again, unlocks r.mu, and asks each source
// that goes to a new stream for a key frame. r.mu is held.
func (r *Room) relayout() {
	fresh := r.layoutLocked()
	r.mu.Unlock()
	for _, k := range fresh {
		r.askKeyFrame(k)
	}
}

// layoutLocked gives each stream of each member its source, makes the
// routes, and returns the sources that go to a new stream. r.mu is
// held.
func (r *Room) layoutLocked() []source {
	routes := make(map[source][]route, 2*len(r.members))
	var fresh []source
	for _, id := range r.order {
		m := r.members[id]
		view := r.viewsLocked(id, len(m.out))
		for i, k := range view {
			if k.id == 0 {
				continue
			}
			routes[k] = append(routes[k], route{m: m, out: i})
			if (i >= len(m.view) || m.view[i] != k) && !slices.Contains(fresh, k) {
				fresh = append(fresh, k)
			}
		}
		m.view = view
	}
	r.routes = routes
	return fresh
}

// viewsLocked returns the sources of the streams of a member: the main
// stream first, then the tiles. The main stream is the shared screen of
// another member, else the focus (the focus member sees the member
// before it). The tiles are the cameras of the other members, in the
// order that they joined, without the camera of the main stream. A
// stream with no source has the zero source. r.mu is held.
//
//   - id: the member.
//   - n: the number of streams of the member.
func (r *Room) viewsLocked(id, n int) []source {
	view := make([]source, n)
	main := source{id: r.focus}
	if r.focus == id {
		main.id = r.prev
	}
	if r.screen != 0 && r.screen != id {
		main = source{id: r.screen, screen: true}
	}
	view[0] = main
	k := 1
	for _, o := range r.order {
		if k >= n {
			break
		}
		if o == id || (!main.screen && o == main.id) {
			continue
		}
		view[k] = source{id: o}
		k++
	}
	return view
}

// Run reads the packets of the member until ctx ends or the endpoint
// fails: RTP goes to the streams that show this member, RTCP feedback
// goes to the source of the stream that it is about.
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

// forward sends an RTP packet of src to each stream that shows its
// source, with the header of that stream. The first packet of a shared
// screen starts the screen share, if no other member shares a screen.
//
//   - out: a work buffer of media.MaxDatagram bytes.
func (r *Room) forward(ctx context.Context, src *Member, pkt, out []byte) {
	ssrc := binary.BigEndian.Uint32(pkt[8:])
	k := source{id: src.id, screen: src.screen != 0 && ssrc == src.screen}
	if k.screen {
		src.lastScreen.Store(time.Now().UnixNano())
	} else {
		src.mu.Lock()
		src.in = ssrc
		src.mu.Unlock()
	}
	r.mu.Lock()
	if k.screen && r.screen == 0 {
		r.screen = src.id
		r.relayout() // unlocks r.mu
		r.mu.Lock()
	}
	to := append(src.to[:0], r.routes[k]...)
	r.mu.Unlock()
	src.to = to
	for _, rt := range to {
		p := out[:len(pkt)]
		copy(p, pkt)
		rt.m.rewrite(rt.out, k, p)
		_ = rt.m.ep.WriteDatagram(ctx, p) // a slow member loses the packet
	}
}

// rewrite changes the header of a packet from a source for stream i of
// m: its payload type, SSRC, sequence number and timestamp. A new
// source starts after the last packet of the old source.
func (m *Member) rewrite(i int, src source, p []byte) {
	seq := binary.BigEndian.Uint16(p[2:])
	ts := binary.BigEndian.Uint32(p[4:])
	m.mu.Lock()
	o := &m.out[i]
	if o.sent != src {
		o.sent = src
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
// packet from a receiver to the source of the stream that each packet
// is about. It drops the other packets, for example the receiver
// reports. Packets for the same source go in one datagram.
//
//   - out: a work buffer of media.MaxDatagram bytes.
func (r *Room) feedback(ctx context.Context, rcv *Member, pkt, out []byte) {
	var dst *Member // the member that gets out[:n]
	n := 0
	flush := func() {
		if n > 0 {
			_ = dst.ep.WriteDatagram(ctx, out[:n])
		}
		n = 0
	}
	for len(pkt) >= 4 {
		size := (int(binary.BigEndian.Uint16(pkt[2:])) + 1) * 4
		if size > len(pkt) {
			break // a bad packet
		}
		p, fmtc := pkt[:size], pkt[0]&0x1f
		pkt = pkt[size:]
		fir := p[1] == rtcpPSFB && fmtc == fmtFIR
		keep := (p[1] == rtcpPSFB && (fmtc == fmtPLI || fir) || p[1] == rtcpRTPFB && fmtc == fmtNACK) && size >= 12
		if !keep || size > len(out) {
			continue
		}
		// The stream that the packet is about: the media SSRC, or the
		// SSRC in the first FCI entry of a FIR.
		about := binary.BigEndian.Uint32(p[8:])
		if fir && size >= 20 {
			about = binary.BigEndian.Uint32(p[12:])
		}
		src, ssrc, seqOffset := r.sourceOf(rcv, about)
		if src == nil {
			continue
		}
		if src != dst || n+size > len(out) {
			flush()
			dst = src
		}
		q := out[n : n+size]
		copy(q, p)
		binary.BigEndian.PutUint32(q[8:], ssrc)
		switch {
		case fir:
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
	flush()
}

// sourceOf returns the source member of a stream of a receiver, the
// SSRC that the source sends on it, and the sequence offset of the
// stream. The stream is the one with the SSRC about, else the main
// stream. The member is nil if the stream has no source yet.
func (r *Room) sourceOf(rcv *Member, about uint32) (*Member, uint32, uint16) {
	rcv.mu.Lock()
	i := 0
	for j, o := range rcv.out {
		if o.ssrc == about {
			i = j
			break
		}
	}
	k, seqOffset := rcv.out[i].sent, rcv.out[i].seqOffset
	rcv.mu.Unlock()
	src, ssrc := r.ssrcOf(k)
	return src, ssrc, seqOffset
}

// ssrcOf returns the member of a source and the SSRC that it sends for
// it. The member is nil if the source is unknown or sent nothing yet.
func (r *Room) ssrcOf(k source) (*Member, uint32) {
	r.mu.Lock()
	m := r.members[k.id]
	r.mu.Unlock()
	if m == nil {
		return nil, 0
	}
	if k.screen {
		return m, m.screen
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.in == 0 {
		return nil, 0
	}
	return m, m.in
}

// askKeyFrame sends a PLI from the room to the member of a source, for
// the stream of the source.
func (r *Room) askKeyFrame(k source) {
	m, ssrc := r.ssrcOf(k)
	if m == nil {
		return // no packet yet: its first packets start with a key frame
	}
	var p [12]byte
	p[0] = 0x80 | fmtPLI
	p[1] = rtcpPSFB
	binary.BigEndian.PutUint16(p[2:], 2) // the length in words, minus one
	binary.BigEndian.PutUint32(p[4:], r.ssrc)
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
