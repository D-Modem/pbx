package dial

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// pageInfo is the registry entry of app.page. init sets it.
var pageInfo module.Info

func init() {
	pageInfo = module.Info{ID: "app.page", New: func() module.Module { return &App{info: pageInfo} }}
	module.Register(pageInfo)
}

// pageRing is the default time that a phone has to answer a page.
const pageRing = 5 * time.Second

// pager sends the audio of the caller to the phones that answered.
type pager struct {
	format media.Format // the format of the caller

	mu   sync.Mutex
	legs map[module.Leg]media.Endpoint // the legs, with an endpoint in the format of the caller
}

// add adds a leg that answered.
func (p *pager) add(l module.Leg) {
	p.mu.Lock()
	p.legs[l] = g711.Convert(l.Media(), p.format)
	p.mu.Unlock()
}

// remove removes a leg, and tells how many legs stay.
func (p *pager) remove(l module.Leg) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.legs, l)
	return len(p.legs)
}

// count returns the number of legs.
func (p *pager) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.legs)
}

// send gives a copy of a frame of the caller to each leg.
func (p *pager) send(ctx context.Context, f *media.Frame) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ep := range p.legs {
		c := media.NewFrame(f.Format, len(f.Payload))
		copy(c.Payload, f.Payload)
		c.Seq, c.Timestamp, c.Marker = f.Seq, f.Timestamp, f.Marker
		ep.WriteFrame(ctx, c) // a leg that fails ends by its own read loop
	}
}

// WriteFrame gives a frame to each leg (media.Endpoint), so that a
// tone.Player plays a sound to all the phones of a page.
func (p *pager) WriteFrame(ctx context.Context, f *media.Frame) error {
	p.send(ctx, f)
	f.Release()
	return nil
}

// Format returns the format of the frames of the page.
func (p *pager) Format() media.Format { return p.format }

// ReadFrame waits for the end of ctx: the phones of a page do not
// speak back.
func (p *pager) ReadFrame(ctx context.Context) (*media.Frame, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// pageLegs is the dial side of one page: the phones that ring and
// answer.
type pageLegs struct {
	p        *pager
	n        int           // the number of targets
	answered chan struct{} // closes when the first phone answers
	gone     chan struct{} // gets one value for each phone that ends
	pending  sync.WaitGroup
	wg       sync.WaitGroup
	cancel   context.CancelFunc
}

// dialPage dials all targets at the same time with auto answer. Each
// phone that answers joins the page. Call close to hang up the phones.
//
//   - ring: the time that a phone has to answer.
//   - dopts: the options of the legs.
//   - format: the format of the audio of the page.
func (a *App) dialPage(ctx context.Context, targets []string, ring time.Duration, dopts module.DialOptions, format media.Format) *pageLegs {
	pctx, cancel := context.WithCancel(ctx)
	pl := &pageLegs{p: &pager{format: format, legs: map[module.Leg]media.Endpoint{}}, n: len(targets),
		answered: make(chan struct{}), gone: make(chan struct{}, len(targets)), cancel: cancel}
	dopts.AutoAnswer = true
	var first sync.Once
	for _, t := range targets {
		pl.pending.Add(1)
		pl.wg.Go(func() {
			rctx, stop := context.WithTimeout(pctx, ring)
			leg, err := a.sw.Dial(rctx, t, dopts)
			stop()
			if err != nil {
				pl.pending.Done()
				pl.gone <- struct{}{}
				return
			}
			first.Do(func() { close(pl.answered) }) // before Done, for allDone
			pl.pending.Done()
			pl.p.add(leg)
			// Drop what the phone sends, until it hangs up or the page
			// ends.
			for {
				f, err := leg.Media().ReadFrame(pctx)
				if err != nil {
					break
				}
				f.Release()
			}
			pl.p.remove(leg)
			leg.Hangup(context.WithoutCancel(ctx), 16)
			pl.gone <- struct{}{}
		})
	}
	return pl
}

// waitFirst waits until the first phone answers. It tells false if no
// phone answers or ctx ends.
func (pl *pageLegs) waitFirst(ctx context.Context) bool {
	select {
	case <-pl.answered:
		return true
	case <-allDone(&pl.pending, pl.answered):
	case <-ctx.Done():
	}
	return false
}

// close hangs up the phones and waits for the legs.
func (pl *pageLegs) close() {
	pl.cancel()
	pl.wg.Wait()
}

// broadcast pages a sound: it dials the targets, waits until each
// phone answers or its ring time ends, plays the sound to the phones
// that answered, and hangs up. It tells if a phone answered.
//
//   - caller: the caller of the legs, for the policy.
//   - src: the sound.
func (a *App) broadcast(ctx context.Context, targets []string, ring time.Duration, caller guard.Caller, src tone.Source) bool {
	return a.broadcastCount(ctx, targets, ring, caller, src) > 0
}

// broadcastCount is broadcast; it returns the number of phones that
// answered.
func (a *App) broadcastCount(ctx context.Context, targets []string, ring time.Duration, caller guard.Caller, src tone.Source) int {
	dopts := module.DialOptions{Caller: caller, From: caller.User, Formats: []media.Format{media.G711u20, media.G711a20}, Mode: media.ModeVoice}
	pl := a.dialPage(ctx, targets, ring, dopts, media.G711u20)
	defer pl.close()
	if !pl.waitFirst(ctx) {
		return 0
	}
	pl.pending.Wait() // the phones that answer late hear all of the sound
	n := pl.p.count()
	tone.NewPlayer(pl.p).Play(ctx, src, 0)
	return n
}

// pageArgs are the arguments of app.page.
type pageArgs struct {
	targets []string
	sound   string // a WAV file that the phones hear first; "" for none
	say     string // a text that the phones hear first; "" for none
	valet   bool   // record the page first, then send it
}

// parsePageArgs reads the arguments of app.page that are not options.
func parsePageArgs(rest []string) pageArgs {
	var pa pageArgs
	for _, r := range rest {
		switch {
		case strings.HasPrefix(r, "sound="):
			pa.sound = strings.TrimPrefix(r, "sound=")
		case strings.HasPrefix(r, "say="):
			pa.say = strings.TrimPrefix(r, "say=")
		case r == "valet":
			pa.valet = true
		case strings.Contains(r, ":"):
			pa.targets = append(pa.targets, strings.Split(r, "&")...)
		}
	}
	return pa
}

// intro returns the sound that the phones hear before a page: the WAV
// file, then the text. It returns nil for none.
func (a *App) intro(ctx context.Context, sound, say string) (tone.Source, error) {
	var srcs []tone.Source
	if sound != "" {
		src, err := prompt.LoadWAV(sound)
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, src)
	}
	switch {
	case say != "" && a.speaker == nil:
		srcs = append(srcs, tone.Beep.Source())
	case say != "":
		src, err := prompt.SpeakOrBeep(ctx, a.speaker, say, a.log)
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, src)
	}
	if len(srcs) == 0 {
		return nil, nil
	}
	return tone.Concat(srcs...), nil
}

