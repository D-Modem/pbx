// Package crm connects D-PBX to CRM systems: HubSpot, Salesforce, Zoho
// CRM, Zoho Desk, Pipedrive, Dynamics 365, Odoo, SuiteCRM, vtiger CRM
// and the contacts of Microsoft 365. For an incoming call, it finds
// the contact of the caller, and the call shows the name of the
// contact. At the end of a call with a number outside, it writes the
// call to the CRM, with the contact.
package crm

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
)

// Config is the "crm" object of the configuration file. Set one or more
// connectors.
type Config struct {
	HubSpot    *HubSpotConfig    `json:"hubspot"`
	Salesforce *SalesforceConfig `json:"salesforce"`
	Zoho       *ZohoConfig       `json:"zoho"`
	Microsoft  *MicrosoftConfig  `json:"microsoft365"`
	Pipedrive  *PipedriveConfig  `json:"pipedrive"`
	ZohoDesk   *ZohoDeskConfig   `json:"zoho_desk"`
	Dynamics   *DynamicsConfig   `json:"dynamics365"`
	Odoo       *OdooConfig       `json:"odoo"`
	SuiteCRM   *SuiteCRMConfig   `json:"suitecrm"`
	Vtiger     *VtigerConfig     `json:"vtiger"`
	// NoLog writes no calls to the CRM; only the caller lookup works.
	NoLog bool `json:"no_log"`
	// Timeout is the longest wait for a caller lookup, in
	// milliseconds; default 1500. The caller waits for it.
	Timeout int `json:"timeout"`
	// Cache is the time in minutes that a lookup result stays in
	// memory; default 10.
	Cache int `json:"cache"`
	// Notes attaches the summary, the transcript and the recording
	// link of each call to the contact; nil for none.
	Notes *NotesConfig `json:"notes"`
	// ScreenPop is the address of the page that the user portal opens
	// for a call that rings, with {number}, {id} and {name} in it, for
	// example "https://crm.example.com/search?phone={number}". Empty:
	// the page of the contact in the CRM, if the connector knows it.
	ScreenPop string `json:"screen_pop"`
}

// Contact is a contact of a CRM.
type Contact struct {
	ID      string // the ID in the CRM
	Name    string // the name of the person
	Company string // the company; empty if not known
	Kind    string // the object type in the CRM, for example "Contact" or "Account"
	URL     string // the page of the contact in the CRM; empty if not known
}

// Display returns the caller name of a contact: the name, and the
// company in parentheses.
func (c *Contact) Display() string {
	switch {
	case c.Company == "" || c.Company == c.Name:
		return c.Name
	case c.Name == "":
		return c.Company
	}
	return c.Name + " (" + c.Company + ")"
}

// Call is a call to write to a CRM.
type Call struct {
	ID        string        // the call ID
	Inbound   bool          // true: the number outside called in
	Number    string        // the number outside
	User      string        // the user of D-PBX, for example "201"; empty if not known
	Result    string        // module.DispAnswered and the other dispositions
	Started   time.Time     // the start of the call
	Talk      time.Duration // the time from the answer to the end
	Recording bool          // the call has a recording
}

// Connector is one CRM.
type Connector interface {
	// Name returns the name of the CRM, for the log.
	Name() string
	// Lookup returns the contact that has the phone number; nil if no
	// contact has it.
	Lookup(ctx context.Context, number string) (*Contact, error)
}

// Linker is a Connector that knows the page of a contact in the CRM,
// for the screen pop.
type Linker interface {
	// ContactURL returns the address of the page of a contact; empty
	// if the connector cannot make it.
	ContactURL(c *Contact) string
}

// CallLogger is a Connector that can write calls.
type CallLogger interface {
	// LogCall writes a call. contact is the contact of Call.Number;
	// nil if not known.
	LogCall(ctx context.Context, c Call, contact *Contact) error
}

// CRM looks up callers and writes calls with its connectors. It is safe
// for concurrent use. It implements module.CallRecorder.
type CRM struct {
	conns   []Connector
	log     *slog.Logger
	timeout time.Duration
	ttl     time.Duration
	noLog   bool
	pop     string // Config.ScreenPop
	now     func() time.Time

	mu    sync.Mutex
	cache map[string]cached // by the key of the number

	q       chan func(ctx context.Context) // the jobs of the call log and the notes
	notes   *NotesConfig
	dropped atomic.Int64
	done    chan struct{}
	once    sync.Once
}

