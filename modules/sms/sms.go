// Package sms is the channel.sms driver: SMS through the HTTP APIs of
// SIP trunk providers (Telnyx and Twilio). An SMS from a phone (a SIP
// MESSAGE to a number, with the "text_trunk" of channel.sip) goes out
// through the API of the account. An incoming SMS comes to the webhook
// server of the channel, and goes to the phones of the account as a SIP
// MESSAGE. The channel has no calls.
package sms

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
)

// Config is the "sms" object of the configuration.
type Config struct {
	// Addr is the listen address of the webhook server; default
	// "127.0.0.1:8095". Put a reverse proxy with HTTPS in front of it.
	Addr string `json:"addr"`
	// PublicURL is the address of the webhook server for the provider,
	// with no path, for example "https://pbx.example.com". The
	// Twilio signature covers the full URL.
	PublicURL string    `json:"public_url"`
	Accounts  []Account `json:"accounts"`
}

// Account is one phone number at one provider.
type Account struct {
	// Name is the name in the targets, for example "sms:+15551234@main".
	Name     string `json:"name"`
	Provider string `json:"provider"` // "telnyx" or "twilio"
	Number   string `json:"number"`   // the own number in E.164, for example "+15552230100"
	// APIKey is the Telnyx API key (v2).
	APIKey string `json:"api_key,omitempty"`
	// PublicKey is the Telnyx public key for the webhook signatures,
	// in base64.
	PublicKey string `json:"public_key,omitempty"`
	// Profile is the Telnyx messaging profile ID; empty uses the
	// profile of the number.
	Profile string `json:"messaging_profile_id,omitempty"`
	// AccountSID and AuthToken are the Twilio credentials. AuthToken
	// also checks the webhook signatures.
	AccountSID string `json:"account_sid,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
	// SMSTo are the targets of incoming SMS, for example ["sip:201"].
	// Empty: D-PBX logs the SMS and drops it.
	SMSTo []string `json:"sms_to,omitempty"`
	// Senders are the local users that can send SMS with this account.
	// Empty: all local users.
	Senders []string `json:"senders,omitempty"`
	// API is the base URL of the provider API; empty for the real
	// one. Tests change it.
	API string `json:"api,omitempty"`
}

// Incoming is an SMS that a webhook brings.
type Incoming struct {
	ID   string // the message ID of the provider, for the retries
	From string // the sender in E.164
	To   string // the own number in E.164
	Body string
}

// errIgnore tells that a webhook event is not an incoming SMS, for
// example a delivery report. The answer is 200, so that the provider
// does not send it again.
var errIgnore = errors.New("sms: not an incoming SMS")

// provider is the API of one provider.
type provider interface {
	// send sends one SMS and returns the message ID of the provider.
	send(ctx context.Context, hc *http.Client, to, body string) (string, error)
	// receive checks the signature of a webhook and reads the SMS.
	//
	//   - r: the request; body is its body.
	//   - url: the full public URL of the request.
	//
	// It returns errIgnore for an event that is not an SMS, and a
	// different error for a request that is not valid.
	receive(r *http.Request, body []byte, url string, now time.Time) (Incoming, error)
}

// makers make the provider of an account, by the name in Provider.
var makers = map[string]func(a Account) (provider, error){
	"telnyx": newTelnyx,
	"twilio": newTwilio,
}

// The limits of the channel.
const (
	maxWebhook   = 64 << 10         // the largest webhook body
	maxSMS       = 1600             // the largest SMS that the providers send in one request, in characters
	sendTimeout  = 15 * time.Second // the time of one API request
	deliverTime  = 30 * time.Second // the time to give an incoming SMS to the phones
	rememberIDs  = 256              // the message IDs that the channel keeps, to drop the retries
	defaultAddr  = "127.0.0.1:8095"
	webhookPath  = "/sms/"
	causeNoCalls = 79 // service or option not implemented
)

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.sms"}

// account is an Account with its provider.
type account struct {
	Account
	api provider
}

// Channel is the SMS channel driver.
type Channel struct {
	cfg      Config
	accounts []*account
	texts    module.Texter // gives incoming SMS to the phones
	hc       *http.Client
	log      *slog.Logger
	now      func() time.Time

	mu   sync.Mutex
	seen []string            // the last message IDs, oldest first
	last map[string]*account // the account that last got an SMS from a number, for the replies
}

// New checks the configuration and makes the channel. Receive starts
// the webhook server.
//
//   - texts: gives incoming SMS to the targets of SMSTo; usually the
//     switch.
func New(cfg Config, texts module.Texter, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	if cfg.Addr == "" {
		cfg.Addr = defaultAddr
	}
	cfg.PublicURL = strings.TrimSuffix(cfg.PublicURL, "/")
	c := &Channel{cfg: cfg, texts: texts, log: log, now: time.Now, hc: &http.Client{Timeout: sendTimeout}, last: map[string]*account{}}
	for _, a := range cfg.Accounts {
		bad := func(format string, args ...any) error {
			return fmt.Errorf("sms: account %q: "+format, append([]any{a.Name}, args...)...)
		}
		switch {
		case a.Name == "" || strings.ContainsAny(a.Name, "@:/ "):
			return nil, fmt.Errorf("sms: account name %q is empty or has @, :, / or a space", a.Name)
		case !validNumber(a.Number) || !strings.HasPrefix(a.Number, "+"):
			return nil, bad("number %q is not in E.164, for example +15552230100", a.Number)
		case slices.ContainsFunc(c.accounts, func(x *account) bool { return x.Name == a.Name }):
			return nil, bad("the name is twice")
		}
		mk, ok := makers[a.Provider]
		if !ok {
			return nil, bad("provider %q is not telnyx or twilio", a.Provider)
		}
		api, err := mk(a)
		if err != nil {
			return nil, bad("%v", err)
		}
		c.accounts = append(c.accounts, &account{Account: a, api: api})
	}
	if len(c.accounts) == 0 {
		return nil, errors.New("sms: no accounts")
	}
	return c, nil
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "sms".
func (*Channel) Scheme() string { return "sms" }

// Dial refuses all calls: the channel has only text messages.
func (*Channel) Dial(context.Context, string, module.DialOptions) (module.Leg, error) {
	return nil, &module.DialError{Cause: causeNoCalls, Text: "channel.sms has no calls"}
}

// Receive serves the webhooks until ctx ends.
func (c *Channel) Receive(ctx context.Context, _ module.Router) error {
	l, err := net.Listen("tcp", c.cfg.Addr)
	if err != nil {
		return fmt.Errorf("sms: %w", err)
	}
	return c.serve(ctx, l)
}

// serve serves the webhooks on l until ctx ends.
func (c *Channel) serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: c, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	stop := context.AfterFunc(ctx, func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	})
	defer stop()
	c.log.Info("sms: webhook server ready", "addr", l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ServeHTTP takes one webhook at /sms/<account>. The provider of the
// account checks the signature. The answer is 200 when the request is
// valid, also for a retry and for an event that is not an SMS, so that
// the provider does not send it again.
func (c *Channel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, webhookPath)
	a := c.account(name)
	if !ok || a == nil || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhook))
	if err != nil {
		http.Error(w, "the body is too large", http.StatusRequestEntityTooLarge)
		return
	}
	in, err := a.api.receive(r, body, c.cfg.PublicURL+r.URL.RequestURI(), c.now())
	switch {
	case errors.Is(err, errIgnore):
		w.WriteHeader(http.StatusOK)
		return
	case err != nil:
		c.log.Warn("sms: webhook refused", "account", a.Name, "ip", r.RemoteAddr, "err", err)
		http.Error(w, "the request is not valid", http.StatusForbidden)
		return
	}
	if c.firstTime(in.ID) {
		// The provider waits for the answer only a few seconds: the
		// phones get the SMS after the answer.
		go c.deliver(a, in)
	}
	if a.Provider == "twilio" {
		w.Header().Set("Content-Type", "text/xml")
		io.WriteString(w, "<Response/>") // TwiML: no reply
		return
	}
	w.WriteHeader(http.StatusOK)
}

// firstTime tells if the channel did not see a message ID before. An
// empty ID is always new.
func (c *Channel) firstTime(id string) bool {
	if id == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Contains(c.seen, id) {
		return false
	}
	if len(c.seen) == rememberIDs {
		c.seen = c.seen[1:]
	}
	c.seen = append(c.seen, id)
	return true
}

// deliver gives an incoming SMS to the targets of the account. A reply
// from a phone goes back through the same account.
func (c *Channel) deliver(a *account, in Incoming) {
	c.mu.Lock()
	c.last[in.From] = a
	c.mu.Unlock()
	// A one-key reply goes to the app that waits for an answer from
	// the number, for example a post-call survey.
	if ib, ok := c.texts.(module.Inboxes); ok && module.IsAnswer(in.Body) &&
		ib.TakeText(module.AnswerInbox(in.From), module.Text{From: in.From, To: in.To, Body: in.Body}) {
		c.log.Info("sms: answer to an app", "account", a.Name, "from", in.From)
		return
	}
	if len(a.SMSTo) == 0 || c.texts == nil {
		c.log.Info("sms: SMS with no target", "account", a.Name, "from", in.From, "chars", len([]rune(in.Body)))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), deliverTime)
	defer cancel()
	t := module.Text{From: in.From, To: in.To, Body: in.Body, ReplyTo: "sms:" + in.From + "@" + a.Name}
	took := false
	for i, err := range module.DeliverText(ctx, c.texts, a.SMSTo, t) {
		if err != nil {
			c.log.Warn("sms: SMS not delivered", "account", a.Name, "from", in.From, "target", a.SMSTo[i], "err", err)
		}
		took = took || err == nil
	}
	c.log.Info("sms: SMS", "account", a.Name, "from", in.From, "delivered", took)
}

// SendText sends an SMS (module.Texter).
//
//   - target: "sms:number@account". With no account, the account that
//     last got an SMS from the number sends it, or else the first
//     account that the sender can use.
//   - t: the message; t.From is the local user who sends it.
func (c *Channel) SendText(ctx context.Context, target string, t module.Text) error {
	dest, ok := strings.CutPrefix(target, "sms:")
	num, name, _ := strings.Cut(dest, "@")
	if !ok || !validNumber(num) {
		return fmt.Errorf("%w: %q is not sms:number", module.ErrNoText, target)
	}
	var a *account
	if name != "" {
		if a = c.account(name); a == nil {
			return fmt.Errorf("%w: no account %q", module.ErrNoText, name)
		}
	} else {
		c.mu.Lock()
		a = c.last[num]
		c.mu.Unlock()
		if a == nil || !a.allows(t.From) {
			a = nil
			if i := slices.IndexFunc(c.accounts, func(x *account) bool { return x.allows(t.From) }); i >= 0 {
				a = c.accounts[i]
			}
		}
	}
	if a == nil || !a.allows(t.From) {
		return fmt.Errorf("%w: %s", module.ErrTextForbidden, t.From)
	}
	if n := len([]rune(t.Body)); n == 0 || n > maxSMS {
		return fmt.Errorf("sms: the message has %d characters; the limit is %d", n, maxSMS)
	}
	id, err := a.api.send(ctx, c.hc, num, t.Body)
	c.log.Info("sms: sent", "account", a.Name, "from", t.From, "to", num, "id", id, "err", err)
	return err
}

// account returns the account of a name; nil if none.
func (c *Channel) account(name string) *account {
	for _, a := range c.accounts {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// allows tells if a local user can send with the account.
func (a *account) allows(user string) bool {
	return len(a.Senders) == 0 || slices.Contains(a.Senders, user)
}

// validNumber tells if a number has only an optional "+" and 3 to 15
// digits.
func validNumber(n string) bool {
	d := strings.TrimPrefix(n, "+")
	return len(d) >= 3 && len(d) <= 15 && strings.Trim(d, "0123456789") == ""
}
