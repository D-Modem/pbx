package dial

import (
	"context"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/cn"
	"github.com/D-Modem/pbx/module"
)

// parkInfo is the registry entry of app.park. init sets it.
var parkInfo module.Info

func init() {
	parkInfo = module.Info{ID: "app.park", New: func() module.Module { return &App{info: parkInfo} }}
	module.Register(parkInfo)
}

// parkTime is the default time that a call stays parked.
const parkTime = 5 * time.Minute

// park is app.park: call parking. The number of the route is the
// parking space, for example "701". A call to a free space parks: it
// hears music on hold until another phone dials the same space. A call
// to a space that holds a call connects to that call.
//
// Usually a phone parks a call with a blind transfer to a space.
//
//   - args: options. "time=seconds" is the longest time in the space
//     (default 300); then the parked call ends, or returns with
//     "return" (to the user that parked it) or "return=number". "moh=class"
//     selects the music. A first argument with no "=" is the space; the
//     default is the dialled number.
func (a *App) park(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, 0)
	space := module.Dialled(ctx)
	limit := parkTime
	back, toParker := "", false
	for _, r := range rest {
		switch v, isTime := strings.CutPrefix(r, "time="); {
		case isTime:
			if s, err := strconv.Atoi(v); err == nil && s > 0 {
				limit = time.Duration(s) * time.Second
			}
		case r == "return":
			toParker = true
		case strings.HasPrefix(r, "return="):
			back = strings.TrimPrefix(r, "return=")
		case !strings.Contains(r, "="):
			space = r
		}
	}
	if space == "" {
		return call.Hangup(ctx, 1) // no parking space
	}
	if a.exchange == nil {
		return call.Hangup(ctx, 47) // resource unavailable
	}
	id := "park:" + space

	// A call in the space: connect to it.
	if l, ok := a.exchange.Take(id, ""); ok {
		far := newSide(l.Leg, l.Release)
		call.SetFormat(l.Leg.Media().Format()) // if the caller did not offer it, the bridge converts
		if err := call.Answer(ctx); err != nil {
			far.end(ctx)
			return err
		}
		a.log.Info("dial: unpark", "space", space, "leg", l.Leg.ID(), "by", call.Caller().User)
		return a.connect(ctx, newSide(call, nil), far, opts)
	}

	// A free space: park the call.
	if err := call.Answer(ctx); err != nil {
		return err
	}
	takes := make(chan chan module.Lent)
	done := make(chan struct{})
	defer close(done)
	withdraw := a.exchange.Offer(id, func(string) (module.Lent, bool) {
		r := make(chan module.Lent, 1)
		select {
		case takes <- r:
			return <-r, true
		case <-done:
			return module.Lent{}, false
		}
	})
	defer withdraw()
	a.log.Info("dial: park", "space", space, "leg", call.ID())

	pctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	music := make(chan error, 1)
	go func() { music <- a.hold(pctx, call, opts) }()
	select {
	case r := <-takes:
		stop()
		<-music
		released := make(chan struct{})
		var once sync.Once
		r <- module.Lent{Leg: call, Release: func() { once.Do(func() { close(released) }) }}
		select {
		case <-released:
		case <-ctx.Done(): // the parked caller hung up
		}
		return nil
	case <-music:
		return nil // the media of the parked caller stopped: it hung up
	case <-pctx.Done():
		stop()
		<-music
		if ctx.Err() != nil {
			return nil // the parked caller hung up
		}
		if to := returnTo(call, back, toParker); to != "" {
			a.log.Info("dial: park time over: the call returns", "space", space, "leg", call.ID(), "to", to)
			return &module.Goto{Exten: to}
		}
		a.log.Info("dial: park time over", "space", space, "leg", call.ID())
		return call.Hangup(ctx, 16)
	}
}

// returnTo returns the number that a parked call goes to when its time
// is over (park reversion), or "" to end the call.
//
//   - back: the number of "return=number"; "" for none.
//   - toParker: "return": the user that parked the call. A blind
//     transfer makes that user the caller of the park route. A caller
//     from a trunk is not a user, so the call ends.
func returnTo(call module.Call, back string, toParker bool) string {
	if back != "" {
		return back
	}
	if c := call.Caller(); toParker && c.Authenticated && c.Trunk == "" {
		return c.User
	}
	return ""
}

// hold sends music on hold, or comfort noise with no music, to a call
// each packet time until ctx ends or the call stops.
func (a *App) hold(ctx context.Context, call module.Call, opts options) error {
	ep := call.Media()
	format := ep.Format()
	n := format.Samples()
	if n <= 0 || n > media.MaxPayload {
		<-ctx.Done() // not a codec of samples: silence
		return nil
	}
	noise := cn.NewGenerator(cn.DefaultLevel, rand.Uint64())
	var src cn.Source = noise
	if a.music != nil && opts.moh {
		if m, ok := a.music.MusicOnHold(opts.class); ok {
			src = m
			defer m.Close()
		}
	}
	tick := time.NewTicker(format.Ptime)
	defer tick.Stop()
	var seq uint16
	var ts uint32
	for {
		f := media.NewFrame(format, n)
		if !src.Fill(format.Codec, f.Payload) {
			noise.Fill(format.Codec, f.Payload) // the music cannot make this codec
		}
		f.Seq, f.Timestamp = seq, ts
		seq++
		ts += uint32(n)
		if err := ep.WriteFrame(ctx, f); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
