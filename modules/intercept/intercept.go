// Package intercept is app.intercept: the special information tone
// (SIT) and a message for a call that cannot complete. A number that is
// not in service, a changed number (with the new number), a blocked
// number and a congested route each have their tone, message and
// Q.850 cause. The table of changed numbers is a JSON file that the web
// GUI and the control API change.
package intercept

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of app.intercept. init sets it.
var info module.Info

func init() {
	info = module.Info{ID: "app.intercept", New: func() module.Module { return new(App) }}
	module.Register(info)
}

// DefaultFile is the file of the changed numbers when the configuration
// gives none.
const DefaultFile = "/var/lib/dpbx/changed-numbers.json"

// Kind is one reason of an intercept: its tone, its message and its
// cause.
type Kind struct {
	SIT     string // the code of tone.SITs
	Message string // the text, with {number} and {new}
	Cause   int    // the Q.850 cause of the hangup
}

// Kinds are the intercepts by name. The configuration can change the
// messages.
var Kinds = map[string]Kind{
	"vacant":       {"VC", "The number you have dialed, {number}, is not in service. Please check the number and dial again.", 1},
	"disconnected": {"IC", "The number you have dialed, {number}, has been disconnected.", 1},
	"changed":      {"IC", "The number you have dialed, {number}, has been changed. The new number is {new}.", 22},
	"blocked":      {"IO", "Calls to {number} are not allowed from this phone.", 21},
	"congestion":   {"NC1", "All circuits are busy now. Please try your call again later.", 34},
}

// Config is the configuration of app.intercept.
type Config struct {
	// File is the JSON file of the changed numbers; default
	// DefaultFile.
	File string `json:"file"`
	// Repeat is how many times the caller hears the tone and the
	// message; default 2.
	Repeat int `json:"repeat"`
	// Messages replace the texts of Kinds, by name.
	Messages map[string]string `json:"messages"`
}

// App is app.intercept.
type App struct {
	cfg     Config
	kinds   map[string]Kind
	changes *Changes
	speaker module.Speaker // nil: a beep in place of the message
	log     *slog.Logger
}

// ModuleInfo returns the registry entry of the module.
func (a *App) ModuleInfo() module.Info { return info }

// Provision reads the configuration and the changed numbers.
func (a *App) Provision(host module.Host) error {
	if err := host.Decode(&a.cfg); err != nil {
		return err
	}
	a.cfg.File = cmp.Or(a.cfg.File, DefaultFile)
	if a.cfg.Repeat <= 0 {
		a.cfg.Repeat = 2
	}
	a.kinds = make(map[string]Kind, len(Kinds))
	for name, k := range Kinds {
		a.kinds[name] = k
	}
	for name, text := range a.cfg.Messages {
		k, ok := a.kinds[name]
		if !ok {
			return fmt.Errorf("app.intercept: no intercept %q", name)
		}
		k.Message = text
		a.kinds[name] = k
	}
	var err error
	if a.changes, err = OpenChanges(a.cfg.File); err != nil {
		return fmt.Errorf("app.intercept: %w", err)
	}
	a.speaker, _ = host.(module.Speaker)
	a.log = host.Logger()
	return nil
}

// Changes returns the table of changed numbers, for the web GUI and
// the control API.
func (a *App) Changes() *Changes { return a.changes }

// Run plays the tone and the message of an intercept, then hangs up
// with its cause. A changed number with Connect goes to the new number
// after one message.
//
//   - args: args[0] is a name of Kinds, or "auto": "changed" for a
//     number in the table, else "vacant". args[1] is the number, for
//     example ${EXTEN}.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New("app.intercept: no intercept")
	}
	name, number := args[0], ""
	if len(args) > 1 {
		number = args[1]
	}
	change, changed := a.changes.Get(number, time.Now())
	if name == "auto" {
		name = "vacant"
		if changed {
			name = "changed"
		}
	}
	k, ok := a.kinds[name]
	if !ok {
		return fmt.Errorf("app.intercept: no intercept %q", name)
	}
	if name == "changed" && !changed {
		return fmt.Errorf("app.intercept: %q is not in the changed numbers", number)
	}
	text := strings.NewReplacer("{number}", prompt.Digits(number), "{new}", prompt.Digits(change.New)).Replace(k.Message)
	if err := call.Answer(ctx); err != nil {
		return err
	}
	repeat := a.cfg.Repeat
	if change.Connect && name == "changed" {
		repeat = 1
	}
	if err := a.play(ctx, call, k.SIT, text, repeat); err != nil {
		return err
	}
	if change.Connect && name == "changed" {
		a.log.Info("app.intercept: connect to the new number", "number", number, "new", change.New)
		return &module.Goto{Exten: change.New}
	}
	return call.Hangup(ctx, k.Cause)
}

// play sends the tone and the message to the caller, a number of
// times, with one second of silence after each message.
//
//   - sit: the code of the tone.
//   - text: the message.
//   - repeat: how many times.
func (a *App) play(ctx context.Context, call module.Call, sit, text string, repeat int) error {
	p := tone.NewPlayer(call.Media())
	for range repeat {
		src, err := tone.SIT(sit)
		if err != nil {
			return err
		}
		msg, err := prompt.SpeakOrBeep(ctx, a.speaker, text, a.log)
		if err != nil {
			return err
		}
		if err := p.Play(ctx, tone.Concat(src, msg, tone.Silence(time.Second)), 0); err != nil {
			return err
		}
	}
	return nil
}
