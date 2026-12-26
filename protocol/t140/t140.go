// Package t140 sends and receives real-time text (ITU-T T.140) in RTP
// (RFC 4103). The sender collects the typed characters and sends them
// each 300 ms. With redundancy (RFC 2198), each packet also has the
// text of the two packets before it, so that the receiver gets the text
// of a lost packet from the next packet. The receiver shows a lost
// text that it cannot get back as U+FFFD.
package t140

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// The values of RFC 4103.
const (
	// Rate is the clock rate of T.140 RTP: the timestamp is in ms.
	Rate = 1000
	// Interval is the time between two packets while text waits
	// (RFC 4103 section 6).
	Interval = 300 * time.Millisecond
	// Generations is the number of packets whose text a packet repeats
	// (RFC 4103 section 4.2 recommends two).
	Generations = 2
	// maxBlock is the most bytes of new text in one packet. The block
	// length of a redundancy header has 10 bits.
	maxBlock = 1000
	// maxOffset is the largest timestamp offset of a redundancy header
	// (14 bits). Older text goes as an empty block.
	maxOffset = 1<<14 - 1
)

// Config tells the payload types of a text stream, as the SDP gives
// them.
type Config struct {
	PT    uint8 // the payload type of "t140/1000"
	RedPT uint8 // the payload type of "red/1000"; 0 sends no redundancy
	// Interval is the time between two packets; 0 is Interval. Tests
	// set a short time.
	Interval time.Duration
}

// gen is the text of one packet that was sent, for the redundancy of
// the next packets.
type gen struct {
	text []byte
	ts   uint32
}

// Stream is a real-time text endpoint (media.TextEndpoint) on the RTP
// packets of a text stream.
type Stream struct {
	ep  media.PacketEndpoint
	cfg Config

	// The sender. mu guards the fields to closed.
	mu      sync.Mutex
	pending []byte // the text that waits for the next packet
	gens    [Generations]gen
	seq     uint16
	ssrc    uint32
	idle    bool // the last packet had no text and no redundancy: the next one has the marker
	start   time.Time
	closed  bool
	wake    chan struct{}
	done    chan struct{}

	rx receiver
}

// NewStream starts a text stream on a packet endpoint. Close stops it;
// it does not close the endpoint.
//
//   - ep: the RTP socket of the text stream.
//   - cfg: the payload types.
func NewStream(ep media.PacketEndpoint, cfg Config) *Stream {
	if cfg.Interval <= 0 {
		cfg.Interval = Interval
	}
	var b [6]byte
	rand.Read(b[:])
	s := &Stream{ep: ep, cfg: cfg, idle: true, start: time.Now(),
		ssrc: binary.BigEndian.Uint32(b[:]), seq: binary.BigEndian.Uint16(b[4:]),
		wake: make(chan struct{}, 1), done: make(chan struct{})}
	s.rx.cfg = cfg
	go s.send()
	return s
}

// ErrClosed tells that the stream is closed.
var ErrClosed = errors.New("t140: stream closed")

// WriteText queues characters for the next packet.
func (s *Stream) WriteText(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.pending = append(s.pending, text...)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

// ReadText returns the next characters of the far end.
func (s *Stream) ReadText(ctx context.Context) (string, error) {
	buf := make([]byte, media.MaxDatagram)
	for {
		n, err := s.ep.ReadDatagram(ctx, buf)
		if err != nil {
			return "", err
		}
		if t := s.rx.take(buf[:n]); t != "" {
			return t, nil
		}
	}
}

// Close stops the sender. The text that waits is lost.
func (s *Stream) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
}

// send is the sender goroutine. A packet goes when text waits, at most
// one each interval. After the last text, packets go on until the
// redundancy has the text Generations times.
func (s *Stream) send() {
	var last time.Time
	for {
		select {
		case <-s.done:
			return
		case <-s.wake:
		}
		for {
			if wait := s.cfg.Interval - time.Since(last); wait > 0 {
				select {
				case <-s.done:
					return
				case <-time.After(wait):
				}
			}
			pkt := s.next()
			if pkt == nil {
				break
			}
			last = time.Now()
			s.ep.WriteDatagram(context.Background(), pkt) // a lost packet is what the redundancy is for
		}
	}
}

