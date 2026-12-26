// Package ivr has the voice apps: spoken text, voice menus and the
// spoken test lines. The speech comes from the text-to-speech engine
// of the core (module.Speaker), or from WAV files.
//
// The package registers these apps:
//
//   - app.say: says text and digits, then hangs up
//   - app.menu: a voice menu; the keys select a route in a context
//   - app.readback: says the digits that the caller keys (a test line)
//   - app.directory: dial by name from the company phonebook
package ivr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

func init() {
	module.RegisterApp("app.say", provision(runSay))
	module.RegisterApp("app.menu", provision(runMenu))
	module.RegisterApp("app.readback", provision(runReadback))
	module.RegisterApp("app.directory", provision(runDirectory))
}

// voice is what the apps of the package take from the host.
type voice struct {
	speaker module.Speaker
	prompts module.Prompts   // nil if the host has no recorded prompts
	book    module.Phonebook // nil if the host has no phonebook
	log     *slog.Logger
}

// provision makes the run function of an app that speaks.
func provision(run func(v *voice, ctx context.Context, call module.Call, args []string) error) func(module.Host) (module.RunFunc, error) {
	return func(host module.Host) (module.RunFunc, error) {
		sp, ok := host.(module.Speaker)
		if !ok {
			return nil, errors.New("ivr: the host has no speech engine")
		}
		v := &voice{speaker: sp, log: host.Logger()}
		v.prompts, _ = host.(module.Prompts)
		v.book, _ = host.(module.Phonebook)
		return func(ctx context.Context, call module.Call, args []string) error { return run(v, ctx, call, args) }, nil
	}
}

// options are the "key=value" arguments of an app; the other arguments
// are the words.
type options map[string]string

// parseArgs splits the arguments into the text and the options. A word
// "digits:N" says each character of N.
func parseArgs(args []string) (string, options) {
	var words []string
	opts := options{}
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok && !strings.Contains(k, " ") {
			opts[k] = v
			continue
		}
		if d, ok := strings.CutPrefix(a, "digits:"); ok {
			a = prompt.Digits(d)
		}
		words = append(words, a)
	}
	return strings.Join(words, " "), opts
}

// num returns an integer option, or def if it is not set.
func (o options) num(key string, def, lo, hi int) (int, error) {
	v, ok := o[key]
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s=%q is not a number from %d to %d", key, v, lo, hi)
	}
	return n, nil
}

// sound returns the source of a text, of the WAV file in the option
// "sound", or of the recorded prompts in the option "prompt" (in the
// language of the option "lang"). If a prompt is missing, the text is
// said. Without a speech engine, a text becomes a beep.
func (v *voice) sound(ctx context.Context, text string, opts options) (tone.Source, error) {
	if path := opts["sound"]; path != "" {
		return prompt.LoadWAV(path)
	}
	var names []string
	if spec := opts["prompt"]; spec != "" {
		var err error
		if names, err = prompt.Names(spec); err != nil {
			return nil, err
		}
	}
	return prompt.Phrase(ctx, v.prompts, v.speaker, opts["lang"], names, text, v.log)
}

// start answers the call and returns its player and key reader. Stop
// the reader when the app returns.
func start(ctx context.Context, call module.Call) (*tone.Player, *dtmf.Reader, error) {
	if err := call.Answer(ctx); err != nil {
		return nil, nil, err
	}
	return tone.NewPlayer(call.Media()), dtmf.NewReader(ctx, call.Media()), nil
}

