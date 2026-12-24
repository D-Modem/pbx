package sip

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// TestGrid checks the grid of a browser: GridOffer counts the tiles and
// the screen of the offer, and the answer accepts only as many tiles as
// AcceptGrid allows, with an SSRC for each stream that D-PBX sends.
func TestGrid(t *testing.T) {
	vp8 := []sdp.VideoCodec{{PT: 96, Name: "VP8", Rate: 90000}}
	line := func(index int, mid, dir string, ssrcs ...uint32) *sdp.Video {
		return &sdp.Video{Index: index, Proto: "UDP/TLS/RTP/SAVPF", Codecs: vp8, MID: mid, SendRecv: dir, RTCPMux: true, BundleOnly: true, SSRCs: ssrcs}
	}
	offer := &sdp.Session{Proto: "UDP/TLS/RTP/SAVPF", Fingerprint: "sha-256 AB:CD", ICEUfrag: "u", ICEPwd: "p", Bundle: true, MID: "0", RTCPMux: true,
		Video: line(1, "1", "sendrecv", 11),
		More:  []*sdp.Video{line(2, "2", "sendonly", 22, 23), line(3, "3", "recvonly"), line(4, "4", "recvonly"), line(5, "5", "recvonly")}}
	c := &call{ch: &Channel{}, offer: offer}
	tiles, screen := c.GridOffer()
	if tiles != 3 || !screen {
		t.Fatalf("offer: %d tiles, screen %v; want 3 and true", tiles, screen)
	}
	if err := c.AcceptVideo([]module.VideoCodec{{PT: 96, Name: "VP8", Rate: 90000}}); err != nil {
		t.Fatal(err)
	}
	c.AcceptGrid(2, true)

	addr := netip.MustParseAddrPort("192.0.2.1:4000")
	answer := &sdp.Session{Addr: addr, Video: videoAnswer(offer.Video, addr, c.videoCodecs)}
	pts := c.answerGrid(answer)
	out, in := c.GridStreams()
	if len(out) != 3 || in != 22 || len(pts) != 3 {
		t.Fatalf("streams %v, screen %d, payload types %v; want 3 streams, screen 22", out, in, pts)
	}
	var mids []string
	for _, v := range answer.More {
		mids = append(mids, v.MID+":"+v.SendRecv)
	}
	if !slices.Equal(mids, []string{"2:recvonly", "3:sendonly", "4:sendonly"}) {
		t.Errorf("answer streams %v", mids)
	}
	if answer.Video.SSRCs[0] != out[0] || answer.More[1].SSRCs[0] != out[1] || answer.More[2].SSRCs[0] != out[2] {
		t.Error("the SSRCs of the answer are not the SSRCs of the streams")
	}

	// A call without AcceptGrid answers as before: no SSRCs, no more streams.
	plain := &call{ch: &Channel{}, offer: offer, videoCodecs: vp8}
	ans := &sdp.Session{Addr: addr, Video: videoAnswer(offer.Video, addr, vp8)}
	if plain.answerGrid(ans) != nil || ans.More != nil || ans.Video.SSRCs != nil {
		t.Error("a call without a grid got grid streams")
	}
}
