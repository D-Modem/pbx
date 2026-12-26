package jump

import (
	"context"
	"errors"
	"strings"

	"github.com/D-Modem/pbx/module"
)

// displayInfo is the registry entry of app.display.
var displayInfo = module.Info{ID: "app.display", New: func() module.Module { return new(Display) }}

func init() { module.Register(displayInfo) }

// Display is app.display: it shows text on the display of the phone of
// the caller, for example an ADSI phone on an analog line, and then
// goes to the next route. It has no configuration.
type Display struct{}

// ModuleInfo returns the registry entry of the module.
func (*Display) ModuleInfo() module.Info { return displayInfo }

// Run shows the text and goes to the next number. A phone that cannot
// show text gets nothing, and the call goes on.
//
//   - args: the lines of text (at most 4 of 20 characters).
//     "next=NUMBER" gives the next route; default: the call ends.
//     "context=NAME" gives the context of the next route; default the
//     context of the caller.
func (*Display) Run(ctx context.Context, call module.Call, args []string) error {
	var lines []string
	var next *module.Goto
	for _, a := range args {
		k, v, _ := strings.Cut(a, "=")
		switch k {
		case "next":
			if next == nil {
				next = &module.Goto{}
			}
			next.Exten = v
		case "context":
			if next == nil {
				next = &module.Goto{}
			}
			next.Context = v
		default:
			lines = append(lines, a)
		}
	}
	if next != nil && next.Exten == "" {
		return errors.New("app.display: context= needs next=")
	}
	if sc, ok := module.As[module.Screen](call); ok && len(lines) > 0 {
		// The text is extra: if it fails, the call goes on.
		sc.ShowText(ctx, lines)
	}
	if next == nil {
		return nil
	}
	return next
}