// cached is a lookup result; contact is nil for "no contact".
type cached struct {
	contact *Contact
	until   time.Time
}

// New makes the connectors of the configuration and starts the call
// log. Call Close at the end.
func New(cfg Config, log *slog.Logger) (*CRM, error) {
	var conns []Connector
	add := func(c Connector, err error) error {
		if err == nil {
			conns = append(conns, c)
		}
		return err
	}
	var errs []error
	if cfg.HubSpot != nil {
		errs = append(errs, add(newHubSpot(*cfg.HubSpot)))
	}
	if cfg.Salesforce != nil {
		errs = append(errs, add(newSalesforce(*cfg.Salesforce)))
	}
	if cfg.Zoho != nil {
		errs = append(errs, add(newZoho(*cfg.Zoho)))
	}
	if cfg.Microsoft != nil {
		errs = append(errs, add(newMicrosoft(*cfg.Microsoft, log)))
	}
	if cfg.Pipedrive != nil {
		errs = append(errs, add(newPipedrive(*cfg.Pipedrive)))
	}
	if cfg.ZohoDesk != nil {
		errs = append(errs, add(newZohoDesk(*cfg.ZohoDesk)))
	}
	if cfg.Dynamics != nil {
		errs = append(errs, add(newDynamics(*cfg.Dynamics)))
	}
	if cfg.Odoo != nil {
		errs = append(errs, add(newOdoo(*cfg.Odoo)))
	}
	if cfg.SuiteCRM != nil {
		errs = append(errs, add(newSuiteCRM(*cfg.SuiteCRM)))
	}
	if cfg.Vtiger != nil {
		errs = append(errs, add(newVtiger(*cfg.Vtiger)))
	}
	if cfg.Notes != nil {
		n := *cfg.Notes
		errs = append(errs, n.check())
		cfg.Notes = &n
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if len(conns) == 0 && cfg.ScreenPop == "" {
		return nil, errors.New("crm: set at least one connector, for example hubspot or pipedrive, or screen_pop")
	}
	return newCRM(cfg, conns, log), nil
}

// newCRM sets the defaults and starts the call log.
func newCRM(cfg Config, conns []Connector, log *slog.Logger) *CRM {
	c := &CRM{conns: conns, log: log, noLog: cfg.NoLog, now: time.Now, pop: cfg.ScreenPop,
		timeout: 1500 * time.Millisecond, ttl: 10 * time.Minute,
		cache: map[string]cached{}, q: make(chan func(context.Context), 256), done: make(chan struct{}), notes: cfg.Notes}
	if cfg.Timeout > 0 {
		c.timeout = time.Duration(cfg.Timeout) * time.Millisecond
	}
	if cfg.Cache > 0 {
		c.ttl = time.Duration(cfg.Cache) * time.Minute
	}
	go c.run()
	return c
}

// Contact returns the contact of a number from the first connector
// that knows it; nil if none does. A result stays in the cache.
func (c *CRM) Contact(ctx context.Context, number string) *Contact {
	key := Key(number)
	if len(key) < 7 {
		return nil // an extension or no number
	}
	now := c.now()
	c.mu.Lock()
	e, ok := c.cache[key]
	c.mu.Unlock()
	if ok && now.Before(e.until) {
		return e.contact
	}
	var found *Contact
	failed := false
	for _, conn := range c.conns {
		ct, err := conn.Lookup(ctx, number)
		if err != nil {
			c.log.Warn("crm: lookup", "crm", conn.Name(), "err", err)
			failed = true
			continue
		}
		if ct != nil {
			if l, ok := conn.(Linker); ok && ct.URL == "" {
				ct.URL = l.ContactURL(ct)
			}
			found = ct
			break
		}
	}
	if found != nil || !failed {
		c.mu.Lock()
		if len(c.cache) > 10000 {
			clear(c.cache) // a simple limit: the cache fills again
		}
		c.cache[key] = cached{contact: found, until: now.Add(c.ttl)}
		c.mu.Unlock()
	}
	return found
}

// CallerName returns the caller name of a number for an incoming call,
// within the lookup timeout (core.CallerLookup).
func (c *CRM) CallerName(ctx context.Context, number string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if ct := c.Contact(ctx, number); ct != nil && ct.Display() != "" {
		return ct.Display(), true
	}
	return "", false
}

// ScreenPop returns the caller name and the page to open for a call
// from a number that rings a user, within the lookup timeout. The page
// is Config.ScreenPop with the fields filled in, or else the page of
// the contact in the CRM. Both are empty if not known.
func (c *CRM) ScreenPop(ctx context.Context, number string) (name, link string) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ct := c.Contact(ctx, number)
	if ct != nil {
		name, link = ct.Display(), ct.URL
	}
	if c.pop != "" {
		var id, cname string
		if ct != nil {
			id, cname = ct.ID, ct.Name
		}
		link = strings.NewReplacer("{number}", url.QueryEscape(number), "{id}", url.QueryEscape(id), "{name}", url.QueryEscape(cname)).Replace(c.pop)
	}
	return name, link
}

