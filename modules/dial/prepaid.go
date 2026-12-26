package dial

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/lcr"
	"github.com/D-Modem/pbx/service/pin"
	"github.com/D-Modem/pbx/service/prepaid"
)

// The registry entry of app.prepaid. init sets it, because New refers
// to it.
var prepaidInfo module.Info

func init() {
	prepaidInfo = module.Info{ID: "app.prepaid", New: func() module.Module { return &App{info: prepaidInfo} }}
	module.Register(prepaidInfo)
}

// PrepaidConfig is the "prepaid" object of app.prepaid: the accounts,
// the prices to the callers, and the trunk of the calls.
type PrepaidConfig struct {
	// File is the JSON file of the accounts; default
	// /var/lib/dpbx/prepaid.json.
	File string `json:"file"`
	// Rates are the prices of one minute to the callers, by number
	// prefix. A number with no rate cannot be called.
	Rates []lcr.Rate `json:"rates"`
	// RatesFile is a CSV file of more rates: "prefix,rate[,name]".
	RatesFile string `json:"rates_file"`
	// Minimum and Increment are the billing steps in seconds, as in
	// billing; default 0 and 1.
	Minimum   int `json:"minimum"`
	Increment int `json:"increment"`
	// Connect is a fee for each answered call, in the currency.
	Connect float64 `json:"connect"`
	// Target is the dial target, with {number} for the number, for
	// example "sip:{number}@pstn". Empty: the trunks of the "trunks"
	// object, as app.lcr.
	Target string `json:"target"`
	// Currency and Cents are the spoken names of the money, for
	// example "dollars" and "cents" (the default).
	Currency string `json:"currency"`
	Cents    string `json:"cents"`
	// MaxTalk is the longest call in minutes, also for a free number;
	// default 240.
	MaxTalk int `json:"max_talk"`
}

// DefaultPrepaidFile is the file of the accounts when the configuration
// gives none.
const DefaultPrepaidFile = "/var/lib/dpbx/prepaid.json"

// prepaidState is the state of app.prepaid after Provision.
type prepaidState struct {
	store   *prepaid.Store
	rates   *lcr.Table
	connect int64 // the connect fee in 1/1000 of the currency
}

// provisionPrepaid opens the accounts and reads the rates.
func (a *App) provisionPrepaid() error {
	c := &a.cfg.Prepaid
	c.File = cmp.Or(c.File, DefaultPrepaidFile)
	c.Currency, c.Cents = cmp.Or(c.Currency, "dollars"), cmp.Or(c.Cents, "cents")
	if c.MaxTalk <= 0 {
		c.MaxTalk = 240
	}
	if c.Target == "" && len(a.cfg.Trunks) == 0 {
		return errors.New(`app.prepaid: no "target" and no "trunks"`)
	}
	if c.Target != "" && !strings.Contains(c.Target, "{number}") {
		return fmt.Errorf("app.prepaid: target %q has no {number}", c.Target)
	}
	if len(a.cfg.Trunks) > 0 {
		if err := a.provisionLCR(); err != nil {
			return err
		}
	}
	rates, err := lcr.NewTable(c.Rates, c.RatesFile)
	if err != nil {
		return fmt.Errorf("app.prepaid: %w", err)
	}
	st, err := prepaid.Open(c.File)
	if err != nil {
		return fmt.Errorf("app.prepaid: %w", err)
	}
	a.prepaid = &prepaidState{store: st, rates: rates, connect: int64(c.Connect*1000 + 0.5)}
	return nil
}

// Prepaid returns the accounts of app.prepaid, for the control API;
// nil for the other apps.
func (a *App) Prepaid() *prepaid.Store {
	if a.prepaid == nil {
		return nil
	}
	return a.prepaid.store
}

// The limits of the keys of app.prepaid.
const (
	cardKeys    = 20 // the most digits of a card number or a PIN
	numberKeys  = 32 // the most digits of a number
	cardTries   = 3  // the tries for the card number and the PIN
	prepaidWait = 10 * time.Second
	prepaidNext = 5 * time.Second
)

