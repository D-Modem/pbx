package dial

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// spyInfo is the registry entry of app.spy. init sets it.
var spyInfo module.Info

func init() {
	spyInfo = module.Info{ID: "app.spy", New: func() module.Module { return &App{info: spyInfo} }}
	module.Register(spyInfo)
}

// Limits of the audio queues of a supervisor.
const (
	// spyBuffer is the most audio, in samples, that a queue keeps:
	// 120 ms at 8 kHz. Older audio is dropped, so that the delay
	// stays short.
	spyBuffer = 960
	// beepLen is the length of the beep, in samples: 150 ms.
	beepLen = 1200
)

// beep is the tone that the two sides hear when a supervisor joins
// with the option "beep": 1400 Hz at -15 dBm0.
var beep = func() []int16 {
	a := tone.Amplitude(-15)
	s := make([]int16, beepLen)
	for i := range s {
		s[i] = int16(a * math.Sin(2*math.Pi*1400*float64(i)/8000))
	}
	return s
}()

// pcmQueue is a queue of linear samples at 8 kHz, safe for two
// goroutines.
type pcmQueue struct {
	mu    sync.Mutex
	buf   []int16
	limit int // the most samples that the queue keeps; the oldest go first
}

// push adds samples at the end.
func (q *pcmQueue) push(s []int16) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.buf = append(q.buf, s...)
	if over := len(q.buf) - q.limit; over > 0 {
		q.buf = q.buf[:copy(q.buf, q.buf[over:])]
	}
}

// take removes up to len(dst) samples from the start.
//
//   - dst: the samples to add the queue to.
//   - mix: add the samples to dst; false drops them.
func (q *pcmQueue) take(dst []int16, mix bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := min(len(dst), len(q.buf))
	if mix {
		for i, s := range q.buf[:n] {
			dst[i] = addSat(dst[i], s)
		}
	}
	q.buf = q.buf[:copy(q.buf, q.buf[n:])]
}

// clear removes all samples.
func (q *pcmQueue) clear() {
	q.mu.Lock()
	q.buf = q.buf[:0]
	q.mu.Unlock()
}

// addSat adds two samples and clips the result.
func addSat(a, b int16) int16 {
	return int16(max(math.MinInt16, min(math.MaxInt16, int32(a)+int32(b))))
}

// spier is a supervisor on a bridge.
type spier struct {
	req   module.Spy
	side  int // the side of the monitored user: whisper goes to it
	mode  atomic.Int32
	hear  [2]pcmQueue // the audio of each side, for the supervisor
	speak [2]pcmQueue // the audio of the supervisor, for each side
	beep  [2]pcmQueue // the beep, for each side
	log   func(msg string, args ...any)
}

// newSpier makes a supervisor.
//
//   - side: the side of the monitored user.
func newSpier(req module.Spy, side int, log func(string, ...any)) *spier {
	sp := &spier{req: req, side: side, log: log}
	sp.mode.Store(int32(req.Mode))
	for i := range 2 {
		sp.hear[i].limit, sp.speak[i].limit, sp.beep[i].limit = spyBuffer, spyBuffer, beepLen
	}
	return sp
}

// speaksTo tells if a side hears the supervisor in the mode now.
func (sp *spier) speaksTo(side int) bool {
	switch module.SpyMode(sp.mode.Load()) {
	case module.SpyWhisper:
		return side == sp.side
	case module.SpyBarge:
		return true
	}
	return false
}

// run sends the audio of the two sides to the supervisor, and reads
// the audio and the keys of the supervisor, until the supervisor hangs
// up, ctx ends, or done closes.
//
//   - ep: the media of the supervisor.
//   - done: closes when the bridge ends.
func (sp *spier) run(ctx context.Context, ep media.Endpoint, done <-chan struct{}) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listened := make(chan struct{})
	go func() {
		defer close(listened)
		defer cancel() // the supervisor hung up
		sp.listen(ctx, ep)
	}()
	defer func() { <-listened }()

	format := ep.Format()
	n := format.Samples()
	pcm := make([]int16, n)
	tick := time.NewTicker(format.Ptime)
	defer tick.Stop()
	var seq uint16
	var ts uint32
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-tick.C:
		}
		// One frame each packet time: the sum of the two sides.
		clear(pcm)
		sp.hear[0].take(pcm, true)
		sp.hear[1].take(pcm, true)
		f := media.NewFrame(format, n)
		g711.EncodeTo(f.Payload, pcm, format.Codec)
		f.Seq, f.Timestamp = seq, ts
		seq, ts = seq+1, ts+uint32(n)
		if ep.WriteFrame(ctx, f) != nil {
			return
		}
	}
}

