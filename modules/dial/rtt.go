package dial

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
)

// Real-time text (RTT) in a bridge. Two legs with RTT get their text
// relayed. With the option "tty", one leg with RTT and one leg with no
// RTT get a gateway: the text of the RTT leg goes to the other leg as
// the Baudot tones of a TTY, and the tones of the TTY come back as
// text.

// The timing of the gateway.
const (
	// ttyEchoGuard is the time after the tones to the TTY in which the
	// gateway does not decode the TTY: the echo of the line.
	ttyEchoGuard = 300 * time.Millisecond
	// ttyHold is the time after the last tone of the TTY in which the
	// TTY still types: the gateway waits with its tones (a TTY line is
	// half duplex).
	ttyHold = 300 * time.Millisecond
	// ttyMaxWait is the longest wait for the TTY to stop. Then the
	// tones interrupt it.
	ttyMaxWait = 10 * time.Second
)

// acceptRTT makes the incoming call answer with real-time text when
// the far leg has it, or when the bridge has a TTY gateway.
//
//   - tty: the option "tty" of the app.
func acceptRTT(call module.Call, far module.Leg, tty bool) {
	rc, ok := module.As[module.RTTCall](call)
	if !ok || !rc.RTTOffered() {
		return
	}
	if fr, ok := module.As[module.RTT](far); tty || (ok && fr.RTTMedia() != nil) {
		rc.AcceptRTT() // an error answers with no text
	}
}

// offersRTT tells if the legs that ring for a call offer real-time
// text: the caller has it, or the bridge can make a TTY gateway.
func offersRTT(call module.Call, opts options) bool {
	if opts.mode != media.ModeVoice {
		return false
	}
	rc, ok := module.As[module.RTTCall](call)
	return opts.tty || (ok && rc.RTTOffered())
}

// rttOf returns the text of a side, or nil.
func rttOf(s *side) media.TextEndpoint {
	if r, ok := module.As[module.RTT](s.leg); ok {
		return r.RTTMedia()
	}
	return nil
}

// relayRTT relays the text of the two sides when both have text. With
// the option "tty" and text on one side only, it starts the TTY
// gateway: run then taps the audio of the other side. It runs until
// the returned function is called or a side ends.
//
//   - ctx: the context of the media.
func (s *session) relayRTT(ctx context.Context) (stop func()) {
	a, b := rttOf(s.sides[0]), rttOf(s.sides[1])
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	switch {
	case a != nil && b != nil:
		go func() {
			defer close(done)
			media.RelayText(ctx, a, b)
		}()
	case s.opts.tty && s.opts.mode == media.ModeVoice && (a != nil) != (b != nil):
		g := &ttyGate{side: 1, text: a}
		if b != nil {
			g.side, g.text = 0, b
		}
		s.gate.Store(g)
		go func() {
			defer close(done)
			g.readText(ctx)
		}()
	default:
		cancel()
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
			s.gate.Store(nil)
		})
	}
}

// ttyGate is the gateway between the text of an RTT side and the
// Baudot tones of a TTY on the other side of a bridge.
type ttyGate struct {
	side int                // the index of the TTY side in the session
	text media.TextEndpoint // the text of the RTT side

	mu      sync.Mutex
	queue   strings.Builder // the text to the TTY that waits for its tones
	tones   []int16         // the tones to the TTY that wait to go
	enc     *baudot.Encoder
	quiet   time.Time // do not decode the TTY until this time: the echo of the tones
	carrier time.Time // the last time that the TTY sent a tone
	waited  time.Time // when the tones started to wait for the TTY; zero if they do not wait
}

// readText gets the text of the RTT side until ctx ends, and queues it
// for the TTY. A TTY has no erase: the gateway drops the erase
// characters.
func (g *ttyGate) readText(ctx context.Context) {
	for {
		t, err := g.text.ReadText(ctx)
		if err != nil {
			return
		}
		g.mu.Lock()
		for _, r := range t {
			switch {
			case r == media.TextNewLine:
				g.queue.WriteString("\r\n")
			case r < 0x80 && r != media.TextErase:
				g.queue.WriteRune(r)
			}
		}
		g.mu.Unlock()
	}
}

