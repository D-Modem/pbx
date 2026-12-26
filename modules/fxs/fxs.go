// Package fxs is the analog line channel (channel.fxs): phones on the
// FXS ports of DAHDI cards. D-PBX gives each phone the loop current,
// the dial tone, the ring with its cadence, the caller ID (Type I on
// hook and Type II on call waiting), the message waiting indication
// and the hook flash.
package fxs

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/callerid"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/internal/digitmap"
	"github.com/D-Modem/pbx/protocol/dahdi"
)

// Config is the "fxs" object of the configuration file.
type Config struct {
	Lines []LineConfig `json:"lines"`
}

// LineConfig is one analog port and its phone.
type LineConfig struct {
	// Name is a unique name of the line. "fxs:<name>" rings it.
	Name string `json:"name"`
	// Channel is the DAHDI channel number of the port.
	Channel int `json:"channel"`
	// User is the local user (the extension) of the phone, for example
	// "201". "fxs:<user>" rings it, the calls of the phone come from
	// it, and its voicemail lights the lamp. Default: Name.
	User string `json:"user,omitempty"`
	// Context is the dialplan context of the calls of the phone; empty
	// for the default context of users ("local", the "routes" object).
	Context string `json:"context,omitempty"`
	// Law is "ulaw" (the default) or "alaw".
	Law string `json:"law,omitempty"`
	// CallerID is "bell" (Bell 202 FSK, the default with ulaw), "v23"
	// (V.23 FSK, the default with alaw) or "off".
	CallerID string `json:"callerid,omitempty"`
	// CallWaiting lets a second call ring the phone while it has a
	// call: a beep and the caller ID, and the hook flash takes it.
	// Default true.
	CallWaiting *bool `json:"callwaiting,omitempty"`
	// MWI is how the phone shows new voicemail: "fsk" (a data message,
	// the default), "lamp" (the lamp voltage of the card), "both" or
	// "off". With new messages, the dial tone also stutters.
	MWI string `json:"mwi,omitempty"`
	// Cadence is the usual ring: on and off times in ms, in turn.
	// Default [2000, 4000].
	Cadence []int `json:"cadence,omitempty"`
	// DigitMap holds the numbers that start a call at once, as
	// dialplan patterns, for example ["911", "_NXXNXXXXXX"]. Other
	// numbers start after the digit timeout or the "#" key.
	DigitMap []string `json:"digitmap,omitempty"`
	// FirstDigit is the time for the first digit, in seconds; default 15.
	FirstDigit int `json:"firstdigit,omitempty"`
	// NextDigit is the time between two digits, in seconds; default 4.
	NextDigit int `json:"nextdigit,omitempty"`
}

// port is an analog port: *dahdi.FXS, or a fake port in the tests.
type port interface {
	media.Endpoint
	Events() <-chan dahdi.Event
	Hook(op dahdi.HookOp) error
	SetCadence(c []time.Duration) error
	OnHookTransfer(d time.Duration) error
	SetVMWI(n int) error
	Close() error
}

// opener opens the port of a line.
type opener func(cfg LineConfig, ulaw bool, log *slog.Logger) (port, error)

// openDAHDI opens the port of a line with DAHDI.
func openDAHDI(cfg LineConfig, ulaw bool, log *slog.Logger) (port, error) {
	return dahdi.OpenFXS(cfg.Channel, ulaw, log)
}

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.fxs"}

// Channel is the analog line channel driver.
type Channel struct {
	log   *slog.Logger
	open  opener
	lines []*line

	mu     sync.Mutex
	ctx    context.Context // set by Receive; nil before
	router module.Router
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "fxs".
func (*Channel) Scheme() string { return "fxs" }

// New checks the configuration and makes the channel. Receive opens
// the ports.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	return newChannel(cfg, log, openDAHDI)
}

// newChannel makes the channel with an opener of ports.
func newChannel(cfg Config, log *slog.Logger, open opener) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{log: log, open: open}
	names := map[string]bool{}
	for _, lc := range cfg.Lines {
		l, err := c.resolve(lc)
		if err != nil {
			return nil, err
		}
		if names[lc.Name] {
			return nil, fmt.Errorf("fxs: line %q is twice", lc.Name)
		}
		names[lc.Name] = true
		c.lines = append(c.lines, l)
	}
	return c, nil
}

