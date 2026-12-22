// Package ivr has the voice apps: spoken text, voice menus and the
// spoken test lines. The speech comes from the text-to-speech engine
// of the core (module.Speaker), or from WAV files.
//
// The package registers these apps:
//
//   - app.say: says text and digits, then hangs up
//   - app.menu: a voice menu; the keys select a route in a context
//   - app.readback: says the digits that the caller keys (a test line)
package ivr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/prompt"
	"github.com/D-Modem/pbx/tts"
)

func init() {
	module.RegisterApp("app.say", provision(runSay))
	module.RegisterApp("app.menu", provision(runMenu))
	module.RegisterApp("app.readback", provision(runReadback))
}

// voice is what the apps of the package take from the host.
type voice struct {
	speaker module.Speaker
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

// sound returns the source of a text, or of the WAV file in the
// option "sound". Without a speech engine, a text becomes a beep, so
// that a menu still works.
func (v *voice) sound(ctx context.Context, text string, opts options) (tone.Source, error) {
	if path := opts["sound"]; path != "" {
		return loadWAV(path)
	}
	if text == "" {
		return nil, nil
	}
	src, err := prompt.Speak(ctx, v.speaker, text)
	if errors.Is(err, module.ErrNoSpeech) {
		v.log.Warn("ivr: no text-to-speech engine; a beep in place of the text", "text", text)
		return tone.Beep.Source(), nil
	}
	return src, err
}

// loadWAV reads a WAV file as a Source at 8000 Hz.
func loadWAV(path string) (tone.Source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s, rate, err := wav.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return tone.Samples(wav.Resample(s, rate, tts.Rate)), nil
}

// start answers the call and returns its player and key reader. Stop
// the reader when the app returns.
func start(ctx context.Context, call module.Call) (*tone.Player, *dtmf.Reader, error) {
	if err := call.Answer(ctx); err != nil {
		return nil, nil, err
	}
	return tone.NewPlayer(call.Media()), dtmf.NewReader(ctx, call.Media()), nil
}

// runSay is app.say. It answers, says the text, and hangs up.
//
//   - args: the words; "digits:N" says each character of N, for example
//     "digits:${CALLERID}". Options: "repeat=" (default 1) and "sound="
//     for a WAV file in place of the text.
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
	return p.Play(ctx, tone.Silence(500*time.Millisecond), 0)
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
//	    "tries=" (default 3); "sound=" a WAV file in place of the words.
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