// listen reads the supervisor until its media ends. The audio goes to
// the two sides; the keys 4, 5 and 6 change the mode if the request
// lets them.
func (sp *spier) listen(ctx context.Context, ep media.Endpoint) {
	var pcm []int16
	var last uint32 // the timestamp of the last key: an event has more than one end packet
	keyed := false
	for {
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			return
		}
		switch {
		case f.Event:
			e, err := media.ParseEvent(f.Payload)
			if err == nil && e.End && sp.req.Switch && (!keyed || f.Timestamp != last) {
				keyed, last = true, f.Timestamp
				sp.key(e.Digit())
			}
		case !f.CN && f.Format.Codec.IsG711():
			pcm = g711.DecodeTo(pcm[:0], f.Payload, f.Format.Codec)
			sp.speak[0].push(pcm)
			sp.speak[1].push(pcm)
		}
		f.Release()
	}
}

// key changes the mode for a key of the supervisor: 4 listen, 5
// whisper, 6 barge. Other keys do nothing.
func (sp *spier) key(d byte) {
	m, ok := map[byte]module.SpyMode{'4': module.SpyListen, '5': module.SpyWhisper, '6': module.SpyBarge}[d]
	if !ok || module.SpyMode(sp.mode.Swap(int32(m))) == m {
		return
	}
	sp.speak[0].clear()
	sp.speak[1].clear()
	sp.log("dial: monitor mode", "by", sp.req.By, "mode", m.String())
}

// monitor holds the supervisors of a bridge.
type monitor struct {
	mu     sync.Mutex
	spies  atomic.Pointer[[]*spier] // the supervisors that get audio; nil if none
	joined atomic.Int32             // the supervisors that the session accepted
}

// list returns the supervisors that get audio.
func (m *monitor) list() []*spier {
	if p := m.spies.Load(); p != nil {
		return *p
	}
	return nil
}

// add starts the audio of a supervisor.
func (m *monitor) add(sp *spier) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := append(slices.Clone(m.list()), sp)
	m.spies.Store(&l)
}

// remove stops the audio of a supervisor.
func (m *monitor) remove(sp *spier) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := slices.DeleteFunc(slices.Clone(m.list()), func(x *spier) bool { return x == sp })
	if len(l) == 0 {
		m.spies.Store(nil)
		return
	}
	m.spies.Store(&l)
}

// tap returns an endpoint that gives the audio that it reads to the
// supervisors, and adds the audio of the supervisors to the frames
// that it writes. With no supervisor, it only passes the frames.
//
//   - side: the index of the side of ep in the session.
func (m *monitor) tap(ep media.Endpoint, side int) media.Endpoint {
	return &spyTap{Endpoint: ep, m: m, side: side}
}

// spyTap is the endpoint of one side of a monitored bridge. ReadFrame
// and WriteFrame run in different goroutines, so each has a buffer.
type spyTap struct {
	media.Endpoint
	m      *monitor
	side   int
	rd, wr []int16
}

// isAudio tells if a frame has G.711 audio.
func isAudio(f *media.Frame) bool { return !f.Event && !f.CN && f.Format.Codec.IsG711() }

// ReadFrame reads a frame of the side and copies its audio to the
// supervisors.
func (t *spyTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err != nil {
		return f, err
	}
	if spies := t.m.list(); len(spies) > 0 && isAudio(f) {
		t.rd = g711.DecodeTo(t.rd[:0], f.Payload, f.Format.Codec)
		for _, sp := range spies {
			sp.hear[t.side].push(t.rd)
		}
	}
	return f, nil
}

// WriteFrame adds the beep and the voice of the supervisors that speak
// to the side, and sends the frame.
func (t *spyTap) WriteFrame(ctx context.Context, f *media.Frame) error {
	if spies := t.m.list(); len(spies) > 0 && isAudio(f) {
		t.wr = g711.DecodeTo(t.wr[:0], f.Payload, f.Format.Codec)
		for _, sp := range spies {
			sp.beep[t.side].take(t.wr, true)
			// A side that does not hear the supervisor drops its
			// audio, so that the delay stays short.
			sp.speak[t.side].take(t.wr, sp.speaksTo(t.side))
		}
		g711.EncodeTo(f.Payload, t.wr, f.Format.Codec)
	}
	return t.Endpoint.WriteFrame(ctx, f)
}

