package gsm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/mobile/at"
	"github.com/D-Modem/pbx/service/guard"
)

// The states of a call.
const (
	ringing = iota // an incoming call that is not answered
	dialing        // an outgoing call that is not answered
	active         // the call is answered
)

// call is the voice call of a modem. A modem has one call at a time.
type call struct {
	m       *modem
	id      string
	number  string // the far end; "" if it is not known
	audio   *audio
	done    chan struct{} // closed when the call ends
	ans     chan struct{} // closed when an outgoing call is answered
	started chan struct{} // closed when an incoming call goes to the router
	since   time.Time     // when the call started

	mu    sync.Mutex
	state int
	cause int // the Q.850 cause of the end
	ended bool
}

// newCall makes the call of a modem.
func (m *modem) newCall(state int, number string) *call {
	k := &call{
		m: m, state: state, number: number,
		id:      fmt.Sprintf("gsm-%s-%d", m.cfg.Name, time.Now().UnixNano()),
		since:   time.Now(),
		done:    make(chan struct{}),
		ans:     make(chan struct{}),
		started: make(chan struct{}),
	}
	k.audio = newAudio(m.format, k.done, m.dtmf)
	return k
}

// ring handles RING and +CLIP. The first RING of a free modem makes an
// incoming call; it goes to the router after clipWait, so that +CLIP
// can give the number first.
//
//   - number: the number of +CLIP, or "" for RING.
func (m *modem) ring(ctx context.Context, number string) {
	m.mu.Lock()
	k := m.call
	if k == nil {
		k = m.newCall(ringing, number)
		m.call = k
		m.mu.Unlock()
		go m.incoming(ctx, k)
		return
	}
	m.mu.Unlock()
	k.mu.Lock()
	if k.state == ringing && number != "" {
		k.number = number
	}
	k.mu.Unlock()
}

// incoming routes an incoming call.
func (m *modem) incoming(ctx context.Context, k *call) {
	sleep(ctx, clipWait)
	ctx2, r := m.c.routing()
	if r == nil || ctx2 == nil || m.cfg.Audio == "" {
		m.hangup(ctx, k, 21) // no calls on this modem: reject
		return
	}
	k.mu.Lock()
	number := k.number
	k.mu.Unlock()
	in := &inCall{leg: leg{k: k}, caller: guard.Caller{User: number, Trunk: m.cfg.Name, Context: m.cfg.Context}}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-k.done:
			cancel()
		case <-cctx.Done():
		}
	}()
	close(k.started)
	m.log.Info("gsm: incoming call", "id", k.id, "from", number)
	err := r.Route(cctx, in, m.cfg.Exten)
	cause := 16
	if err != nil && !errors.Is(err, context.Canceled) {
		m.log.Info("gsm: call ended", "id", k.id, "err", err)
		var de *module.DialError
		cause = 41
		if errors.As(err, &de) {
			cause = de.Cause
		}
	}
	in.Hangup(context.Background(), cause)
}

// dial makes an outgoing call and waits for the answer.
func (m *modem) dial(ctx context.Context, num string) (module.Leg, error) {
	m.mu.Lock()
	if m.port == nil || m.call != nil {
		m.mu.Unlock()
		return nil, &module.DialError{Cause: 34, Text: "the modem is busy or down"}
	}
	k := m.newCall(dialing, num)
	m.call = k
	m.mu.Unlock()
	m.cmds(ctx, m.prof.before)
	if _, err := m.cmd(ctx, "ATD"+num+";", 30*time.Second); err != nil {
		cause := 38 // network out of order
		var ae *at.Error
		if errors.As(err, &ae) {
			cause = resultCause(ae.Result)
		}
		m.endCall(cause)
		return nil, &module.DialError{Cause: cause, Text: err.Error()}
	}
	signal(m.poke)
	m.log.Info("gsm: outgoing call", "id", k.id, "to", num)
	select {
	case <-k.ans:
		return &leg{k: k}, nil
	case <-k.done:
		cause := k.endCause()
		return nil, &module.DialError{Cause: cause, Text: fmt.Sprintf("call ended, cause %d", cause)}
	case <-ctx.Done():
		m.hangup(context.Background(), k, 16)
		return nil, &module.DialError{Cause: 16, Text: ctx.Err().Error()}
	}
}

// resultCause returns the Q.850 cause of a final result code of ATD.
func resultCause(result string) int {
	switch {
	case result == "BUSY":
		return 17
	case result == "NO ANSWER":
		return 19
	case result == "NO DIALTONE":
		return 38
	case strings.HasPrefix(result, "+CME ERROR:"):
		return 34
	}
	return 16
}