// next makes the next packet, or returns nil when there is nothing to
// send.
func (s *Stream) next() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	primary := s.pending
	if len(primary) > maxBlock {
		primary = primary[:cut(primary, maxBlock)]
	}
	redundant := s.cfg.RedPT != 0 && (len(s.gens[0].text) > 0 || len(s.gens[1].text) > 0)
	if len(primary) == 0 && !redundant {
		s.idle = true
		return nil
	}
	s.pending = s.pending[len(primary):]
	if len(s.pending) == 0 {
		s.pending = nil
	}
	ts := uint32(time.Since(s.start) / time.Millisecond)
	p := rtp.Packet{Marker: s.idle, Seq: s.seq, Timestamp: ts, SSRC: s.ssrc, PayloadType: s.cfg.PT, Payload: primary}
	s.seq++
	s.idle = false
	if s.cfg.RedPT != 0 {
		p.PayloadType, p.Payload = s.cfg.RedPT, s.red(primary, ts)
	}
	pkt := p.Append(make([]byte, 0, rtp.HeaderSize+len(p.Payload)))
	copy(s.gens[:], s.gens[1:])
	s.gens[Generations-1] = gen{text: primary, ts: ts}
	return pkt
}

// red returns the payload of a packet with redundancy (RFC 2198
// section 3): a header for each older generation, the last header, the
// older texts, and the new text.
//
//   - primary: the new text.
//   - ts: the timestamp of the packet.
func (s *Stream) red(primary []byte, ts uint32) []byte {
	b := make([]byte, 0, 4*Generations+1+len(primary)+len(s.gens[0].text)+len(s.gens[1].text))
	var blocks [Generations][]byte
	for i, g := range s.gens {
		off := ts - g.ts
		if len(g.text) == 0 || off > maxOffset {
			off = 0
		} else {
			blocks[i] = g.text
		}
		b = append(b, 0x80|s.cfg.PT)
		b = append(b, byte(off>>6), byte(off<<2)|byte(len(blocks[i])>>8), byte(len(blocks[i])))
	}
	b = append(b, s.cfg.PT)
	for _, blk := range blocks {
		b = append(b, blk...)
	}
	return append(b, primary...)
}

// cut returns the length of the longest start of b, at most n bytes,
// that ends at the end of a character.
func cut(b []byte, n int) int {
	for n > 0 && !utf8.RuneStart(b[n]) {
		n--
	}
	return n
}

// receiver gets the text of the RTP packets of the far end.
type receiver struct {
	cfg     Config
	started bool
	ssrc    uint32
	last    uint16 // the sequence number of the last packet with text
}

// take reads one packet and returns its new text: the text of the
// packet, after the text of lost packets that its redundancy has. It
// returns "" for an old, double or other packet.
func (r *receiver) take(pkt []byte) string {
	var p rtp.Packet
	if len(pkt) < 2 || (pkt[1] >= 192 && pkt[1] <= 223) || p.Parse(pkt) != nil {
		return "" // RTCP or not RTP
	}
	var blocks [][]byte // older generations first, then the new text
	switch {
	case p.PayloadType == r.cfg.PT:
		blocks = [][]byte{p.Payload}
	case r.cfg.RedPT != 0 && p.PayloadType == r.cfg.RedPT:
		var ok bool
		if blocks, ok = r.split(p.Payload); !ok {
			return ""
		}
	default:
		return ""
	}
	var out strings.Builder
	if !r.started || p.SSRC != r.ssrc {
		// The first packet: take all its text.
		r.started, r.ssrc = true, p.SSRC
		for _, b := range blocks {
			out.Write(b)
		}
	} else {
		d := int16(p.Seq - r.last)
		if d <= 0 {
			return "" // a packet that came late, or twice
		}
		lost := int(d) - 1
		older := blocks[:len(blocks)-1]
		if lost > len(older) {
			out.WriteRune(media.TextLost)
			lost = len(older)
		}
		for _, b := range older[len(older)-lost:] {
			out.Write(b)
		}
		out.Write(blocks[len(blocks)-1])
	}
	r.last = p.Seq
	return clean(out.String())
}

// split reads the blocks of a payload with redundancy (RFC 2198). It
// keeps only the blocks of the T.140 payload type. ok is false for a
// payload that is not valid.
func (r *receiver) split(b []byte) (blocks [][]byte, ok bool) {
	type head struct {
		pt  uint8
		len int
	}
	var heads []head
	for {
		if len(b) < 1 {
			return nil, false
		}
		if b[0]&0x80 == 0 { // the last header
			heads = append(heads, head{pt: b[0] & 0x7f, len: -1})
			b = b[1:]
			break
		}
		if len(b) < 4 {
			return nil, false
		}
		heads = append(heads, head{pt: b[0] & 0x7f, len: int(b[2]&0x03)<<8 | int(b[3])})
		b = b[4:]
	}
	for _, h := range heads {
		n := h.len
		if n < 0 {
			n = len(b)
		}
		if n > len(b) {
			return nil, false
		}
		if h.pt == r.cfg.PT {
			blocks = append(blocks, b[:n])
		} else if h.len < 0 {
			blocks = append(blocks, nil) // the new block is not T.140
		}
		b = b[n:]
	}
	return blocks, len(blocks) > 0
}

// clean removes the byte order marks and makes the text valid UTF-8.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\ufeff", "")
	return strings.ToValidUTF8(s, string(media.TextLost))
}
