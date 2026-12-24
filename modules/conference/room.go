package conference

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/sfu"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// frameSamples is the size of one mix: 20 ms at 8 kHz.
const frameSamples = 160

// maxQueue is the most audio that a member can have in its queue, so
// that the delay of a member stays short: 120 ms.
const maxQueue = 6 * frameSamples

// member is one call in a room.
type member struct {
	ep  media.Endpoint
	law media.Codec // PCMU or PCMA

	// Set before the member joins, then read only.
	id     int       // unique in the app, for the GUI
	who    string    // the caller: the user or the caller ID
	joined time.Time // when the caller joined

	kick     chan struct{} // closed when the administrator removes the caller
	kickOnce sync.Once
	video    atomic.Bool // the caller sends video to the room (video.go)

	mu    sync.Mutex
	q     []int16     // the audio of the caller that is not mixed yet
	muted bool        // the caller is not heard
	extra tone.Source // a sound for this caller only, for example a beep; nil for none

	// Used by the mixer goroutine only.
	seq   uint16
	ts    uint32
	in    [frameSamples]int16 // this tick's audio of the caller
	heard bool                // in has audio that is in the mix
	level float64             // the mean level of the voice of the caller, for the video speaker
	done  chan struct{}       // closed when a write fails: the call ended
	once  sync.Once
}

// newMember makes a member for the media of an answered call.
//
//   - seq, ts: the RTP sequence number and timestamp of the first
//     frame, from the player that played the prompts.
func newMember(ep media.Endpoint, seq uint16, ts uint32) *member {
	law := media.CodecPCMU
	if ep.Format().Codec == media.CodecPCMA {
		law = media.CodecPCMA
	}
	return &member{ep: ep, law: law, seq: seq, ts: ts, q: make([]int16, 0, maxQueue+media.MaxPayload), done: make(chan struct{}), kick: make(chan struct{})}
}

// push adds the audio of one frame of the caller (dtmf.Reader.Tap).
// Comfort noise frames are silence.
func (m *member) push(f *media.Frame) {
	if f.CN || !f.Format.Codec.IsG711() {
		return
	}
	m.mu.Lock()
	m.q = g711.DecodeTo(m.q, f.Payload, f.Format.Codec)
	if over := len(m.q) - maxQueue; over > 0 {
		m.q = m.q[:copy(m.q, m.q[over:])] // drop the oldest audio
	}
	m.mu.Unlock()
}

// take moves one tick of audio from the queue into m.in. It tells if
// the caller is heard in the mix this tick.
func (m *member) take() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := copy(m.in[:], m.q)
	clear(m.in[n:])
	m.q = m.q[:copy(m.q, m.q[n:])]
	m.heard = n > 0 && !m.muted
	return m.heard
}

// setMuted mutes or unmutes the caller.
func (m *member) setMuted(v bool) {
	m.mu.Lock()
	m.muted = v
	m.mu.Unlock()
}

// isMuted tells if the caller is muted.
func (m *member) isMuted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.muted
}

// toggleMute changes the mute and returns the new value.
func (m *member) toggleMute() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.muted = !m.muted
	return m.muted
}

// play sets a sound for this caller only. It replaces a sound that
// plays now.
func (m *member) play(t tone.Tone) {
	m.mu.Lock()
	m.extra = t.Source()
	m.mu.Unlock()
}

// readExtra adds the next tick of the sound of this caller to out.
func (m *member) readExtra(out []int32) {
	m.mu.Lock()
	src := m.extra
	m.mu.Unlock()
	if src == nil {
		return
	}
	var buf [frameSamples]int16
	n := src.Read(buf[:])
	for i := range n {
		out[i] += int32(buf[i])
	}
	if n < frameSamples {
		m.mu.Lock()
		if m.extra == src {
			m.extra = nil
		}
		m.mu.Unlock()
	}
}

// end marks the member as gone.
func (m *member) end() { m.once.Do(func() { close(m.done) }) }

// room is one conference: a mixer for its members.
type room struct {
	name string

	mu      sync.Mutex
	members []*member
	started bool               // the mixer runs
	closed  bool               // the mixer stopped; a new caller makes a new room
	codec   *module.VideoCodec // the video codec of the room; nil before the first video call

	video *sfu.Room // the video of the members (video.go)

	tick  time.Duration
	empty func() // removes the room from the app when it closes
}

// newRoom makes a room. The mixer starts with the first member.
//
//   - empty: called once when the last member leaves.
func newRoom(name string, empty func()) *room {
	return &room{name: name, tick: 20 * time.Millisecond, empty: empty, video: sfu.NewRoom()}
}

// join adds a member. It returns false if the room is closed or full.
//
//   - max: the most members; 0 for no limit.
func (r *room) join(m *member, max int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || max > 0 && len(r.members) >= max {
		return false
	}
	r.members = append(r.members, m)
	if !r.started {
		r.started = true
		go r.run()
	}
	return true
}

// leave removes a member.
func (r *room) leave(m *member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, x := range r.members {
		if x == m {
			r.members = append(r.members[:i], r.members[i+1:]...)
			break
		}
	}
}

// find returns the member with an id; nil if the room does not have it.
func (r *room) find(id int) *member {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.members {
		if m.id == id {
			return m
		}
	}
	return nil
}

// list returns a copy of the member list.
func (r *room) list() []*member {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.members)
}

// count returns the number of members.
func (r *room) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.members)
}

// broadcast plays a sound to all members except one.
//
//   - skip: the member that does not hear it; nil for none.
func (r *room) broadcast(t tone.Tone, skip *member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.members {
		if m != skip {
			m.play(t)
		}
	}
}

// run mixes the room each tick until the last member leaves. Each
// member hears the sum of the other members, and its own sounds.
func (r *room) run() {
	t := time.NewTicker(r.tick)
	defer t.Stop()
	var sum, out [frameSamples]int32
	var list []*member
	for tick := 1; ; tick++ {
		<-t.C
		r.mu.Lock()
		if len(r.members) == 0 {
			r.closed = true
			r.mu.Unlock()
			r.empty()
			return
		}
		list = append(list[:0], r.members...)
		r.mu.Unlock()
		// A member that cannot take a frame in one tick loses it, so
		// that one slow call does not stop the room.
		ctx, cancel := context.WithTimeout(context.Background(), r.tick)
		mix(ctx, list, &sum, &out)
		cancel()
		r.speaker(list, tick)
	}
}

// mix makes one tick of audio for each member and sends it.
//
//   - ctx: ends the writes of this tick.
//   - sum, out: work buffers, kept between ticks.
func mix(ctx context.Context, list []*member, sum, out *[frameSamples]int32) {
	clear(sum[:])
	for _, m := range list {
		if m.take() {
			for i, s := range m.in {
				sum[i] += int32(s)
			}
		}
	}
	for _, m := range list {
		*out = *sum
		if m.heard {
			for i, s := range m.in {
				out[i] -= int32(s) // a caller does not hear itself
			}
		}
		m.readExtra(out[:])
		f := media.NewFrame(media.Format{Codec: m.law, Rate: 8000, Ptime: 20 * time.Millisecond}, frameSamples)
		enc := g711.EncodeULaw
		if m.law == media.CodecPCMA {
			enc = g711.EncodeALaw
		}
		for i, v := range out {
			f.Payload[i] = enc(int16(max(-32768, min(32767, v))))
		}
		f.Seq, f.Timestamp = m.seq, m.ts
		m.seq++
		m.ts += frameSamples
		if err := m.ep.WriteFrame(ctx, f); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			m.end()
		}
	}
}