// tap returns the endpoint of the TTY side with the gateway: it
// decodes the tones that the TTY sends, and puts the tones of the RTT
// text in place of the audio to the TTY.
//
//   - ep: the G.711 endpoint of the TTY side.
func (g *ttyGate) tap(ep media.Endpoint) media.Endpoint {
	return &ttyTap{Endpoint: ep, g: g, dec: baudot.NewDecoder()}
}

// ttyTap is the audio endpoint of the TTY side of a gateway.
type ttyTap struct {
	media.Endpoint
	g   *ttyGate
	dec *baudot.Decoder
	pcm []int16
	out []byte
	cr  bool // the last character of the TTY was CR
}

// ReadFrame reads the audio of the TTY and sends its characters to the
// RTT side as text. The audio goes on with no change.
func (t *ttyTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err != nil || f.Event || f.CN {
		return f, err
	}
	now := time.Now()
	t.g.mu.Lock()
	quiet := now.Before(t.g.quiet)
	t.g.mu.Unlock()
	if quiet {
		return f, nil
	}
	t.pcm = g711.DecodeTo(t.pcm[:0], f.Payload, f.Format.Codec)
	t.out = t.dec.Write(t.pcm, t.out[:0])
	if t.dec.Carrier() {
		t.g.mu.Lock()
		t.g.carrier = now
		t.g.mu.Unlock()
	}
	if text := t.textOf(t.out); text != "" {
		t.g.text.WriteText(ctx, text)
	}
	return f, nil
}

// textOf returns the text of TTY characters: CR LF and LF become the
// line end of T.140.
func (t *ttyTap) textOf(chars []byte) string {
	var b strings.Builder
	for _, c := range chars {
		cr := t.cr
		t.cr = c == '\r'
		switch {
		case c == '\r':
			b.WriteRune(media.TextNewLine)
		case c == '\n':
			if !cr {
				b.WriteRune(media.TextNewLine)
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// WriteFrame sends audio to the TTY. While tones wait, the tones go in
// place of the audio. Tones wait while the TTY types, for at most
// ttyMaxWait.
func (t *ttyTap) WriteFrame(ctx context.Context, f *media.Frame) error {
	if f.Event || f.CN || len(f.Payload) == 0 {
		return t.Endpoint.WriteFrame(ctx, f)
	}
	g := t.g
	g.mu.Lock()
	now := time.Now()
	if len(g.tones) == 0 && g.queue.Len() > 0 {
		if now.Sub(g.carrier) < ttyHold && (g.waited.IsZero() || now.Sub(g.waited) < ttyMaxWait) {
			if g.waited.IsZero() {
				g.waited = now
			}
		} else {
			if g.enc == nil {
				g.enc = baudot.NewEncoder()
			}
			g.tones = append(g.tones[:0], g.enc.Encode(g.queue.String())...)
			g.queue.Reset()
			g.waited = time.Time{}
		}
	}
	if n := min(len(g.tones), len(f.Payload)); n > 0 {
		g711.EncodeTo(f.Payload[:n], g.tones[:n], f.Format.Codec)
		silence := g711.EncodeULaw(0)
		if f.Format.Codec == media.CodecPCMA {
			silence = g711.EncodeALaw(0)
		}
		for i := n; i < len(f.Payload); i++ {
			f.Payload[i] = silence // the end of the last frame of tones
		}
		g.tones = g.tones[n:]
		g.quiet = now.Add(time.Duration(len(g.tones))*time.Second/baudot.Rate + ttyEchoGuard)
	}
	g.mu.Unlock()
	return t.Endpoint.WriteFrame(ctx, f)
}
