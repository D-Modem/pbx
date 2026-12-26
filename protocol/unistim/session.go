package unistim

import (
	"errors"
	"sync"
	"time"
)

// The retransmission rules.
const (
	// ResendTime is the time before the server sends its requests
	// again.
	ResendTime = 2 * time.Second
	// MaxResends is the number of times that the server sends its
	// requests again before it stops the session.
	MaxResends = 8
	// MaxQueue is the number of requests that wait for their
	// acknowledgement.
	MaxQueue = 150
)

// ErrLost tells that the phone did not acknowledge the requests after
// MaxResends.
var ErrLost = errors.New("unistim: the phone does not answer")

// ErrQueue tells that too many requests wait for their acknowledgement.
var ErrQueue = errors.New("unistim: the send queue is full")

// Session is the reliable transport of the packets of one phone: the
// sequence numbers, the acknowledgements and the retransmission. It is
// safe for use by more than one goroutine.
type Session struct {
	write func([]byte) error // sends one packet to the phone

	mu      sync.Mutex
	out     uint16   // the sequence number of the last request to the phone
	acked   uint16   // the last sequence number that the phone acknowledged
	queue   [][]byte // the requests that wait for their acknowledgement, in order
	in      uint16   // the next sequence number of a request from the phone
	resends int      // the retransmissions since the last acknowledgement
	sent    time.Time
}

// NewSession makes the session of a phone after its discovery packet.
//
//   - write: sends one packet to the phone.
func NewSession(write func([]byte) error) *Session { return &Session{write: write} }

// Reset sets the sequence numbers to 0 and drops the queue, after a
// new discovery packet.
func (s *Session) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out, s.acked, s.in, s.queue, s.resends = 0, 0, 0, nil, 0
}

// Send sends requests to the phone, one packet for each.
//
//   - reqs: the data of the requests.
func (s *Session) Send(reqs ...[]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range reqs {
		if len(s.queue) >= MaxQueue {
			return ErrQueue
		}
		s.out++
		p := Header{Seq: s.out, Type: Request, Dir: ToPhone}.Append(make([]byte, 0, HeaderSize+len(d)))
		p = append(p, d...)
		if len(s.queue) == 0 {
			s.sent = time.Now()
		}
		s.queue = append(s.queue, p)
		if err := s.write(p); err != nil {
			return err
		}
	}
	return nil
}

// Receive handles a packet from the phone. It returns the data of a
// request that comes in order; false for an acknowledgement, a request
// that came before, or a lost request. It acknowledges each request.
//
//   - p: the packet.
func (s *Session) Receive(p []byte) ([]byte, bool) {
	h, err := ParseHeader(p)
	if err != nil || h.Dir != FromPhone {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch h.Type {
	case Ack:
		s.ack(h.Seq)
	case Resend:
		s.resend()
	case Request:
		switch d := int16(h.Seq - s.in); {
		case d == 0:
			s.in++
			s.write(Header{Seq: h.Seq, Type: Ack, Dir: ToPhone}.Append(nil))
			return p[HeaderSize:], true
		case d < 0:
			// The phone sent the request again: it lost the
			// acknowledgement.
			s.write(Header{Seq: h.Seq, Type: Ack, Dir: ToPhone}.Append(nil))
		}
	}
	return nil, false
}

// ack removes the acknowledged requests from the queue.
//
//   - seq: the sequence number that the phone acknowledged; it
//     acknowledges the requests before it too.
func (s *Session) ack(seq uint16) {
	n := int16(seq - s.acked)
	if n <= 0 || int16(s.out-seq) < 0 {
		return
	}
	s.queue = s.queue[n:]
	s.acked = seq
	s.resends = 0
	s.sent = time.Now()
}

// resend sends the queue again.
func (s *Session) resend() {
	for _, p := range s.queue {
		s.write(p)
	}
	s.sent = time.Now()
}

// Tick sends the queue again when the phone did not acknowledge it in
// ResendTime. It returns ErrLost after MaxResends.
//
//   - now: the time.
func (s *Session) Tick(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 || now.Sub(s.sent) < ResendTime {
		return nil
	}
	if s.resends++; s.resends >= MaxResends {
		return ErrLost
	}
	s.resend()
	return nil
}

// Pending returns the number of requests that wait for their
// acknowledgement.
func (s *Session) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}
