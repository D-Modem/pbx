// Package phonectl controls the calls of a desk phone from D-PBX: answer,
// hold, resume and hang up, and a text pop-up on the screen. The CRM
// (through the API or CSTA) and the user portal use it.
//
// Each phone has a method:
//
//   - "uacsta": CSTA XML (ECMA-323) in a SIP INFO, for Yealink, Snom,
//     Grandstream and Fanvil phones with uaCSTA on.
//   - "notify": a SIP NOTIFY with the Event "talk" or "hold", which many
//     phones accept from the PBX. It cannot hang up.
//   - "polycom": an HTTP push of a key press to /push (digest log-in).
//   - "cisco": an HTTP CiscoIPPhoneExecute of a key URI to /CGI/Execute
//     (basic log-in).
//
// The text pop-up is a SIP MESSAGE for all methods.
package phonectl

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The actions on a call.
const (
	Answer = "answer" // answer the ringing call
	Hold   = "hold"   // put the active call on hold
	Resume = "resume" // take the held call back
	Hangup = "hangup" // end the call
)

// Actions are the actions, in the order of the documentation.
var Actions = []string{Answer, Hold, Resume, Hangup}

// ErrNotSupported tells that the method of the phone cannot do the
// action.
var ErrNotSupported = errors.New("phonectl: the phone cannot do this action")

// SIP is what the controller needs from the SIP channel.
type SIP interface {
	// Request sends a request with no dialog to the registered phone of
	// a user: NOTIFY with an Event, or INFO with a body.
	Request(ctx context.Context, user, method, event, contentType string, body []byte) error
	// Text sends a SIP MESSAGE to the phone of a user.
	Text(ctx context.Context, user, text string) error
	// Addr returns the IP address of the registered phone of a user.
	Addr(user string) (string, bool)
}

// PhoneConfig is the control of one phone, or of all the phones.
type PhoneConfig struct {
	// Method is "uacsta", "notify", "polycom" or "cisco"; default
	// "uacsta".
	Method string `json:"method"`
	// User and Password log in to the web server of the phone
	// (polycom, cisco).
	User     string `json:"user"`
	Password string `json:"password"`
	// HTTPS uses https:// to the phone (polycom, cisco).
	HTTPS bool `json:"https"`
	// Keys change the key of an action (polycom, cisco), for example
	// {"hangup": "Key:Soft4"}.
	Keys map[string]string `json:"keys"`
}

// Config is the "phone_control" object of the configuration.
type Config struct {
	// Default is the control of the phones with no entry in Phones.
	Default PhoneConfig `json:"default"`
	// Phones is the control of each phone, by SIP user.
	Phones map[string]PhoneConfig `json:"phones"`
}

