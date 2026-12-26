package dial

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
)

// textPipe is a text endpoint for tests: in gives the text that the
// far end types, and out gets the text that the bridge sends.
type textPipe struct {
	in  chan string
	out chan string
}

// newTextPipe returns a text pipe.
func newTextPipe() *textPipe {
	return &textPipe{in: make(chan string, 16), out: make(chan string, 64)}
}

// ReadText gives the next text of in.
func (p *textPipe) ReadText(ctx context.Context) (string, error) {
	select {
	case s := <-p.in:
		return s, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// WriteText keeps the text in out.
func (p *textPipe) WriteText(_ context.Context, s string) error {
	p.out <- s
	return nil
}

// collect reads out until it has want, or fails after 5 s.
func (p *textPipe) collect(t *testing.T, want string) {
	t.Helper()
	var got strings.Builder
	timeout := time.After(5 * time.Second)
	for got.String() != want {
		select {
		case s := <-p.out:
			got.WriteString(s)
		case <-timeout:
			t.Fatalf("got %q, want %q", got.String(), want)
		}
	}
}

// rttCall is an incoming call that offers real-time text.
type rttCall struct {
	*testCall
	text     *textPipe
	accepted bool
}

func (c *rttCall) RTTOffered() bool { return true }
func (c *rttCall) AcceptRTT() error { c.accepted = true; return nil }

// RTTMedia returns the text after AcceptRTT, else nil.
func (c *rttCall) RTTMedia() media.TextEndpoint {
	if !c.accepted {
		return nil
	}
	return c.text
}

// rttLeg is a leg with real-time text.
type rttLeg struct {
	*fakeLeg
	text *textPipe
}

func (l *rttLeg) RTTMedia() media.TextEndpoint { return l.text }

// TestRTTBridge checks that a bridge of two legs with real-time text
// relays the text both ways, and that the legs offer text.
func TestRTTBridge(t *testing.T) {
	leg := &rttLeg{fakeLeg: newLeg("201"), text: newTextPipe()}
	a, _, ch, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, leg)})
	call := &rttCall{testCall: newCall(), text: newTextPipe()}
	done := run(a, call, "sip:201", "nocn")
	waitAnswer(t, call.testCall)
	if !call.accepted {
		t.Fatal("the call did not accept the text")
	}
	call.text.in <- "hello"
	leg.text.collect(t, "hello")
	leg.text.in <- "hi\u2028"
	call.text.collect(t, "hi\u2028")
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if len(ch.rtt) != 1 || !ch.rtt[0] {
		t.Errorf("the leg did not offer text: %v", ch.rtt)
	}
}

// TestRTTNoText checks that a call with text to a leg with no text
// answers with no text, and that a call with no text offers none.
func TestRTTNoText(t *testing.T) {
	leg := newLeg("201")
	a, _, ch, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, leg)})
	call := &rttCall{testCall: newCall(), text: newTextPipe()}
	done := run(a, call, "sip:201", "nocn")
	waitAnswer(t, call.testCall)
	leg.drop()
	wait(t, done)
	if call.accepted {
		t.Error("the call accepted text with no text on the far side")
	}

	leg2 := newLeg("201")
	ch.targets["sip:201"] = answerAfter(0, leg2)
	plain := newCall()
	done = run(a, plain, "sip:201", "nocn")
	waitAnswer(t, plain)
	leg2.drop()
	wait(t, done)
	if ch.rtt[1] {
		t.Error("a call with no text offered text")
	}
}

// audioEnd is a G.711 endpoint for the TTY side of a gateway: in gives
// the frames of the TTY, and out gets the frames to the TTY.
type audioEnd struct {
	in  chan *media.Frame
	out chan *media.Frame
}

func (e *audioEnd) Format() media.Format { return media.G711u20 }
func (e *audioEnd) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case f := <-e.in:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (e *audioEnd) WriteFrame(_ context.Context, f *media.Frame) error {
	e.out <- f
	return nil
}