// answer answers an incoming call: ATA, then the audio.
func (m *modem) answer(ctx context.Context, k *call) error {
	k.mu.Lock()
	state := k.state
	k.mu.Unlock()
	if state != ringing {
		return nil
	}
	m.cmds(ctx, m.prof.before)
	if _, err := m.cmd(ctx, "ATA", 20*time.Second); err != nil {
		m.endCall(16)
		return fmt.Errorf("gsm: answer: %w", err)
	}
	return m.activate(ctx, k)
}

// activate starts the audio of an answered call.
func (m *modem) activate(ctx context.Context, k *call) error {
	k.mu.Lock()
	if k.state == active || k.ended {
		k.mu.Unlock()
		return nil
	}
	k.state = active
	k.mu.Unlock()
	m.cmds(ctx, m.prof.active)
	rw, err := m.open(m.cfg.Audio)
	if err != nil {
		m.log.Warn("gsm: audio port", "err", err)
		m.hangup(ctx, k, 47)
		return fmt.Errorf("gsm: audio port: %w", err)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ended { // the far end hung up while the port opened
		rw.Close()
		return errors.New("gsm: the call ended")
	}
	k.audio.start(rw)
	close(k.ans)
	return nil
}

// endCall ends the call of the modem with a cause: the far end hung
// up, or the modem lost the call.
func (m *modem) endCall(cause int) {
	m.mu.Lock()
	k := m.call
	m.call = nil
	m.mu.Unlock()
	if k == nil {
		return
	}
	k.mu.Lock()
	if k.ended {
		k.mu.Unlock()
		return
	}
	k.ended, k.cause = true, cause
	k.mu.Unlock()
	close(k.done)
	k.audio.close()
	// Stop the audio of the modem. A new context: the session can be
	// at its end.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.at() != nil {
		m.cmds(ctx, m.prof.end)
	}
	m.log.Info("gsm: call ended", "id", k.id, "cause", cause)
}

// endCause returns the cause of the end of a call.
func (k *call) endCause() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cause
}

// hangup hangs up the call, if it is still the call of the modem.
func (m *modem) hangup(ctx context.Context, k *call, cause int) {
	m.mu.Lock()
	cur := m.call == k
	m.mu.Unlock()
	if !cur {
		return
	}
	if _, err := m.cmd(ctx, "AT+CHUP", 0); err != nil {
		m.cmd(ctx, "ATH", 0) // modems with no AT+CHUP
	}
	m.endCall(cause)
}

// poll asks the modem for its calls (AT+CLCC) while it has a call:
// each pollDialing while an outgoing call rings, else each pollActive.
// It finds the answer of an outgoing call, and the end of a call when
// the modem sends no URC for it.
func (m *modem) poll(ctx context.Context) {
	t := time.NewTimer(pollActive)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-m.poke:
		case <-ctx.Done():
			return
		}
		next := pollActive
		m.mu.Lock()
		k := m.call
		m.mu.Unlock()
		if k != nil {
			if m.check(ctx, k) == dialing {
				next = pollDialing
			}
		}
		t.Reset(next)
	}
}

// check reads AT+CLCC and changes the state of the call. It returns
// the new state.
func (m *modem) check(ctx context.Context, k *call) int {
	lines, err := m.cmd(ctx, "AT+CLCC", 0)
	k.mu.Lock()
	state := k.state
	k.mu.Unlock()
	if err != nil {
		return state
	}
	stat := -1 // the state of the first voice call; -1 for none
	for _, l := range lines {
		f := at.Field(l)
		if strings.HasPrefix(l, "+CLCC:") && len(f) >= 4 && strings.TrimSpace(f[3]) == "0" {
			fmt.Sscan(strings.TrimSpace(f[2]), &stat)
			break
		}
	}
	switch {
	case stat == -1 && state == dialing && time.Since(k.since) < dialGrace:
		// The modem can list the call a little after ATD.
	case stat == -1:
		select {
		case <-k.started: // a routed incoming call, or an outgoing call
		default:
			if state == ringing {
				return state // the modem does not list it yet
			}
		}
		m.endCall(16)
	case stat == 0 && state == dialing:
		m.activate(ctx, k)
		return active
	}
	return state
}

// dtmf sends a DTMF digit to the far end.
func (m *modem) dtmf(d byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.cmd(ctx, "AT+VTS="+string(d), 0); err != nil {
		m.log.Warn("gsm: DTMF", "err", err)
	}
}

// leg is a call of a modem, incoming or outgoing.
type leg struct {
	k *call
}

// ID returns the modem and the call.
func (l *leg) ID() string { return l.k.id }

// Media returns the audio of the call.
func (l *leg) Media() media.Endpoint { return l.k.audio }

// Ended is closed when the call ends.
func (l *leg) Ended() <-chan struct{} { return l.k.done }

// Hangup ends the call.
func (l *leg) Hangup(ctx context.Context, cause int) error {
	l.k.m.hangup(ctx, l.k, cause)
	return nil
}

// inCall is an incoming call (module.Call).
type inCall struct {
	leg
	caller guard.Caller
}

