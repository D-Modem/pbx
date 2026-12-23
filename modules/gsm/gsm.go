// Package gsm is the GSM channel (channel.gsm): calls, SMS and USSD
// through USB cellular modems, for example the Quectel EC25 and the
// SIMCom SIM7600. An SMS goes to the phones of local users as a SIP
// MESSAGE; a MESSAGE from a phone to a number goes out as an SMS.
package gsm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/mobile/serial"
)

// Config is the "gsm" object of the configuration file.
type Config struct {
	Modems []ModemConfig `json:"modems"`
}

// ModemConfig is one USB modem with its SIM card.
type ModemConfig struct {
	Name string `json:"name"`
	// Model is the family of the modem: "quectel", "simcom", "huawei"
	// or "generic" (the default).
	Model string `json:"model,omitempty"`
	// AT is the serial port of the AT commands, for example
	// /dev/ttyUSB2.
	AT string `json:"at"`
	// Audio is the serial port of the call audio (8 kHz, 16-bit
	// linear), for example /dev/ttyUSB1. Empty: no calls, only SMS and
	// USSD.
	Audio string `json:"audio,omitempty"`
	// PIN is the PIN of the SIM card. D-PBX sends it one time only, so
	// that a wrong PIN does not lock the SIM card.
	PIN string `json:"pin,omitempty"`
	// Context is the dialplan context of incoming calls; default
	// "incoming".
	Context string `json:"context,omitempty"`
	// Exten is the extension that incoming calls go to in Context;
	// default "s".
	Exten string `json:"exten,omitempty"`
	// Law is the G.711 law of the audio: "ulaw" (the default) or
	// "alaw".
	Law string `json:"law,omitempty"`
	// SMSTo are the targets of incoming SMS, for example ["sip:201"].
	// Empty: D-PBX logs the SMS and deletes it.
	SMSTo []string `json:"sms_to,omitempty"`
	// Senders are the local users that can send SMS and USSD with this
	// modem. Empty: all local users.
	Senders []string `json:"senders,omitempty"`
	// Init are more AT commands to send after the commands of the
	// model, for example `AT+CPMS="ME","ME","ME"`.
	Init []string `json:"init,omitempty"`
}

// opener opens a serial port. Tests give a simulated modem.
type opener func(path string) (io.ReadWriteCloser, error)

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.gsm"}

// Channel is the GSM channel driver.
type Channel struct {
	log    *slog.Logger
	modems []*modem
	texts  module.Texter // gives incoming SMS and USSD answers to users

	mu     sync.Mutex
	ctx    context.Context
	router module.Router
	last   map[string]*modem // the modem that last got an SMS from a number
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "gsm".
func (*Channel) Scheme() string { return "gsm" }

// New checks the configuration and makes the channel. Receive opens
// the modems.
//
//   - texts: sends incoming SMS to the targets of SMSTo; usually the
//     switch.
func New(cfg Config, texts module.Texter, log *slog.Logger) (*Channel, error) {
	return newChannel(cfg, texts, log, serial.Open)
}

// newChannel makes the channel with an opener of serial ports.
func newChannel(cfg Config, texts module.Texter, log *slog.Logger, open opener) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{log: log, texts: texts, last: map[string]*modem{}}
	for _, mc := range cfg.Modems {
		bad := func(format string, args ...any) error {
			return fmt.Errorf("gsm: modem %q: "+format, append([]any{mc.Name}, args...)...)
		}
		switch {
		case mc.Name == "" || strings.ContainsAny(mc.Name, "@: "):
			return nil, fmt.Errorf("gsm: modem name %q is empty or has @, : or a space", mc.Name)
		case mc.AT == "":
			return nil, bad("no at port")
		case slices.ContainsFunc(c.modems, func(m *modem) bool { return m.cfg.Name == mc.Name }):
			return nil, bad("the name is twice")
		}
		if mc.Model == "" {
			mc.Model = "generic"
		}
		prof, ok := profiles[mc.Model]
		if !ok {
			return nil, bad("model %q is not quectel, simcom, huawei or generic", mc.Model)
		}
		format := media.G711u20
		switch mc.Law {
		case "", "ulaw":
		case "alaw":
			format = media.G711a20
		default:
			return nil, bad("law %q is not ulaw or alaw", mc.Law)
		}
		if mc.Context == "" {
			mc.Context = "incoming"
		}
		if mc.Exten == "" {
			mc.Exten = "s"
		}
		c.modems = append(c.modems, newModem(c, mc, prof, format, open))
	}
	return c, nil
}

