package dial

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/cn"
	"github.com/D-Modem/pbx/module"
)

// bridge answers the call with the codec of the peer and connects the
// two until one side hangs up.
//
//   - call: the incoming call.
//   - p: the peer that answered. bridge releases it at the end.
func (a *App) bridge(ctx context.Context, call module.Call, p peer, opts options) error {
	defer p.end(ctx)
	if err := call.SetFormat(p.Media().Format()); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	near, far := call.Media(), p.Media()
	if opts.mode == media.ModeVoice && opts.cn {
		// Each side hears noise, not dead silence, when the other side
		// sends no audio. Data mode never gets noise: it stops a modem.
		nf, ff := cn.NewFilter(near, cn.DefaultLevel), cn.NewFilter(far, cn.DefaultLevel)
		// When one side holds the call, the other side hears music.
		if a.music != nil && opts.moh {
			for _, f := range []*cn.Filter{nf, ff} {
				if m, ok := a.music.MusicOnHold(opts.class); ok {
					f.SetMusic(m)
					defer m.Close()
				}
			}
		}
		near, far = nf, ff
	}
	err := media.Bridge(ctx, opts.mode, near, far)
	if ctx.Err() != nil {
		return nil // the caller hung up
	}
	if errors.Is(err, media.ErrClosed) || errors.Is(err, context.Canceled) {
		return nil // the far end hung up
	}
	return err
}
