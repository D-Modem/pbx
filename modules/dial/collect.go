package dial

import (
	"context"
	"errors"
	"time"

	"github.com/D-Modem/pbx/media/asr"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// The registry entry of app.collect. init sets it, because New refers
// to it.
var collectInfo module.Info

func init() {
	collectInfo = module.Info{ID: "app.collect", New: func() module.Module { return &App{info: collectInfo} }}
	module.Register(collectInfo)
}

// The texts and the limits of a collect call.
const (
	collectAsk     = "After the tone, say your name."
	collectWait    = "Please wait. We are connecting your collect call."
	collectOffer   = "You have a collect call from"
	collectAccept  = "To accept the charges, press 1. To refuse, hang up."
	collectRefused = "Your collect call was not accepted. Goodbye."
	collectName    = 4 * time.Second // the longest name
	collectAccount = "collect"       // the account code of the call record
)

// collectRun is app.collect: a collect call, as from a payphone. The
// caller says a name. Each target that answers hears the name and must
// press 1 to accept the charges. The call record gets the account code
// "collect", so that billing charges the called number.
//
//   - args: the target and the options of app.dial.
func (a *App) collectRun(ctx context.Context, call module.Call, args []string) error {
	steps, opts, err := a.parse(args)
	if err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	name, err := a.recordName(ctx, call)
	if err != nil {
		return err
	}
	if err := a.sayTo(ctx, call, collectWait); err != nil {
		return err
	}
	opts.confirm, opts.collect, opts.offer = confirmAll, true, name
	peer, cause := a.ring(ctx, call, steps[0], opts)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if peer == nil {
		return errors.Join(a.sayTo(ctx, call, collectRefused), call.Hangup(ctx, cause))
	}
	module.NotesFrom(ctx).SetAccount(collectAccount)
	return a.bridge(ctx, call, peer, opts)
}

// recordName asks the caller for a name and records it. It returns
// the samples at 8000 Hz; nil if the caller said nothing.
func (a *App) recordName(ctx context.Context, call module.Call) ([]int16, error) {
	ep := call.Media()
	keys := dtmf.NewReader(ctx, ep)
	defer keys.Stop()
	if err := a.sayTo(ctx, call, collectAsk); err != nil {
		return nil, err
	}
	if err := tone.NewPlayer(ep).Play(ctx, tone.Beep.Source(), 0); err != nil {
		return nil, err
	}
	name, _, err := prompt.Listen(ctx, keys, ep.Format().Codec, &asr.Detector{Silence: time.Second, NoInput: 3 * time.Second}, collectName)
	return name, err
}

// sayTo speaks a text to the caller, or plays a beep with no speech
// engine.
func (a *App) sayTo(ctx context.Context, call module.Call, text string) error {
	src, err := prompt.SpeakOrBeep(ctx, a.speaker, text, a.log)
	if err != nil {
		return err
	}
	return tone.NewPlayer(call.Media()).Play(ctx, src, 0)
}

// offerText returns the sound that a leg hears before it accepts the
// call: the collect call offer with the name of the caller, or the
// usual question of "confirm".
//
//   - opts: the options of the call; collect and offer select the
//     collect call offer.
func (a *App) offerText(ctx context.Context, opts options) tone.Source {
	text := confirmText
	if opts.collect {
		text = collectAccept
	}
	src, err := prompt.SpeakOrBeep(ctx, a.speaker, text, a.log)
	if err != nil {
		src = tone.Beep.Source()
	}
	if !opts.collect {
		return src
	}
	intro, err := prompt.SpeakOrBeep(ctx, a.speaker, collectOffer, a.log)
	if err != nil {
		return src
	}
	return tone.Concat(intro, tone.Samples(opts.offer), src)
}