// frames cuts samples into G.711 frames of 20 ms.
func frames(pcm []int16) []*media.Frame {
	var out []*media.Frame
	for len(pcm) > 0 {
		n := min(160, len(pcm))
		f := media.NewFrame(media.G711u20, 160)
		g711.EncodeTo(f.Payload[:n], pcm[:n], media.CodecPCMU)
		for i := n; i < 160; i++ {
			f.Payload[i] = g711.EncodeULaw(0)
		}
		out = append(out, f)
		pcm = pcm[n:]
	}
	return out
}

// TestTTYGateText checks the gateway from real-time text to the tones
// of a TTY: the text of the RTT side goes in place of the audio to the
// TTY, and a TTY decoder reads it.
func TestTTYGateText(t *testing.T) {
	text := newTextPipe()
	g := &ttyGate{side: 1, text: text}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go g.readText(ctx)
	end := &audioEnd{in: make(chan *media.Frame), out: make(chan *media.Frame, 1)}
	tap := g.tap(end)
	text.in <- "go a\b\u2028"
	time.Sleep(20 * time.Millisecond)
	dec := baudot.NewDecoder()
	var got []byte
	pcm := make([]int16, 0, 160)
	for range 200 { // 4 s of audio
		f := media.NewFrame(media.G711u20, 160)
		for i := range f.Payload {
			f.Payload[i] = g711.EncodeULaw(0)
		}
		tap.WriteFrame(ctx, f)
		out := <-end.out
		pcm = g711.DecodeTo(pcm[:0], out.Payload, media.CodecPCMU)
		got = dec.Write(pcm, got)
		out.Release()
	}
	if string(got) != "GO A\r\n" {
		t.Errorf("the TTY got %q", got)
	}
}

// TestTTYGateTones checks the gateway from a TTY to real-time text:
// the tones of the TTY become text, and a line end becomes the line
// end of T.140.
func TestTTYGateTones(t *testing.T) {
	text := newTextPipe()
	g := &ttyGate{side: 0, text: text}
	end := &audioEnd{in: make(chan *media.Frame, 400), out: make(chan *media.Frame, 1)}
	tap := g.tap(end)
	for _, f := range frames(baudot.NewEncoder().Encode("HI GA\r\n")) {
		end.in <- f
	}
	ctx := context.Background()
	for len(end.in) > 0 {
		f, _ := tap.ReadFrame(ctx)
		f.Release()
	}
	text.collect(t, "HI GA\u2028")
}

// TestTTYGateTurn checks that the tones to the TTY wait while the TTY
// types: a TTY line is half duplex.
func TestTTYGateTurn(t *testing.T) {
	g := &ttyGate{side: 1, text: newTextPipe()}
	end := &audioEnd{out: make(chan *media.Frame, 1)}
	tap := g.tap(end)
	g.queue.WriteString("X")
	g.carrier = time.Now()
	f := media.NewFrame(media.G711u20, 160)
	tap.WriteFrame(context.Background(), f)
	<-end.out
	if len(g.tones) != 0 || g.queue.Len() == 0 {
		t.Fatal("the tones did not wait for the TTY")
	}
	g.carrier = time.Now().Add(-time.Second)
	tap.WriteFrame(context.Background(), media.NewFrame(media.G711u20, 160))
	<-end.out
	if len(g.tones) == 0 {
		t.Fatal("the tones did not start after the TTY stopped")
	}
}

// TestTTYGateBridge checks the option "tty" of app.dial: a caller with
// text and a leg with no text get the gateway, and the leg is offered
// text.
func TestTTYGateBridge(t *testing.T) {
	leg := newLeg("201")
	a, _, ch, _ := setup(t, "app.dial", map[string]behaviour{"sip:201": answerAfter(0, leg)})
	call := &rttCall{testCall: newCall(), text: newTextPipe()}
	done := run(a, call, "sip:201", "tty")
	waitAnswer(t, call.testCall)
	if !call.accepted {
		t.Fatal("the call did not accept the text for the gateway")
	}
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if !ch.rtt[0] {
		t.Error("the leg was not offered text")
	}
}
