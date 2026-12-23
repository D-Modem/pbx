package ivr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/module"
)

// maxChoices is the most names that app.directory reads in one list.
// With more matches, the caller keys more letters.
const maxChoices = 8

// The texts of app.directory.
const (
	dirAsk      = "Please enter the first letters of the name, then press pound. Press zero for the operator."
	dirAskLast  = "Please enter the first letters of the last name, then press pound. Press zero for the operator."
	dirNone     = "No name matches."
	dirTooMany  = "%d names match. Please enter more letters."
	dirChoice   = "For %s, press %d."
	dirCalling  = "Calling %s."
	dirOperator = "o" // the route of the operator, as in Asterisk
)

// runDirectory is app.directory: dial by name. The caller keys the
// first letters of a name on the keypad (2 is A, B or C) and then "#".
// One match is called at once. Two to eight matches are read as a
// list; the caller selects one with a key. The call then goes to the
// number of the contact, in the same context or in the option
// "context=". The key 0 goes to the route "o" (the operator).
//
//   - args: options "last" (match the last name only, not each word),
//     "context=" (the context of the numbers), "tries=" (default 3)
//     and "lang=" (the language of the speech).
func runDirectory(v *voice, ctx context.Context, call module.Call, args []string) error {
	_, opts := parseArgs(args)
	last := false
	for _, a := range args {
		last = last || a == "last"
	}
	tries, err := opts.num("tries", 3, 1, 10)
	if err != nil {
		return fmt.Errorf("app.directory: %w", err)
	}
	if v.book == nil {
		return errors.New("app.directory: no phonebook")
	}
	ask := dirAsk
	if last {
		ask = dirAskLast
	}
	p, keys, err := start(ctx, call)
	if err != nil {
		return err
	}
	defer keys.Stop()
	say := func(text string) error {
		src, err := v.sound(ctx, text, opts)
		if err != nil {
			return err
		}
		return p.Play(ctx, src, 0)
	}
	letters := prompt.Entry{Max: 20, End: '#', Wait: 10 * time.Second, Between: 3 * time.Second}
	choice := prompt.Entry{Max: 1, Wait: 5 * time.Second}
	for range tries {
		src, err := v.sound(ctx, ask, opts)
		if err != nil {
			return err
		}
		got, err := prompt.Ask(ctx, p, keys, src, letters)
		if errors.Is(err, dtmf.ErrTimeout) || (err == nil && got == "") {
			continue
		}
		if err != nil {
			return err
		}
		if got == "0" {
			return &module.Goto{Context: opts["context"], Exten: dirOperator}
		}
		matches := v.book.Match(strings.Trim(got, "01*#"), last)
		switch {
		case len(matches) == 0:
			err = say(dirNone)
		case len(matches) > maxChoices:
			err = say(fmt.Sprintf(dirTooMany, len(matches)))
		case len(matches) == 1:
			return v.call(ctx, say, matches[0], opts)
		default:
			var list []string
			for i, c := range matches {
				list = append(list, fmt.Sprintf(dirChoice, c.Name, i+1))
			}
			src, err := v.sound(ctx, strings.Join(list, " "), opts)
			if err != nil {
				return err
			}
			k, err := prompt.Ask(ctx, p, keys, src, choice)
			if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
				return err
			}
			if len(k) == 1 && k[0] >= '1' && int(k[0]-'0') <= len(matches) {
				return v.call(ctx, say, matches[k[0]-'1'], opts)
			}
		}
		if err != nil {
			return err
		}
	}
	return call.Hangup(ctx, 16)
}

// call says the name of a contact and sends the call to its number.
func (v *voice) call(ctx context.Context, say func(string) error, c module.Contact, opts options) error {
	v.log.Info("app.directory: call", "name", c.Name, "number", c.Number)
	if err := say(fmt.Sprintf(dirCalling, c.Name)); err != nil {
		return err
	}
	return &module.Goto{Context: opts["context"], Exten: c.Number}
}
