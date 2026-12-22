// Package echo is the app.echo module: it sends the audio of a call
// back to the caller. Use it to test the delay and the media path of a
// line, for example from an ATA. In data mode it is a bit-exact loop,
// so a modem can test its own path.
package echo

import (
	"context"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.echo", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// App is the echo application.
type App struct{}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Run answers the call and sends its audio back until the call ends.
//
//   - call: the call to echo.
//   - args: "data" sets the call to data mode. Other arguments are
//     not used.
func (*App) Run(ctx context.Context, call module.Call, args []string) error {
	mode := media.ModeVoice
	if len(args) > 0 && args[0] == "data" {
		mode = media.ModeData
		if err := call.SetMode(mode); err != nil {
			return err
		}
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	return media.Relay(ctx, mode, ep, ep)
}