// RecordCall puts a call record in the queue of the call log. It does
// not block: when the queue is full, the record is lost.
func (c *CRM) RecordCall(r module.CallRecord) {
	if c.noLog {
		return
	}
	call, ok := Classify(r)
	if !ok {
		return // a call between users
	}
	c.enqueue(func(ctx context.Context) {
		ct := c.Contact(ctx, call.Number)
		for _, conn := range c.conns {
			if l, ok := conn.(CallLogger); ok {
				if err := l.LogCall(ctx, call, ct); err != nil {
					c.log.Warn("crm: write the call", "crm", conn.Name(), "call", call.ID, "err", err)
				}
			}
		}
	})
}

// enqueue puts a job in the queue. It does not block: when the queue
// is full, the job is lost.
func (c *CRM) enqueue(job func(ctx context.Context)) {
	select {
	case c.q <- job:
	default:
		if n := c.dropped.Add(1); n == 1 || n%100 == 0 {
			c.log.Warn("crm: the queue is full; calls are not written", "lost", n)
		}
	}
}

// run does the jobs of the queue until Close, each with a time limit
// of 30 seconds.
func (c *CRM) run() {
	defer close(c.done)
	for job := range c.q {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		job(ctx)
		cancel()
	}
}

// Close writes the calls in the queue and stops the call log.
func (c *CRM) Close() {
	c.once.Do(func() { close(c.q) })
	<-c.done
}

// Classify makes the Call of a call record. It returns false for a
// call that has no number outside, for example between two users.
//
// An incoming call came from a trunk. An outgoing call came from a user
// and went to a number of 7 digits or more.
func Classify(r module.CallRecord) (Call, bool) {
	c := Call{ID: r.ID, Result: r.Disposition, Started: r.Started, Talk: r.Billable(), Recording: r.Recording != ""}
	switch {
	case r.Trunk != "":
		c.Inbound, c.Number = true, r.Src
		c.User = userOf(r.Peer)
	case r.Authenticated && len(Key(r.Dst)) >= 7:
		c.Number, c.User = r.Dst, r.Src
	default:
		return c, false
	}
	return c, Key(c.Number) != ""
}

// userOf returns the user of a local target, for example "202" of
// "sip:202"; empty for a target with a host (a trunk).
func userOf(peer string) string {
	u, ok := strings.CutPrefix(peer, "sip:")
	if !ok || strings.Contains(u, "@") {
		return ""
	}
	return u
}

// Key returns the last 10 digits of a number, so that "+1 (555)
// 123-4567" and "5551234567" agree. A number with fewer digits gives
// all its digits.
func Key(number string) string {
	d := Digits(number)
	return d[max(0, len(d)-10):]
}

// Digits returns the digits of a number.
func Digits(number string) string {
	b := make([]byte, 0, len(number))
	for i := range len(number) {
		if number[i] >= '0' && number[i] <= '9' {
			b = append(b, number[i])
		}
	}
	return string(b)
}