// Receive opens the modems and takes the incoming calls and SMS until
// ctx ends.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, m := range c.modems {
		wg.Go(func() { m.run(ctx) })
	}
	wg.Wait()
	return nil
}

// routing returns the context and router of Receive, or nil before it.
func (c *Channel) routing() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// parseTarget reads "gsm:number" or "gsm:number@modem".
func parseTarget(target string) (num, name string, ok bool) {
	dest, ok := strings.CutPrefix(target, "gsm:")
	num, name, _ = strings.Cut(dest, "@")
	return num, name, ok && num != ""
}

// pick returns the modem of a target: the named one, or else the first
// one that is up and that accepts.
func (c *Channel) pick(name string, accepts func(*modem) bool) *modem {
	for _, m := range c.modems {
		if name != "" && m.cfg.Name != name {
			continue
		}
		if name != "" || (m.up() && accepts(m)) {
			return m
		}
	}
	return nil
}

// Dial makes an outgoing call: "gsm:number" with the first free modem,
// or "gsm:number@modem".
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	num, name, ok := parseTarget(target)
	if !ok || strings.Trim(num, "+0123456789*#") != "" {
		return nil, &module.DialError{Cause: 28, Text: "invalid target " + target}
	}
	m := c.pick(name, func(m *modem) bool { return m.cfg.Audio != "" && m.idle() })
	switch {
	case m == nil && name != "":
		return nil, &module.DialError{Cause: 3, Text: "no modem " + name}
	case m == nil:
		return nil, &module.DialError{Cause: 34, Text: "no free modem"}
	}
	return m.dial(ctx, num)
}

// SendText sends an SMS, or a USSD request when the number is a code
// such as "*100#" (module.Texter). The answer of a USSD request goes to
// t.ReplyTo.
//
//   - target: "gsm:number" or "gsm:number@modem". With no modem, the
//     modem that last got an SMS from the number sends it, or else the
//     first modem that the sender can use.
//   - t: the message; t.From is the local user who sends it.
func (c *Channel) SendText(ctx context.Context, target string, t module.Text) error {
	num, name, ok := parseTarget(target)
	if !ok {
		return fmt.Errorf("gsm: invalid target %q", target)
	}
	if name == "" {
		c.mu.Lock()
		if m := c.last[num]; m != nil && m.allows(t.From) && m.up() {
			name = m.cfg.Name
		}
		c.mu.Unlock()
	}
	m := c.pick(name, func(m *modem) bool { return m.allows(t.From) })
	switch {
	case m == nil && name != "":
		return fmt.Errorf("%w: no modem %q", module.ErrNoText, name)
	case m == nil:
		return fmt.Errorf("%w: no modem for %s", module.ErrTextForbidden, t.From)
	case !m.allows(t.From):
		return fmt.Errorf("%w: %s on modem %s", module.ErrTextForbidden, t.From, m.cfg.Name)
	}
	if isUSSD(num) {
		return m.ussd(ctx, num, t)
	}
	return m.sendSMS(ctx, num, t.Body)
}

// remember records the modem that got an SMS from a number, for the
// replies.
func (c *Channel) remember(num string, m *modem) {
	c.mu.Lock()
	c.last[num] = m
	c.mu.Unlock()
}

// isUSSD tells if a number is a USSD code: it starts with * or # and
// ends with #, for example "*100#".
func isUSSD(num string) bool {
	return len(num) >= 2 && (num[0] == '*' || num[0] == '#') && num[len(num)-1] == '#'
}

// errDown tells that the AT port of a modem is not open.
var errDown = errors.New("gsm: the modem is not ready")
