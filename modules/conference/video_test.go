package conference

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// videoCall is a call with video: the test writes the packets of the
// caller into in, and reads the packets of the room from out.
type videoCall struct {
	*moduletest.MediaCall
	offer    []module.VideoCodec
	accepted []module.VideoCodec
	in, out  chan []byte
}

func newVideoCall(offer ...module.VideoCodec) *videoCall {
	return &videoCall{MediaCall: moduletest.NewMediaCall(), offer: offer, in: make(chan []byte, 16), out: make(chan []byte, 64)}
}

func (c *videoCall) VideoCodecs() []module.VideoCodec {
	if c.accepted != nil {
		return c.accepted
	}
	return c.offer
}

func (c *videoCall) AcceptVideo(codecs []module.VideoCodec) error {
	c.accepted = codecs
	return nil
}

func (c *videoCall) VideoMedia() media.PacketEndpoint {
	if c.accepted == nil {
		return nil
	}
	return c
}

func (c *videoCall) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	select {
	case b := <-c.in:
		return copy(buf, b), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (c *videoCall) WriteDatagram(_ context.Context, pkt []byte) error {
	select {
	case c.out <- append([]byte(nil), pkt...):
	default:
	}
	return nil
}

var (
	vp8  = module.VideoCodec{PT: 96, Name: "VP8", Rate: 90000}
	h264 = module.VideoCodec{PT: 102, Name: "H264", Rate: 90000}
)

// TestVideoRoom checks the video of a room: the calls with the codec of
// the room join the forwarding unit, a call with another codec stays
// audio only, and the focus moves to the person who speaks.
func TestVideoRoom(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Rooms: map[string]RoomConfig{"r": {Quiet: true}}})
	calls := []*videoCall{newVideoCall(vp8), newVideoCall(h264, module.VideoCodec{PT: 97, Name: "vp8", Rate: 90000}), newVideoCall(vp8)}
	for i, c := range calls {
		var call module.Call = c
		if i == 2 {
			call = wrapped{c} // as the record of a call wraps it
		}
		go a.Run(ctx, call, []string{"r"})
		waitMembers(t, a, "r", i+1)
	}
	h := newVideoCall(h264)
	go a.Run(ctx, h, []string{"r"})
	waitMembers(t, a, "r", 4)
	if h.accepted != nil {
		t.Errorf("a call with another codec got video: %v", h.accepted)
	}
	if got := calls[1].accepted; len(got) != 1 || got[0].PT != 97 {
		t.Fatalf("second call: %v, want VP8 with its payload type 97", got)
	}

	r := a.room("r")
	members := r.list()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for range 300 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timeout: " + what)
	}
	waitFor("video members", func() bool { return members[0].video.Load() && members[1].video.Load() && members[2].video.Load() })

	go speak(ctx, calls[1].MediaCall)
	waitFor("focus on the speaker", func() bool { return r.video.Focus() == members[1].id })

	pkt := make([]byte, 20)
	pkt[0], pkt[1] = 0x80, 97
	binary.BigEndian.PutUint32(pkt[8:], 0xbbbb)
	calls[1].in <- pkt
	for _, i := range []int{0, 2} {
		select {
		case got := <-calls[i].out:
			if want := calls[i].accepted[0].PT; got[1]&0x7f != want {
				t.Errorf("call %d: payload type %d, want %d", i, got[1]&0x7f, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("call %d got no video of the speaker", i)
		}
	}
}

// wrapped is a call in a wrapper (module.Wrapper).
type wrapped struct{ module.Call }

// Unwrap returns the call in the wrapper.
func (w wrapped) Unwrap() module.Call { return w.Call }

// gridCall is a video call of a browser with tiles and a shared screen
// (module.VideoGrid).
type gridCall struct {
	*videoCall
	tiles    int
	accepted [2]int // the tiles that AcceptGrid accepted, and 1 for the screen
}

func (g *gridCall) GridOffer() (int, bool) { return g.tiles, true }

func (g *gridCall) AcceptGrid(tiles int, screen bool) {
	g.accepted[0] = tiles
	if screen {
		g.accepted[1] = 1
	}
}

func (g *gridCall) GridStreams() ([]uint32, uint32) {
	out := make([]uint32, 1+g.accepted[0])
	for i := range out {
		out[i] = uint32(100 + i)
	}
	return out, 0x5c
}

// TestVideoGrid checks a browser with a grid in a room: the room
// accepts at most maxTiles tiles and the screen, a phone in the room
// goes to a tile of the browser, and the shared screen of the browser
// goes to the phone.
func TestVideoGrid(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(Config{Rooms: map[string]RoomConfig{"r": {Quiet: true}}})
	phone := newVideoCall(vp8)
	go a.Run(ctx, phone, []string{"r"})
	waitMembers(t, a, "r", 1)
	browser := &gridCall{videoCall: newVideoCall(vp8), tiles: maxTiles + 4}
	go a.Run(ctx, browser, []string{"r"})
	waitMembers(t, a, "r", 2)
	if browser.accepted != [2]int{maxTiles, 1} {
		t.Fatalf("accepted %v, want %d tiles and the screen", browser.accepted, maxTiles)
	}
	r := a.room("r")
	for range 300 {
		if m := r.list(); len(m) == 2 && m[0].video.Load() && m[1].video.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The phone is the focus: it goes to the main stream of the browser.
	pkt := make([]byte, 20)
	pkt[0], pkt[1] = 0x80, 96
	binary.BigEndian.PutUint32(pkt[8:], 0xaaaa)
	phone.in <- pkt
	select {
	case got := <-browser.out:
		if ssrc := binary.BigEndian.Uint32(got[8:]); ssrc != 100 {
			t.Errorf("browser: SSRC %d, want the main stream 100", ssrc)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the browser got no video")
	}

	// The browser shares its screen: the phone sees it.
	scr := append([]byte(nil), pkt...)
	binary.BigEndian.PutUint32(scr[8:], 0x5c)
	scr[12] = 0x5c
	browser.in <- scr
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-phone.out:
			if got[1] < 192 && got[12] == 0x5c { // RTP, not a PLI
				if r.video.Screen() == 0 {
					t.Error("no screen share")
				}
				return
			}
		case <-deadline:
			t.Fatal("the phone got no screen")
		}
	}
}