// defaultKeys are the keys of each action of the HTTP methods. The keys
// differ between models and firmware, so the configuration can change
// them.
var defaultKeys = map[string]map[string]string{
	"polycom": {Answer: "Key:Handsfree", Hold: "Key:Hold", Resume: "Key:Hold", Hangup: "Key:Handsfree"},
	"cisco":   {Answer: "Key:Speaker", Hold: "Key:Hold", Resume: "Key:Resume", Hangup: "Key:Speaker"},
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if err := c.Default.validate("default"); err != nil {
		return err
	}
	for user, p := range c.Phones {
		if err := p.validate(user); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the control of one phone.
func (p PhoneConfig) validate(who string) error {
	switch p.Method {
	case "", "uacsta", "notify", "polycom", "cisco":
	default:
		return fmt.Errorf("phone_control: %s: method %q is not uacsta, notify, polycom or cisco", who, p.Method)
	}
	for a, k := range p.Keys {
		if !contains(Actions, a) {
			return fmt.Errorf("phone_control: %s: no action %q", who, a)
		}
		if !strings.HasPrefix(k, "Key:") || strings.ContainsAny(k, "<>&\"' ") {
			return fmt.Errorf("phone_control: %s: key %q is not Key:NAME", who, k)
		}
	}
	return nil
}

// contains tells if a list has a value.
func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Control is what the API, the web GUI and the CTI server use: the
// Controller, or a fake in a test.
type Control interface {
	// Do does Answer, Hold, Resume or Hangup on the phone of a user.
	Do(ctx context.Context, user, action string) error
	// Text shows a text on the screen of the phone of a user.
	Text(ctx context.Context, user, text string) error
}

// Controller controls the desk phones.
type Controller struct {
	cfg    Config
	sip    SIP
	client *http.Client
	// port returns the port of the web server of a phone, ":80" or
	// ":443"; the tests change it, because their address has a port.
	port func(https bool) string
}

// New returns a controller of a configuration that passed Validate.
func New(cfg Config, s SIP) *Controller {
	return &Controller{cfg: cfg, sip: s, client: &http.Client{Timeout: 5 * time.Second}, port: webPort}
}

// webPort returns the port of the web server of a phone.
func webPort(https bool) string {
	if https {
		return ":443"
	}
	return ":80"
}

// config returns the control of a phone.
func (c *Controller) config(user string) PhoneConfig {
	p, ok := c.cfg.Phones[user]
	if !ok {
		p = c.cfg.Default
	}
	if p.Method == "" {
		p.Method = "uacsta"
	}
	return p
}

// Do does an action on the call of the phone of a user.
//
//   - user: the SIP user of the phone.
//   - action: Answer, Hold, Resume or Hangup.
func (c *Controller) Do(ctx context.Context, user, action string) error {
	if !contains(Actions, action) {
		return fmt.Errorf("phonectl: no action %q", action)
	}
	p := c.config(user)
	switch p.Method {
	case "uacsta":
		return c.sip.Request(ctx, user, "INFO", "", "application/csta+xml", cstaBody(action, user))
	case "notify":
		ev := map[string]string{Answer: "talk", Resume: "talk", Hold: "hold"}[action]
		if ev == "" {
			return ErrNotSupported
		}
		return c.sip.Request(ctx, user, "NOTIFY", ev, "", nil)
	default:
		return c.push(ctx, user, p, action)
	}
}

// Text shows a text on the screen of the phone of a user.
func (c *Controller) Text(ctx context.Context, user, text string) error {
	return c.sip.Text(ctx, user, text)
}

// cstaNS is the namespace of the uaCSTA messages.
const cstaNS = "http://www.ecma-international.org/standards/ecma-323/csta/ed3"

// cstaBody returns the CSTA XML of an action on the device of a user.
// The phone has one call to act on, so the connection has only the
// device.
func cstaBody(action, user string) []byte {
	n := cstaNames[action]
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<` + n[0] + ` xmlns="` + cstaNS + `"><` + n[1] + `><deviceID>` + html.EscapeString(user) +
		`</deviceID></` + n[1] + `></` + n[0] + `>`)
}

// cstaNames are the service and the parameter of each action.
var cstaNames = map[string][2]string{
	Answer: {"AnswerCall", "callToBeAnswered"},
	Hold:   {"HoldCall", "callToBeHeld"},
	Resume: {"RetrieveCall", "callToBeRetrieved"},
	Hangup: {"ClearConnection", "connectionToBeCleared"},
}

// push presses the key of an action on a Polycom or a Cisco phone
// through its web server.
func (c *Controller) push(ctx context.Context, user string, p PhoneConfig, action string) error {
	ip, ok := c.sip.Addr(user)
	if !ok {
		return fmt.Errorf("phonectl: %s is not registered", user)
	}
	key := p.Keys[action]
	if key == "" {
		key = defaultKeys[p.Method][action]
	}
	scheme := "http"
	if p.HTTPS {
		scheme = "https"
	}
	host := ip + c.port(p.HTTPS)
	if strings.Contains(ip, ":") && c.port(p.HTTPS) != "" {
		host = "[" + ip + "]" + c.port(p.HTTPS) // IPv6
	}
	var req *http.Request
	var err error
	if p.Method == "polycom" {
		body := `<PolycomIPPhone><Data priority="Critical">` + key + `</Data></PolycomIPPhone>`
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, scheme+"://"+host+"/push", strings.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-com-polycom-spipx")
		}
	} else {
		form := url.Values{"XML": {`<CiscoIPPhoneExecute><ExecuteItem Priority="0" URL="` + key + `"/></CiscoIPPhoneExecute>`}}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, scheme+"://"+host+"/CGI/Execute", strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetBasicAuth(p.User, p.Password)
		}
	}
	if err != nil {
		return err
	}
	res, err := doDigest(c.client, req, p.User, p.Password)
	if err != nil {
		return fmt.Errorf("phonectl: %s: %w", user, err)
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("phonectl: %s: %s", user, res.Status)
	}
	return nil
}
