package dial

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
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

// page is app.page: one-way paging. It dials all targets at the same
// time and asks each phone to answer at once on its speaker. The
// caller hears a beep when the first phone answers, and then speaks to
// all the phones that answered. The phones do not speak back. The page
// ends when the caller hangs up, or when all phones hang up.
//
//   - args: each argument with a ":" is a target or targets joined
//     with "&", for example "sip:201&sip:202". "ring=seconds" is the
//     time that a phone has to answer (default 5).
func (a *App) page(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, pageRing)
	var targets []string
	for _, r := range rest {
		if strings.Contains(r, ":") {
			targets = append(targets, strings.Split(r, "&")...)
		}
	}
	if len(targets) == 0 {
		return call.Hangup(ctx, 1)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	p := &pager{format: ep.Format(), legs: map[module.Leg]media.Endpoint{}}

	pctx, cancel := context.WithCancel(ctx)
	caller := call.Caller()
	dopts := module.DialOptions{Caller: caller, From: caller.User, Formats: call.Offered(), Mode: media.ModeVoice, AutoAnswer: true}
	var (
		wg      sync.WaitGroup
		first   sync.Once
		pending sync.WaitGroup // the dials that run
		gone    = make(chan struct{}, len(targets))
	)
	answered := make(chan struct{})
	for _, t := range targets {
		pending.Add(1)
		wg.Go(func() {
			rctx, stop := context.WithTimeout(pctx, opts.ring)
			leg, err := a.sw.Dial(rctx, t, dopts)
			stop()
			if err != nil {
				pending.Done()
				gone <- struct{}{}
				return
			}
			first.Do(func() { close(answered) }) // before Done, for allDone
			pending.Done()
			p.add(leg)
			// Drop what the phone sends, until it hangs up or the page
			// ends.
			for {
				f, err := leg.Media().ReadFrame(pctx)
				if err != nil {
					break
				}
				f.Release()
			}
			p.remove(leg)
			leg.Hangup(context.WithoutCancel(ctx), 16)
			gone <- struct{}{}
		})
	}
	defer func() {
		cancel() // the legs hang up
		wg.Wait()
	}()

	// The caller hears a beep when the first phone answers.
	select {
	case <-answered:
	case <-allDone(&pending, answered):
		return call.Hangup(ctx, causeNoAnswer) // no phone answered
	case <-ctx.Done():
		return nil
	}
	if err := tone.NewPlayer(ep).Play(ctx, tone.Beep.Source(), 0); err != nil {
		return nil
	}

	// Send the audio of the caller until the caller or all phones hang
	// up.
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
	left := len(targets)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return nil // the caller hung up
			}
			if !f.Event && !f.CN {
				p.send(pctx, f)
			}
			f.Release()
		case <-gone:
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