// Caller returns the calling number, the modem and its context.
func (c *inCall) Caller() guard.Caller { return c.caller }

// Offered returns the G.711 law of the modem.
func (c *inCall) Offered() []media.Format { return []media.Format{c.k.m.format} }

// Ring does nothing: the caller hears the ring tone of the network.
func (c *inCall) Ring(context.Context) error { return nil }

// Answer answers the call.
func (c *inCall) Answer(ctx context.Context) error { return c.k.m.answer(ctx, c.k) }

// SetMode accepts only voice: a GSM voice call does not carry modem or
// fax signals well.
func (c *inCall) SetMode(mode media.Mode) error {
	if mode != media.ModeVoice {
		return errors.New("gsm: a GSM call carries only voice")
	}
	return nil
}

// SetFormat accepts only the law of the modem.
func (c *inCall) SetFormat(f media.Format) error {
	if f.Codec != c.k.m.format.Codec {
		return fmt.Errorf("gsm: the modem uses %v", c.k.m.format.Codec)
	}
	return nil
}

// frameBytes is 20 ms of 8 kHz 16-bit audio.
const frameBytes = 320

// silence is 20 ms of silence, for comfort noise frames.
var silence [frameBytes / 2]int16

// audio is the media endpoint of a call: 16-bit little-endian samples
// on the audio port of the modem, as G.711 frames.
type audio struct {
	format media.Format
	done   <-chan struct{}
	ready  chan struct{} // closed when the port is open
	digit  func(d byte)  // sends DTMF

	rw   io.ReadWriteCloser // set before ready closes
	once sync.Once

	rmu  sync.Mutex // one reader
	rbuf [frameBytes]byte
	pcm  [frameBytes / 2]int16
	ts   uint32
	seq  uint16

	wmu    sync.Mutex // one writer
	wbuf   [frameBytes]byte
	wpcm   []int16
	lastEv uint32 // the timestamp of the last DTMF event sent
	sentEv bool
}

// newAudio makes the endpoint of a call; start gives it the port.
func newAudio(format media.Format, done <-chan struct{}, digit func(byte)) *audio {
	return &audio{format: format, done: done, ready: make(chan struct{}), digit: digit, wpcm: make([]int16, 0, frameBytes/2)}
}

// start gives the open audio port to the endpoint.
func (a *audio) start(rw io.ReadWriteCloser) {
	a.rw = rw
	close(a.ready)
}

// close closes the audio port, if it is open.
func (a *audio) close() {
	a.once.Do(func() {
		select {
		case <-a.ready:
			a.rw.Close()
		default:
		}
	})
}

// Format returns the G.711 format of the modem.
func (a *audio) Format() media.Format { return a.format }

// ReadFrame reads 20 ms of audio. Before the answer it waits.
func (a *audio) ReadFrame(ctx context.Context) (*media.Frame, error) {
	select {
	case <-a.ready:
	case <-a.done:
		return nil, media.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	a.rmu.Lock()
	defer a.rmu.Unlock()
	if _, err := io.ReadFull(a.rw, a.rbuf[:]); err != nil {
		return nil, media.ErrClosed
	}
	for i := range a.pcm {
		a.pcm[i] = int16(binary.LittleEndian.Uint16(a.rbuf[2*i:]))
	}
	f := media.NewFrame(a.format, len(a.pcm))
	g711.EncodeTo(f.Payload, a.pcm[:], a.format.Codec)
	f.Seq, f.Timestamp = a.seq, a.ts
	a.seq++
	a.ts += uint32(len(a.pcm))
	return f, nil
}

// WriteFrame plays a frame to the far end. A DTMF event becomes
// AT+VTS; comfort noise becomes silence. Before the answer it drops the
// frame.
func (a *audio) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	select {
	case <-a.ready:
	case <-a.done:
		return media.ErrClosed
	default:
		return nil
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	switch {
	case f.Event:
		ev, err := media.ParseEvent(f.Payload)
		if err == nil && ev.End && (!a.sentEv || f.Timestamp != a.lastEv) {
			a.sentEv, a.lastEv = true, f.Timestamp
			if d := ev.Digit(); d != 0 {
				go a.digit(d)
			}
		}
		return nil
	case f.CN:
		a.wpcm = append(a.wpcm[:0], silence[:]...)
	default:
		a.wpcm = g711.DecodeTo(a.wpcm[:0], f.Payload, f.Format.Codec)
	}
	for pcm := a.wpcm; len(pcm) > 0; {
		n := min(len(pcm), frameBytes/2)
		for i, s := range pcm[:n] {
			binary.LittleEndian.PutUint16(a.wbuf[2*i:], uint16(s))
		}
		if _, err := a.rw.Write(a.wbuf[:2*n]); err != nil {
			return media.ErrClosed
		}
		pcm = pcm[n:]
	}
	return nil
}