// spyReq asks a session to accept a supervisor.
type spyReq struct {
	req  module.Spy
	side int
	resp chan *spier // gets the supervisor, or nil if the session refuses
}

// join connects a supervisor to the session (module.Monitor). It runs
// in the app of the supervisor and returns when the supervisor hangs
// up or the bridge ends.
//
//   - side: the side of the monitored user.
func (s *session) join(ctx context.Context, side int, req module.Spy) error {
	r := spyReq{req: req, side: side, resp: make(chan *spier, 1)}
	select {
	case s.spies <- r:
	case <-s.done:
		return module.ErrNotMonitored
	case <-ctx.Done():
		return ctx.Err()
	}
	sp := <-r.resp
	if sp == nil {
		return module.ErrNotMonitored
	}
	defer s.mon.joined.Add(-1)
	if err := req.Call.Answer(ctx); err != nil {
		return err
	}
	if req.Beep {
		sp.beep[0].push(beep)
		sp.beep[1].push(beep)
	}
	s.mon.add(sp)
	defer s.mon.remove(sp)
	defer s.a.log.Info("dial: monitor end", "by", req.By)
	sp.run(ctx, req.Call.Media(), s.done)
	return nil
}

// accept answers a request of a supervisor. It tells if run must start
// again: a bridge with no conversion cannot add the supervisor.
func (s *session) accept(r spyReq) (restart bool) {
	if s.opts.mode == media.ModeData || s.sides[r.side] == nil {
		r.resp <- nil // a supervisor stops a modem
		return false
	}
	s.mon.joined.Add(1)
	s.a.log.Info("dial: monitor", "by", r.req.By, "call", s.sides[r.side].leg.ID(), "mode", r.req.Mode.String())
	r.resp <- newSpier(r.req, r.side, s.a.log.Info)
	return s.native.Load()
}

// userOf returns the user of a side: the phone of a user that logged
// in, or the caller that passed authentication. It is "" for a trunk.
func userOf(sd *side) string {
	if sd.by.User != "" {
		return sd.by.User
	}
	if c, ok := module.As[module.Call](sd.leg); ok {
		if cl := c.Caller(); cl.Authenticated {
			return cl.User
		}
	}
	return ""
}

// spy is app.spy: a supervisor listens to the call of a user, and can
// whisper to the user or speak to the two sides (barge).
//
//   - args: args[0] is the user, for example "${EXTEN:3}". Options:
//     "listen" (the default), "whisper" or "barge" for the first mode;
//     "switch" lets the keys 4, 5 and 6 change the mode; "beep" plays
//     a tone to the two sides when the supervisor joins.
func (a *App) spy(ctx context.Context, call module.Call, args []string) error {
	req := module.Spy{Call: call, By: call.Caller().User}
	target := ""
	for _, arg := range args {
		switch arg {
		case "listen":
			req.Mode = module.SpyListen
		case "whisper":
			req.Mode = module.SpyWhisper
		case "barge":
			req.Mode = module.SpyBarge
		case "switch":
			req.Switch = true
		case "beep":
			req.Beep = true
		default:
			if target == "" {
				target = strings.TrimSpace(arg)
			}
		}
	}
	switch {
	case !call.Caller().Authenticated:
		a.log.Warn("dial: monitor refused: the caller did not log in", "target", target)
		return call.Hangup(ctx, causeRejected)
	case target == "" || a.monitor == nil:
		return call.Hangup(ctx, causeAbsent)
	}
	err := a.monitor.Spy(ctx, target, req)
	if errors.Is(err, module.ErrNotMonitored) {
		return call.Hangup(ctx, causeAbsent)
	}
	if err != nil || ctx.Err() != nil {
		return err
	}
	return call.Hangup(ctx, causeNormal)
}

// Q.850 cause codes of app.spy. causeRejected (21) refuses a caller
// that did not log in.
const (
	causeNormal = 16 // normal clearing: the monitored call ended
	causeAbsent = 20 // subscriber absent: the user has no call
)
