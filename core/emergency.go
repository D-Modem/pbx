package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// ContextEmergency is the context name of emergency calls in the call
// table and the call records.
const ContextEmergency = "emergency"

// outsideText is what an outside caller hears when the Outside route
// of the emergency configuration is not set.
const outsideText = "This line cannot call emergency services. Hang up, and dial 9 1 1 from your own phone."

// Emergency is the handling of emergency numbers, for example 911. It
// runs before the context of the call, so that no context, jail or
// screen can stop an emergency call from the site.
type Emergency struct {
	// Numbers are the emergency numbers; empty is "911" and "933" (the
	// test number of most US carriers).
	Numbers []string `json:"numbers"`
	// Prefixes are the outside-line digits that callers can dial first,
	// for example "9" for "9911". Kari's Law asks that 911 works with
	// and without them.
	Prefixes []string `json:"prefixes"`
	// Route sends an emergency call from the site, normally app.dial to
	// the trunk that the carrier gave the 911 service on. It must be set.
	Route Target `json:"route"`
	// Outside is the route of an emergency number dialled from outside.
	// Empty: the caller hears outsideText, and the call ends.
	Outside Target `json:"outside"`
	// Callback is the number that the carrier gets as the caller ID of
	// each user or line, by user. The carrier has the address of each
	// number (an ELIN), which gives the dispatchable location. A user
	// with no entry sends DefaultCallback, then its own number.
	Callback        map[string]string `json:"callback"`
	DefaultCallback string            `json:"default_callback"`
	// Location is the description of the place of each user or line,
	// for example "Lobby, ground floor". The alert gives it.
	Location map[string]string `json:"location"`
	// Notify are the targets that get a text when an emergency call
	// starts, for example "sip:100" (the front desk).
	Notify []string `json:"notify"`
}

// EmergencyAlert tells of an emergency call from the site.
type EmergencyAlert struct {
	Caller   guard.Caller // the caller before D-PBX changed the caller ID
	Number   string       // the dialled number
	Callback string       // the caller ID that went to the carrier
	Location string       // the place of the caller; empty if not known
	Time     time.Time
}

// Text returns the alert as one line for a phone screen.
func (a EmergencyAlert) Text() string {
	where := a.Location
	if where == "" {
		where = "location not set"
	}
	return fmt.Sprintf("EMERGENCY: %s called %s at %s (%s). Callback %s.",
		a.Caller.User, a.Number, a.Time.Format("15:04:05"), where, a.Callback)
}

// Validate checks the configuration before it changes anything.
func (e *Emergency) Validate() error {
	if e.Route.App == "" {
		return errors.New("core: emergency: no route")
	}
	for _, n := range append(slices.Clone(e.Numbers), e.Prefixes...) {
		if n == "" || strings.Trim(n, "0123456789*#+") != "" {
			return fmt.Errorf("core: emergency: %q is not a number", n)
		}
	}
	return nil
}

// emergency is an Emergency that is ready to use.
type emergency struct {
	Emergency
	numbers map[string]string // each number and prefixed number, to the number
	alert   func(EmergencyAlert)
}

// SetEmergency sets the handling of emergency numbers; nil turns it
// off. It loads the apps of the routes. It is safe while calls run.
//
//   - e: the configuration; nil for none.
//   - alert: called in a new goroutine for each emergency call from the
//     site, for example to send the texts of Notify; nil for none.
func (d *Dialplan) SetEmergency(e *Emergency, alert func(EmergencyAlert)) error {
	if e == nil {
		d.emergency.Store(nil)
		return nil
	}
	if err := e.Validate(); err != nil {
		return err
	}
	nums := e.Numbers
	if len(nums) == 0 {
		nums = []string{"911", "933"}
	}
	em := &emergency{Emergency: *e, numbers: map[string]string{}, alert: alert}
	for _, n := range nums {
		em.numbers[n] = n
		for _, p := range e.Prefixes {
			em.numbers[p+n] = n
		}
	}
	if em.Outside.App == "" {
		em.Outside = Target{App: "app.say", Args: []string{outsideText, "repeat=2"}}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, t := range []Target{em.Route, em.Outside} {
		if err := d.loadApp(t.App); err != nil {
			return fmt.Errorf("core: emergency: %w", err)
		}
	}
	d.emergency.Store(em)
	return nil
}

// originOf returns where a caller is. A channel that knows sets
// Origin. Otherwise a trunk or a caller that did not log in is
// outside, and a user that logged in is on the site.
func originOf(c guard.Caller) string {
	switch {
	case c.Origin != "":
		return c.Origin
	case c.Trunk == "" && c.Authenticated:
		return guard.OriginPremises
	default:
		return guard.OriginOutside
	}
}

// routeEmergency runs an emergency call. It returns false if dest is
// not an emergency number.
//
//   - call: the call, after the screen.
//   - dest: the dialled number.
//   - cancel: stops the call (see run).
func (d *Dialplan) routeEmergency(ctx context.Context, call module.Call, dest string, cancel context.CancelFunc) (bool, error) {
	e := d.emergency.Load()
	if e == nil {
		return false, nil
	}
	number, ok := e.numbers[dest]
	if !ok {
		return false, nil
	}
	c := call.Caller()
	if originOf(c) != guard.OriginPremises {
		err := d.run(ctx, call, ContextEmergency, number, e.Outside, cancel)
		return true, errors.Join(fmt.Errorf("core: emergency number %s from outside (%s)", number, c.User), ignoreGoto(err))
	}

	// The carrier gets the callback number, and the call passes the toll
	// fraud policy: a jailed courtesy line did not log in.
	alert := EmergencyAlert{Caller: c, Number: number, Callback: e.callback(c.User), Location: e.Location[c.User], Time: time.Now()}
	as := c
	as.User, as.Authenticated, as.Context = alert.Callback, true, ContextEmergency
	if e.alert != nil {
		go e.alert(alert)
	}
	return true, ignoreGoto(d.run(ctx, &asCaller{Call: call, caller: as}, ContextEmergency, number, e.Route, cancel))
}

// callback returns the caller ID of an emergency call from a user.
func (e *emergency) callback(user string) string {
	if n := e.Callback[user]; n != "" {
		return n
	}
	if e.DefaultCallback != "" {
		return e.DefaultCallback
	}
	return user
}

// ignoreGoto drops a *module.Goto: an emergency route does not jump to
// another context.
func ignoreGoto(err error) error {
	if _, ok := errors.AsType[*module.Goto](err); ok {
		return nil
	}
	return err
}

// EmergencyNumbers returns the numbers that the emergency handling
// takes, with the prefixed forms, in order. It is empty when the
// handling is off.
func (d *Dialplan) EmergencyNumbers() []string {
	e := d.emergency.Load()
	if e == nil {
		return nil
	}
	out := make([]string, 0, len(e.numbers))
	for n := range e.numbers {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