// prepaidCall is one call of app.prepaid: the keys and the sound of the
// caller.
type prepaidCall struct {
	a     *App
	play  *tone.Player
	keys  *dtmf.Reader
	cfg   *PrepaidConfig
	state *prepaidState
}

// say speaks a text to the caller, or plays a beep with no speech
// engine.
func (p *prepaidCall) say(ctx context.Context, text string) error {
	src, err := prompt.SpeakOrBeep(ctx, p.a.speaker, text, p.a.log)
	if err != nil {
		return err
	}
	return p.play.Play(ctx, src, 0)
}

// ask speaks a text and returns the keys of the answer, up to "#".
func (p *prepaidCall) ask(ctx context.Context, text string, max int) (string, error) {
	src, err := prompt.SpeakOrBeep(ctx, p.a.speaker, text, p.a.log)
	if err != nil {
		return "", err
	}
	got, err := prompt.Ask(ctx, p.play, p.keys, src, prompt.Entry{Max: max, End: '#', Wait: prepaidWait, Between: prepaidNext})
	if errors.Is(err, dtmf.ErrTimeout) {
		return got, nil
	}
	return got, err
}

// account finds the account of the call: the account of the caller, or
// a calling card with its PIN. It returns false after cardTries
// failures.
func (p *prepaidCall) account(ctx context.Context, call module.Call) (prepaid.Account, bool, error) {
	if u := call.Caller().User; call.Caller().Authenticated && u != "" {
		if acct, ok := p.state.store.OfUser(u); ok {
			return acct, true, nil
		}
	}
	for range cardTries {
		id, err := p.ask(ctx, "Enter your card number, then press pound.", cardKeys)
		if err != nil {
			return prepaid.Account{}, false, err
		}
		entry, err := p.ask(ctx, "Enter your PIN, then press pound.", cardKeys)
		if err != nil {
			return prepaid.Account{}, false, err
		}
		// Ask for the PIN also for an unknown card, so that the caller
		// does not learn which cards exist. The lockout is per card.
		acct, ok := p.state.store.Get(id)
		if ok && acct.PIN != "" && pin.Default.Check("card:"+id, module.Credentials{PIN: acct.PIN}, entry, time.Now()) {
			return acct, true, nil
		}
		p.a.log.Warn("app.prepaid: card log-in failed", "card", id, "caller", call.Caller().User)
		if err := p.say(ctx, "The card number or the PIN is not correct."); err != nil {
			return prepaid.Account{}, false, err
		}
	}
	return prepaid.Account{}, false, nil
}

// money returns the spoken text of an amount in 1/1000 of the currency,
// for example "4 dollars and 20 cents".
func (c *PrepaidConfig) money(amount int64) string {
	amount = max(amount, 0)
	whole, cents := amount/1000, amount%1000/10
	return fmt.Sprintf("%d %s and %d %s", whole, c.Currency, cents, c.Cents)
}

// talkTime returns the longest talk time that a balance pays for at a
// rate, after the connect fee. The time is whole billing steps.
//
//   - balance: in 1/1000 of the currency.
//   - rate: the price of one minute in 1/1000000 of the currency.
func (c *PrepaidConfig) talkTime(balance, connect, rate int64) time.Duration {
	limit := time.Duration(c.MaxTalk) * time.Minute
	left := balance - connect
	if left <= 0 {
		return 0
	}
	if rate <= 0 {
		return limit
	}
	// The cost of s seconds in 1/1000 units is s*rate/60000.
	sec := left * 60000 / rate
	if sec < int64(c.Minimum) {
		return 0
	}
	if inc := int64(max(c.Increment, 1)); sec > int64(c.Minimum) {
		sec = int64(c.Minimum) + (sec-int64(c.Minimum))/inc*inc
	}
	return min(time.Duration(sec)*time.Second, limit)
}

