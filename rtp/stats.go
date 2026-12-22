package rtp

import (
	"math"
	"time"
)

// Stats are the receive statistics of one RTP stream. The zero value is
// not ready; use NewStats.
//
// The sequence and jitter rules follow RFC 3550 appendix A.1, A.3 and
// A.8. Drift is not in RFC 3550: it compares the sender's timestamp
// clock with the receiver's clock. A modem call fails when the two
// clocks differ, because each side then must add or drop samples
// (a "slip").
type Stats struct {
	rate float64 // the timestamp clock rate in Hz

	started   bool
	baseSeq   uint32 // the extended sequence number of the first packet
	maxSeq    uint16 // the highest sequence number seen
	cycles    uint32 // the number of sequence wraps, times 65536
	received  uint64
	reordered uint64
	dupes     uint64
	seen      [4]uint64 // a bitmap of the last 256 sequence numbers, for duplicates

	jitter      float64 // in timestamp units (RFC 3550 A.8)
	lastTransit float64

	firstArrival time.Time
	firstTS      uint32
	tsCycles     int64 // timestamp wraps
	lastTS       uint32
	lastArrival  time.Time
}

// NewStats returns statistics for a stream.
//
//   - rate: the clock rate of the RTP timestamp, 8000 for G.711.
func NewStats(rate int) *Stats { return &Stats{rate: float64(rate)} }

// Update adds one received packet.
//
//   - seq, ts: the sequence number and the timestamp of the packet.
//   - arrival: the time the packet arrived, from a monotonic clock.
func (s *Stats) Update(seq uint16, ts uint32, arrival time.Time) {
	if !s.started {
		s.started = true
		s.baseSeq, s.maxSeq = uint32(seq), seq
		s.firstArrival, s.firstTS = arrival, ts
		s.lastTS, s.lastArrival = ts, arrival
		s.lastTransit = s.transit(ts, arrival)
		s.mark(seq)
		s.received = 1
		return
	}

	// The sequence number (RFC 3550 A.1, simplified: no probation, and
	// a jump of more than 3000 counts as reorder or loss, not a restart).
	inOrder := false
	switch delta := seq - s.maxSeq; {
	case delta == 0 || (delta >= 0x8000 && s.marked(seq)):
		s.dupes++
		return
	case delta < 0x8000:
		if seq < s.maxSeq {
			s.cycles += 1 << 16
		}
		s.maxSeq = seq
		inOrder = true
	default:
		s.reordered++
	}
	s.mark(seq)
	s.received++

	// The timestamp of the newest packet, extended over its wraps, for
	// the drift. A late packet does not change it.
	if inOrder {
		if ts < s.lastTS && s.lastTS-ts > 1<<31 {
			s.tsCycles++
		}
		s.lastTS, s.lastArrival = ts, arrival
	}

	// The interarrival jitter (RFC 3550 A.8).
	t := s.transit(ts, arrival)
	d := math.Abs(t - s.lastTransit)
	s.lastTransit = t
	s.jitter += (d - s.jitter) / 16
}

// transit returns the relative transit time of a packet in timestamp
// units.
func (s *Stats) transit(ts uint32, arrival time.Time) float64 {
	return arrival.Sub(s.firstArrival).Seconds()*s.rate - float64(ts)
}

// mark records seq in the duplicate bitmap; marked tests it.
func (s *Stats) mark(seq uint16) {
	i := seq & 0xff
	s.seen[i>>6] |= 1 << (i & 63)
	// Clear the slot 128 numbers ahead, so that old marks expire.
	j := (seq + 128) & 0xff
	s.seen[j>>6] &^= 1 << (j & 63)
}

func (s *Stats) marked(seq uint16) bool {
	i := seq & 0xff
	return s.seen[i>>6]&(1<<(i&63)) != 0
}

// Report is a copy of the statistics at one time.
type Report struct {
	Received  uint64        // packets received, without duplicates
	Expected  uint64        // packets that the sender sent, from the sequence numbers
	Lost      int64         // Expected - Received; negative if there are more packets than expected
	Reordered uint64        // packets that arrived after a later packet
	Duplicate uint64        // packets that arrived twice
	Jitter    time.Duration // the interarrival jitter (RFC 3550 A.8)
	DriftPPM  float64       // the sender's clock compared with ours, in parts per million; positive is fast
	Slips     int           // the whole frames of drift since the start, at FramePtime
}

// FramePtime is the frame time used to count slips in a Report.
const FramePtime = 20 * time.Millisecond

// Report returns the statistics now.
func (s *Stats) Report() Report {
	if !s.started {
		return Report{}
	}
	ext := s.cycles + uint32(s.maxSeq)
	expected := uint64(ext - s.baseSeq + 1)
	r := Report{
		Received:  s.received,
		Expected:  expected,
		Lost:      int64(expected) - int64(s.received),
		Reordered: s.reordered,
		Duplicate: s.dupes,
		Jitter:    time.Duration(s.jitter / s.rate * float64(time.Second)),
	}
	// The drift: the sender's elapsed time (from timestamps) against
	// ours (from arrivals). It needs at least 1 s of data.
	wall := s.lastArrival.Sub(s.firstArrival).Seconds()
	if wall >= 1 {
		sent := (float64(s.tsCycles)*(1<<32) + float64(s.lastTS) - float64(s.firstTS)) / s.rate
		r.DriftPPM = (sent - wall) / wall * 1e6
		r.Slips = int(math.Abs(sent-wall) / FramePtime.Seconds())
	}
	return r
}