// resolve checks a line configuration and fills in the defaults.
func (c *Channel) resolve(lc LineConfig) (*line, error) {
	bad := func(format string, args ...any) (*line, error) {
		return nil, fmt.Errorf("fxs: line %q: "+format, append([]any{lc.Name}, args...)...)
	}
	if lc.Name == "" || strings.ContainsAny(lc.Name, "@:") {
		return bad("the name must not be empty or have @ or :")
	}
	if lc.Channel < 1 {
		return bad("channel must be the DAHDI number of the port")
	}
	l := &line{cfg: lc, c: c, log: c.log.With("line", lc.Name), user: lc.User, context: lc.Context,
		msgs: make(chan any, 64), quit: make(chan struct{}),
		callWaiting: lc.CallWaiting == nil || *lc.CallWaiting,
		firstDigit:  time.Duration(max(lc.FirstDigit, 0)) * time.Second,
		nextDigit:   time.Duration(max(lc.NextDigit, 0)) * time.Second}
	if l.user == "" {
		l.user = lc.Name
	}
	if l.firstDigit == 0 {
		l.firstDigit = 15 * time.Second
	}
	if l.nextDigit == 0 {
		l.nextDigit = 4 * time.Second
	}
	switch lc.Law {
	case "", "ulaw":
		l.ulaw = true
	case "alaw":
	default:
		return bad("law %q is not ulaw or alaw", lc.Law)
	}
	switch lc.CallerID {
	case "":
		l.fsk = &callerid.Bell202
		if !l.ulaw {
			l.fsk = &callerid.V23
		}
	case "bell":
		l.fsk = &callerid.Bell202
	case "v23":
		l.fsk = &callerid.V23
	case "off":
	default:
		return bad("callerid %q is not bell, v23 or off", lc.CallerID)
	}
	switch lc.MWI {
	case "", "fsk":
		l.mwiFSK = true
	case "lamp":
		l.mwiLamp = true
	case "both":
		l.mwiFSK, l.mwiLamp = true, true
	case "off":
	default:
		return bad("mwi %q is not fsk, lamp, both or off", lc.MWI)
	}
	l.cadence = cadences[""]
	if len(lc.Cadence) > 0 {
		if len(lc.Cadence)%2 != 0 || len(lc.Cadence) > dahdi.MaxCadence {
			return bad("cadence must have pairs of on and off times, at most %d times", dahdi.MaxCadence)
		}
		l.cadence = nil
		for _, ms := range lc.Cadence {
			if ms < 50 || ms > 10000 {
				return bad("cadence time %d ms is not from 50 to 10000", ms)
			}
			l.cadence = append(l.cadence, time.Duration(ms)*time.Millisecond)
		}
	}
	dm, err := digitmap.New(lc.DigitMap)
	if err != nil {
		return bad("%v", err)
	}
	l.digits = dm
	return l, nil
}

// Receive opens the ports and runs the lines until ctx ends. A port
// that does not open is tried again each 10 seconds.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, l := range c.lines {
		wg.Go(func() { l.run(ctx) })
	}
	wg.Wait()
	return nil
}

// routerCtx returns the router and the context of Receive.
func (c *Channel) routerCtx() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// find returns the lines of a target: the line with the name, or the
// lines of the user. The free lines come first.
//
//   - target: "fxs:<name>" or "fxs:<user>".
func (c *Channel) find(target string) []*line {
	id, ok := strings.CutPrefix(target, "fxs:")
	if !ok || id == "" {
		return nil
	}
	for _, l := range c.lines {
		if l.cfg.Name == id {
			return []*line{l}
		}
	}
	var free, busy []*line
	for _, l := range c.lines {
		switch {
		case l.user != id:
		case l.busy.Load():
			busy = append(busy, l)
		default:
			free = append(free, l)
		}
	}
	return append(free, busy...)
}

// Dial rings an analog phone and returns when it answers: "fxs:<name>"
// or "fxs:<user>". A phone with a call gets a call waiting beep, if
// the line permits it; else the call is busy (cause 17).
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	lines := c.find(target)
	if len(lines) == 0 {
		return nil, &module.DialError{Cause: 1, Text: "no fxs line " + target}
	}
	if lctx, _ := c.routerCtx(); lctx == nil {
		return nil, &module.DialError{Cause: 38, Text: "fxs: the lines are not open"}
	}
	return lines[0].dial(ctx, opts)
}

// LocalUser returns the user of a target (module.LocalUsers): the
// user of the line with the name, or the user itself.
func (c *Channel) LocalUser(target string) (string, bool) {
	if lines := c.find(target); len(lines) > 0 {
		return lines[0].user, true
	}
	return "", false
}

// InCall tells if a phone of a user is in use (module.LineState).
func (c *Channel) InCall(user string) bool {
	for _, l := range c.lines {
		if l.user == user && l.busy.Load() {
			return true
		}
	}
	return false
}

// SetMessageWaiting gives the voicemail counts of a user to its lines
// (module.MessageWaiting).
func (c *Channel) SetMessageWaiting(user string, newMsgs, _ int) {
	for _, l := range c.lines {
		if l.user == user {
			l.post(mwiMsg{n: newMsgs})
		}
	}
}
