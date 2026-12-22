// Package jump is the app.goto module: it sends a call to another
// route of the dialplan, as Goto in Asterisk.
package jump

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.goto", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// App is the goto application. It has no configuration.
type App struct{}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Run returns a *module.Goto, so that the core runs the new route.
//
//   - args: args[0] is the context. args[1], if given, is the number;
//     without it the call keeps the dialled number. An empty context
//     keeps the context.
func (*App) Run(_ context.Context, _ module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New("app.goto: no context")
	}
	g := &module.Goto{Context: args[0]}
	if len(args) > 1 {
		g.Exten = args[1]
	}
	return g
}
