package capture

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/protocol/pcap"
)

// MaxAudio is the longest audio that Audio makes.
const MaxAudio = 30 * time.Minute

// ErrNoAudio is the error for a capture with no G.711 audio.
var ErrNoAudio = errors.New("capture: no G.711 audio in the capture")

// stream is the G.711 audio of one RTP source (SSRC).
type stream struct {
	first  time.Time // the time of the first packet
	ts0    uint32    // the RTP timestamp of the first packet
	alaw   bool
	frames []frame
}

// frame is the payload of one RTP packet.
type frame struct {
	ts      uint32
	payload []byte
}

// Audio writes the G.711 audio of a capture as a stereo WAV file at
// 8 kHz. The streams go to the left and the right channel in turn, in
// the order of their first packet: in a capture of one call, the
// first side of the call is on the left. The RTP timestamps place the
// audio, so the jitter of the network does not change it. SRTP audio
// is encrypted and is noise.
//
//   - w: the destination.
//   - r: the pcap file.
func Audio(w io.Writer, r io.Reader) error {
	pr, err := pcap.NewReader(r)
	if err != nil {
		return err
	}
	streams := map[uint32]*stream{}
	var order []uint32
	for {
		p, err := pr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		ssrc, ts, alaw, payload, ok := g711RTP(p.Payload)
		if !ok {
			continue
		}
		s := streams[ssrc]
		if s == nil {
			s = &stream{first: p.Time, ts0: ts, alaw: alaw}
			streams[ssrc] = s
			order = append(order, ssrc)
		}
		s.frames = append(s.frames, frame{ts: ts, payload: slices.Clone(payload)})
	}
	if len(order) == 0 {
		return ErrNoAudio
	}
	t0 := streams[order[0]].first
	limit := int(MaxAudio.Seconds() * 8000)
	var left, right []int32
	for i, ssrc := range order {
		ch := &left
		if i%2 == 1 {
			ch = &right
		}
		mix(ch, streams[ssrc], t0, limit)
	}
	n := max(len(left), len(right))
	out := make([]int16, 2*n)
	for i := range n {
		out[2*i], out[2*i+1] = clip(left, i), clip(right, i)
	}
	return wav.EncodeChannels(w, out, 8000, 2)
}

// mix adds the samples of a stream to one channel.
//
//   - ch: the channel; mix makes it longer as needed.
//   - s: the stream.
//   - t0: the time of sample 0.
//   - limit: the most samples of a channel.
func mix(ch *[]int32, s *stream, t0 time.Time, limit int) {
	start := int(s.first.Sub(t0).Seconds() * 8000)
	var pcm []int16
	for _, f := range s.frames {
		pos := start + int(int32(f.ts-s.ts0)) // int32 handles the wrap of the timestamp
		if pos < 0 || pos+len(f.payload) > limit {
			continue
		}
		law := g711.DecodeULaw
		if s.alaw {
			law = g711.DecodeALaw
		}
		pcm = pcm[:0]
		for _, b := range f.payload {
			pcm = append(pcm, law(b))
		}
		if need := pos + len(pcm); need > len(*ch) {
			*ch = append(*ch, make([]int32, need-len(*ch))...)
		}
		for i, v := range pcm {
			(*ch)[pos+i] += int32(v)
		}
	}
}

// clip returns sample i of a channel as 16 bits; 0 after its end.
func clip(ch []int32, i int) int16 {
	if i >= len(ch) {
		return 0
	}
	return int16(max(-32768, min(32767, ch[i])))
}

// g711RTP reads an RTP packet of PCMU (type 0) or PCMA (type 8).
//
//   - b: the UDP payload.
//
// It returns the SSRC, the timestamp, true for PCMA, the payload, and
// false for a packet that is not G.711 RTP.
func g711RTP(b []byte) (ssrc, ts uint32, alaw bool, payload []byte, ok bool) {
	if len(b) < 12 || b[0]>>6 != 2 {
		return
	}
	pt := b[1] & 0x7f
	if pt != 0 && pt != 8 {
		return
	}
	n := 12 + 4*int(b[0]&0x0f)
	if b[0]&0x10 != 0 { // a header extension
		if len(b) < n+4 {
			return
		}
		n += 4 + 4*int(binary.BigEndian.Uint16(b[n+2:]))
	}
	end := len(b)
	if b[0]&0x20 != 0 && end > 0 { // padding
		end -= int(b[end-1])
	}
	if n > end {
		return
	}
	return binary.BigEndian.Uint32(b[8:]), binary.BigEndian.Uint32(b[4:]), pt == 8, b[n:end], true
}
