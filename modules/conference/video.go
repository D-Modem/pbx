package conference

import (
	"context"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/sfu"
	"github.com/D-Modem/pbx/module"
)

// Video rooms: a call with video joins the selective forwarding unit
// of its room (media/sfu). All video calls of a room use the codec of
// the first video call, because D-PBX does not convert video. Each
// member sees the person who speaks; the speaker sees the person who
// spoke before. A browser with a grid (module.VideoGrid) also sees the
// other cameras in its tiles, and can share its screen. A shared screen
// goes to the main stream of all other members.

// The choice of the speaker (room.speaker).
const (
	speakerTicks = 25   // the ticks between two choices: 0.5 s
	speakerFloor = 300  // the lowest level of a speaker: quiet noise is no speech
	speakerRatio = 1.5  // a new speaker must be this much louder than the focus
	levelWeight  = 0.08 // the weight of one tick in the level of a member
	maxTiles     = 16   // the most tiles of one browser
)

// roomCodec returns the video codec for a call that joins a room: the
// codec of the room, if the offer has it, or the first codec of the
// offer for the first video call. The codec has the payload type of
// the offer.
//
//   - name: the room.
//   - offer: the video codecs of the call.
func (a *App) roomCodec(name string, offer []module.VideoCodec) (module.VideoCodec, bool) {
	a.mu.Lock()
	r := a.rooms[name]
	a.mu.Unlock()
	var want *module.VideoCodec
	if r != nil {
		r.mu.Lock()
		want = r.codec
		r.mu.Unlock()
	}
	if want != nil {
		for _, c := range offer {
			if strings.EqualFold(c.Name, want.Name) && c.Rate == want.Rate {
				return c, true
			}
		}
		return module.VideoCodec{}, false
	}
	if len(offer) == 0 {
		return module.VideoCodec{}, false
	}
	return offer[0], true
}

// acceptVideo makes Answer accept the video of a call in the codec of
// the room. It returns false for a call without video.
func (a *App) acceptVideo(name string, call module.Call) bool {
	vc, ok := module.As[module.VideoCall](call)
	if !ok || !a.videoOn(name) {
		return false
	}
	codec, ok := a.roomCodec(name, vc.VideoCodecs())
	if !ok || vc.AcceptVideo([]module.VideoCodec{codec}) != nil {
		return false
	}
	if g, ok := module.As[module.VideoGrid](call); ok {
		tiles, screen := g.GridOffer()
		g.AcceptGrid(min(tiles, maxTiles), screen)
	}
	return true
}

// videoOn tells if a room forwards video (RoomConfig.NoVideo).
func (a *App) videoOn(name string) bool {
	rc, ok := a.cfg.Rooms[name]
	return !ok || !rc.NoVideo
}

// joinVideo adds the video of an answered call to the forwarding unit
// of the room, until ctx ends. It returns a function that removes it;
// it does nothing for a call without video.
//
//   - r: the room of the member.
//   - m: the member of the call.
func joinVideo(ctx context.Context, r *room, m *member, call module.Call) func() {
	v, ok := module.As[module.Video](call)
	if !ok {
		return func() {}
	}
	ep, codecs := v.VideoMedia(), v.VideoCodecs()
	if ep == nil || len(codecs) == 0 {
		return func() {}
	}
	r.mu.Lock()
	if r.codec == nil {
		c := codecs[0]
		r.codec = &c
	}
	r.mu.Unlock()
	var st sfu.Streams
	if g, ok := module.As[module.VideoGrid](call); ok {
		st.Out, st.Screen = g.GridStreams()
	}
	sm := r.video.Join(m.id, ep, codecs[0].PT, st)
	m.video.Store(true)
	ctx, cancel := context.WithCancel(ctx)
	go sm.Run(ctx)
	return func() {
		cancel()
		m.video.Store(false)
		r.video.Leave(sm)
	}
}

// speaker updates the level of each member after a mix, and every
// speakerTicks ticks gives the focus of the video to the loudest member
// with video. The focus moves only to a member that is clearly louder,
// so that it does not jump between two people.
//
//   - list: the members of this tick.
//   - tick: the number of the tick.
func (r *room) speaker(list []*member, tick int) {
	for _, m := range list {
		var e float64
		if m.heard {
			for _, s := range m.in {
				e += float64(max(s, -s))
			}
			e /= frameSamples
		}
		m.level += levelWeight * (e - m.level)
	}
	if tick%speakerTicks != 0 {
		return
	}
	r.video.Update(time.Now())
	focus := r.video.Focus()
	var best *member
	focusLevel := 0.0
	for _, m := range list {
		if !m.video.Load() {
			continue
		}
		if m.id == focus {
			focusLevel = m.level
		}
		if m.level >= speakerFloor && (best == nil || m.level > best.level) {
			best = m
		}
	}
	if best != nil && best.id != focus && best.level > speakerRatio*focusLevel {
		r.video.SetFocus(best.id)
	}
}