// prepaidRun is app.prepaid: a call that a prepaid account pays for.
// The caller of an account of users goes on at once; other callers key
// a card number and a PIN. The caller hears the balance and the talk
// time, and dials the number (or args[0] gives it). The call ends when
// the balance is used, with a beep one minute before. The cost goes
// from the balance at the end.
//
//   - args: args[0] is the number; empty asks the caller. The options
//     of app.dial follow.
func (a *App) prepaidRun(ctx context.Context, call module.Call, args []string) error {
	opts, rest := parseOptions(args, 60*time.Second)
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	p := &prepaidCall{a: a, play: tone.NewPlayer(ep), keys: dtmf.NewReader(ctx, ep), cfg: &a.cfg.Prepaid, state: a.prepaid}
	defer p.keys.Stop() // Stop can run two times

	acct, ok, err := p.account(ctx, call)
	if err != nil || !ok {
		return errors.Join(err, call.Hangup(ctx, causeRejected))
	}
	if !acct.Usable(time.Now()) {
		return errors.Join(p.say(ctx, "Your account has no balance."), call.Hangup(ctx, causeRejected))
	}
	if err := p.say(ctx, "Your balance is "+p.cfg.money(acct.Balance)+"."); err != nil {
		return err
	}
	number := ""
	if len(rest) > 0 {
		number = rest[0]
	}
	if number == "" {
		if number, err = p.ask(ctx, "Enter the number, then press pound.", numberKeys); err != nil {
			return err
		}
	}
	number = strings.TrimPrefix(number, "+")
	rate, ok := a.prepaid.rates.Lookup(number)
	if number == "" || !ok {
		return errors.Join(p.say(ctx, "This number cannot be called."), call.Hangup(ctx, causeNoRoute))
	}
	talk := p.cfg.talkTime(acct.Balance, a.prepaid.connect, rate)
	if talk <= 0 {
		return errors.Join(p.say(ctx, "Your balance is too low for this number."), call.Hangup(ctx, causeRejected))
	}
	if err := p.say(ctx, fmt.Sprintf("You can talk for %d minutes.", int(talk.Minutes()))); err != nil {
		return err
	}
	p.keys.Stop() // the bridge reads the media now
	opts.talk = talk

	targets, err := a.prepaidTargets(number)
	if err != nil {
		return errors.Join(err, call.Hangup(ctx, causeNoRoute))
	}
	cause := causeCongestion
	for _, t := range targets {
		var peer peer
		peer, cause = a.ring(ctx, call, []string{t}, opts)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if peer == nil {
			if finalCause(cause) {
				break
			}
			continue
		}
		start := time.Now()
		err := a.bridge(ctx, call, peer, opts)
		// The bridge ends the call at the limit, some milliseconds late:
		// do not charge that time.
		a.charge(acct.ID, number, rate, min(time.Since(start), talk))
		return err
	}
	return call.Hangup(ctx, cause)
}

// prepaidTargets returns the dial targets of a number: the target of
// the configuration, or the trunks of least-cost routing.
func (a *App) prepaidTargets(number string) ([]string, error) {
	if t := a.cfg.Prepaid.Target; t != "" {
		return []string{strings.ReplaceAll(t, "{number}", number)}, nil
	}
	choices, err := a.plan.Choose(number)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(choices))
	for i, c := range choices {
		out[i] = c.Target
	}
	return out, nil
}

// charge takes the cost of an answered call from an account.
//
//   - id: the account.
//   - number: the number, for the log.
//   - rate: the price of one minute in 1/1000000 of the currency.
//   - talk: the time of the call after the answer.
func (a *App) charge(id, number string, rate int64, talk time.Duration) {
	c := &a.cfg.Prepaid
	cost := module.Tariff{Rate: rate, Minimum: c.Minimum, Increment: c.Increment}.Cost(talk) + a.prepaid.connect
	balance, err := a.prepaid.store.Add(id, -cost)
	if err != nil {
		a.log.Error("app.prepaid: the cost is not taken", "account", id, "cost", cost, "err", err)
		return
	}
	a.log.Info("app.prepaid: call", "account", id, "number", number, "talk", talk.Round(time.Second), "cost", cost, "balance", balance)
}
