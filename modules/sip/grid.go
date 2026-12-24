package sip

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"

	"github.com/D-Modem/pbx/protocol/sdp"
)

// A video grid: the meeting page of a browser offers more video
// streams in the BUNDLE group of its audio. The streams that it only
// receives (recvonly) are the tiles of a grid. A stream that it only
// sends (sendonly) is its shared screen. A conference room accepts them
// with AcceptGrid (module.VideoGrid). All the streams are on the socket
// of the audio, and the answer gives the SSRC of each stream that D-PBX
// sends, so that the browser can tell the streams apart.

// grid is the state of the grid of a call.
type grid struct {
	tiles  int      // the tiles that AcceptGrid accepted
	screen bool     // AcceptGrid accepted the shared screen
	out    []uint32 // after Answer: the SSRCs of the main stream and the tiles
	in     uint32   // after Answer: the SSRC of the shared screen; 0 for none
}

// gridLine tells if a video stream of an offer can be in a grid: it is
// on the transport of the audio and has a MID.
func gridLine(v *sdp.Video) bool { return v.MID != "" && v.RTCPMux }

// GridOffer returns the number of tiles of the offer, and if it can
// send a shared screen (module.VideoGrid).
func (c *call) GridOffer() (tiles int, screen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ch.videoEnabled() || !bundledVideo(c.offer) {
		return 0, false
	}
	for _, v := range c.offer.More {
		switch {
		case !gridLine(v):
		case v.SendRecv == "recvonly":
			tiles++
		case v.SendRecv == "sendonly" && len(v.SSRCs) > 0:
			screen = true
		}
	}
	return tiles, screen
}

// AcceptGrid makes Answer accept tiles and the shared screen
// (module.VideoGrid).
func (c *call) AcceptGrid(tiles int, screen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grid.tiles, c.grid.screen = max(tiles, 0), screen
}

// GridStreams returns the SSRCs of the streams of the grid
// (module.VideoGrid).
func (c *call) GridStreams() (out []uint32, screen uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.grid.out, c.grid.in
}

// answerGrid adds the accepted tiles and shared screen to a bundled
// answer, and gives each stream that D-PBX sends an SSRC. It returns
// the payload types of the added streams. It does nothing when
// AcceptGrid accepted nothing. c.mu is held.
//
//   - answer: the answer, with its main video stream.
func (c *call) answerGrid(answer *sdp.Session) []uint8 {
	g := &c.grid
	if g.tiles == 0 && !g.screen {
		return nil
	}
	main := randomSSRC()
	answer.Video.SSRCs = []uint32{main}
	g.out = []uint32{main}
	want := toModule(c.videoCodecs)
	var pts []uint8
	add := func(v *sdp.Video, codecs []sdp.VideoCodec) *sdp.Video {
		a := videoAnswer(v, answer.Addr, codecs)
		a.Bundled = true
		answer.More = append(answer.More, a)
		for _, vc := range codecs {
			pts = append(pts, vc.PT)
		}
		return a
	}
	tiles := g.tiles
	for _, v := range c.offer.More {
		codecs := pickVideo(v, want)
		if !gridLine(v) || len(codecs) == 0 {
			continue // refused: it stays in Other
		}
		switch {
		case v.SendRecv == "recvonly" && tiles > 0:
			tiles--
			ssrc := randomSSRC()
			add(v, codecs).SSRCs = []uint32{ssrc}
			g.out = append(g.out, ssrc)
		case v.SendRecv == "sendonly" && g.screen && g.in == 0 && len(v.SSRCs) > 0:
			add(v, codecs)
			g.in = v.SSRCs[0]
		}
	}
	return pts
}

// followAudio returns copies of the bundled video streams of an answer
// with the address of the audio.
//
//   - more: the streams of the last answer.
//   - addr: the new address of the audio.
func followAudio(more []*sdp.Video, addr netip.AddrPort) []*sdp.Video {
	out := make([]*sdp.Video, len(more))
	for i, v := range more {
		cp := *v
		cp.Addr = addr
		out[i] = &cp
	}
	return out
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