// page is app.page: one-way paging. It dials all targets at the same
// time and asks each phone to answer at once on its speaker. The
// caller hears a beep when the first phone answers, and then speaks to
// all the phones that answered. The phones do not speak back. The page
// ends when the caller hangs up, or when all phones hang up.
//
//   - args: each argument with a ":" is a target or targets joined
//     with "&", for example "sip:201&sip:202". "ring=seconds" is the
//     time that a phone has to answer (default 5). "sound=file.wav"
//     and "say=text" play to the phones before the caller speaks.
//     "valet" records the page first and sends it after the caller
//     hangs up (valetPage).
func (a *App) page(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, pageRing)
	pa := parsePageArgs(rest)
	if len(pa.targets) == 0 {
		return call.Hangup(ctx, 1)
	}
	intro, err := a.intro(ctx, pa.sound, pa.say)
	if err != nil {
		a.log.Warn("app.page: the sound before the page", "err", err)
	}
	if pa.valet {
		return a.valetPage(ctx, call, pa.targets, opts.ring, intro)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	caller := call.Caller()
	dopts := module.DialOptions{Caller: caller, From: caller.User, Formats: call.Offered(), Mode: media.ModeVoice}
	pl := a.dialPage(ctx, pa.targets, opts.ring, dopts, ep.Format())
	defer pl.close()

	// The phones hear the sound before the page; then the caller hears
	// a beep.
	if !pl.waitFirst(ctx) {
		if ctx.Err() != nil {
			return nil
		}
		return call.Hangup(ctx, causeNoAnswer) // no phone answered
	}
	if intro != nil {
		pl.pending.Wait()
		tone.NewPlayer(pl.p).Play(ctx, intro, 0)
	}
	if err := tone.NewPlayer(ep).Play(ctx, tone.Beep.Source(), 0); err != nil {
		return nil
	}

	// Send the audio of the caller until the caller or all phones hang
	// up.
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := make(chan *media.Frame, 4)
	go func() {
		defer close(frames)
		for {
			f, err := ep.ReadFrame(pctx)
			if err != nil {
				return
			}
			select {
			case frames <- f:
			case <-pctx.Done():
				f.Release()
				return
			}
		}
	}()
	left := pl.n
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return nil // the caller hung up
			}
			if !f.Event && !f.CN {
				pl.p.send(pctx, f)
			}
			f.Release()
		case <-pl.gone:
			if left--; left == 0 {
				return call.Hangup(ctx, 16) // all phones hung up
			}
		}
	}
}

// allDone returns a channel that closes when all dials end with no
// answer. It closes nothing if a phone answered first.
func allDone(pending *sync.WaitGroup, answered <-chan struct{}) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		pending.Wait()
		select {
		case <-answered:
		default:
			close(ch)
		}
	}()
	return ch
}