// runSay is app.say. It answers and says the text. Then the call goes
// to the route of the option "next", or else it ends.
//
//   - args: the words; "digits:N" says each character of N, for example
//     "digits:${CALLERID}". Options: "repeat=" (default 1), "sound="
//     for a WAV file in place of the text, "prompt=" for recorded
//     prompts in place of the text (prompt.Names), and "lang=" for the
//     language of the prompts. "next=context,number" goes to that
//     route after the text, as app.goto does.
func runSay(v *voice, ctx context.Context, call module.Call, args []string) error {
	text, opts := parseArgs(args)
	repeat, err := opts.num("repeat", 1, 1, 10)
	if err != nil {
		return fmt.Errorf("app.say: %w", err)
	}
	p, keys, err := start(ctx, call)
	if err != nil {
		return err
	}
	defer keys.Stop()
	for range repeat {
		src, err := v.sound(ctx, text, opts)
		if err != nil {
			return err
		}
		if err := p.Play(ctx, tone.Concat(tone.Silence(500*time.Millisecond), src), 0); err != nil {
			return err
		}
	}
	if err := p.Play(ctx, tone.Silence(500*time.Millisecond), 0); err != nil {
		return err
	}
	if next := opts["next"]; next != "" {
		c, e, _ := strings.Cut(next, ",")
		return &module.Goto{Context: c, Exten: e}
	}
	return nil
}

// runMenu is app.menu. It says the prompt and waits for keys. The keys
// go to the route of that number in the menu context. A number with no
// route goes to "i" (invalid). With no keys after the tries, the call
// goes to "t" (timeout). Thus, a menu is a context:
//
//		"main-menu": { "routes": {
//		    "1": { "app": "app.dial", "args": ["sip:201"] },
//		    "i": { "app": "app.say", "args": ["That is not a choice."] },
//		    "t": { "app": "app.hangup" } } }
//
//	  - args: the words of the prompt. Options: "context=" the menu
//	    context (required); "digits=" the most keys (default 1; with
//	    more, "#" ends); "wait=" seconds after the prompt (default 5);
//	    "tries=" (default 3); "sound=" a WAV file in place of the words;
//	    "prompt=" and "lang=" recorded prompts in place of the words.
func runMenu(v *voice, ctx context.Context, call module.Call, args []string) error {
	text, opts := parseArgs(args)
	menu := opts["context"]
	if menu == "" {
		return errors.New("app.menu: no context=")
	}
	digits, err := opts.num("digits", 1, 1, 20)
	if err != nil {
		return fmt.Errorf("app.menu: %w", err)
	}
	wait, err := opts.num("wait", 5, 1, 60)
	if err != nil {
		return fmt.Errorf("app.menu: %w", err)
	}
	tries, err := opts.num("tries", 3, 1, 10)
	if err != nil {
		return fmt.Errorf("app.menu: %w", err)
	}
	entry := prompt.Entry{Max: digits, Wait: time.Duration(wait) * time.Second, Between: 3 * time.Second}
	if digits > 1 {
		entry.End = '#'
	}

	p, keys, err := start(ctx, call)
	if err != nil {
		return err
	}
	defer keys.Stop() // the app of the choice reads the media
	for range tries {
		src, err := v.sound(ctx, text, opts)
		if err != nil {
			return err
		}
		got, err := prompt.Ask(ctx, p, keys, src, entry)
		if errors.Is(err, dtmf.ErrTimeout) || (err == nil && got == "") {
			continue
		}
		if err != nil {
			return err
		}
		return &module.Goto{Context: menu, Exten: got, Fallback: "i"}
	}
	return &module.Goto{Context: menu, Exten: "t"}
}

// runReadback is app.readback, the DTMF readback test line. After the
// beep, the caller keys digits and then "#", and the line says them.
// It repeats until the caller hangs up, or after 3 entries with no
// digits.
//
//   - args: none.
func runReadback(v *voice, ctx context.Context, call module.Call, _ []string) error {
	p, keys, err := start(ctx, call)
	if err != nil {
		return err
	}
	defer keys.Stop()
	entry := prompt.Entry{Max: 30, End: '#', Wait: 10 * time.Second, Between: 10 * time.Second}
	for empty := 0; empty < 3; {
		got, err := prompt.Ask(ctx, p, keys, tone.Beep.Source(), entry)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		if got == "" {
			empty++
			continue
		}
		empty = 0
		src, err := v.sound(ctx, prompt.Digits(got), nil)
		if err != nil {
			return err
		}
		if err := p.Play(ctx, src, 0); err != nil {
			return err
		}
	}
	return call.Hangup(ctx, 16)
}
