package mgcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/mgcp"
)

// The requests of a line: the events that D-PBX asks the gateway to
// notify, and the signals that the gateway plays (RFC 3435 section
// 2.3.3). The station sets the request in each state.
const (
	reqIdle     = iota // on hook: notify off hook
	reqDial            // off hook: the dial tone, notify the keys and on hook
	reqCall            // off hook: no signal, notify the keys and on hook
	reqRingback        // the far end rings: the ringback tone
	reqRing            // ring the line, with the caller ID
	reqBusy            // the call ended: the busy tone, notify on hook
	reqReorder         // the call failed: the reorder tone
	reqQuiet           // the call ended: no tone, notify on hook
)

// The requested events of each request.
const (
	eventsOnHook  = "L/hd(N)"
	eventsOffHook = "L/hu(N), L/hf(N), D/[0-9#*](N)"
	eventsDead    = "L/hu(N)"
)

// endpoint is one line of a gateway. Its station has the call logic;
// the endpoint gives the signals of the station as requests to the
// gateway (station.Device).
type endpoint struct {
	c    *Channel
	g    *gateway
	cfg  EndpointConfig
	name string // the full endpoint name
	st   *station.Station
	mwi  atomic.Bool

	mu   sync.Mutex
	kind int    // the current request
	from string // the caller ID signal of reqRing
	gen  int    // counts the requests; the sender sends each new one
	sent int    // the generation that the sender sent last
	kick chan struct{}
	reqs int // the request IDs
}

// newEndpoint makes a line of a gateway.
func (c *Channel) newEndpoint(g *gateway, ec EndpointConfig) *endpoint {
	e := &endpoint{c: c, g: g, cfg: ec, name: ec.Name + "@" + g.cfg.Name, kick: make(chan struct{}, 1)}
	e.st = station.New(c.stationConfig(g, ec), e)
	return e
}

// request sets the request of the line and sends it to the gateway.
//
//   - kind: reqIdle, reqDial and so on.
func (e *endpoint) request(kind int) {
	e.mu.Lock()
	e.kind = kind
	e.gen++
	e.mu.Unlock()
	e.wake()
}

// rearm sends the current request again. After a Notify, the gateway
// waits for a new request before it notifies more events.
func (e *endpoint) rearm() {
	e.mu.Lock()
	e.gen++
	e.mu.Unlock()
	e.wake()
}

// wake tells the sender that a request waits.
func (e *endpoint) wake() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// sender sends the requests of the line until ctx ends. A request that
// comes while one is sent replaces the older ones: the gateway gets the
// last state.
func (e *endpoint) sender(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.kick:
		}
		e.mu.Lock()
		if e.gen == e.sent {
			e.mu.Unlock()
			continue
		}
		e.sent = e.gen
		e.reqs++
		m := e.build(fmt.Sprintf("%X", e.reqs))
		e.mu.Unlock()
		r, err := e.c.send(ctx, e.g, m)
		switch {
		case err != nil:
			e.c.log.Debug("mgcp: request", "endpoint", e.name, "err", err)
		case r.Code >= 300:
			e.c.log.Info("mgcp: request refused", "endpoint", e.name, "code", r.Code, "text", r.Text)
		}
	}
}

// build makes the NotificationRequest of the current request. The lock
// is held.
func (e *endpoint) build(id string) *mgcp.Message {
	events, signals := eventsOffHook, ""
	switch e.kind {
	case reqIdle:
		events = eventsOnHook
		if e.mwi.Load() {
			signals = "L/vmwi(+)"
		} else {
			signals = "L/vmwi(-)"
		}
	case reqDial:
		signals = "L/dl"
	case reqRingback:
		signals = "L/rt"
	case reqRing:
		events, signals = eventsOnHook, "L/rg"
		if e.from != "" {
			signals += ", " + e.from
		}
	case reqBusy:
		events, signals = eventsDead, "L/bz"
	case reqReorder:
		events, signals = eventsDead, "L/ro"
	case reqQuiet:
		events = eventsDead
	}
	m := &mgcp.Message{Verb: mgcp.RQNT, Endpoint: e.name}
	m.Set(mgcp.RequestID, id).Set(mgcp.Requested, events).Set(mgcp.Signals, signals)
	return m
}

// notify gives the events of a Notify to the station, then asks the
// gateway for the next events.
func (e *endpoint) notify(events []mgcp.Event) {
	e.mu.Lock()
	before := e.gen
	e.mu.Unlock()
	for _, ev := range events {
		switch {
		case len(ev.Name) == 1 && strings.Contains("0123456789*#", ev.Name) && (ev.Package == "D" || ev.Package == ""):
			e.st.Digit(ev.Name[0])
		case ev.Name == "hd":
			e.st.OffHook(1)
		case ev.Name == "hu":
			e.st.OnHook()
		}
	}
	e.st.Sync()
	e.mu.Lock()
	same := e.gen == before
	e.mu.Unlock()
	if same {
		e.rearm()
	}
}

// setMWI sets the message waiting signal, and sends it at once if the
// line is idle.
func (e *endpoint) setMWI(on bool) {
	if e.mwi.Swap(on) == on {
		return
	}
	e.mu.Lock()
	idle := e.kind == reqIdle
	e.mu.Unlock()
	if idle {
		e.rearm()
	}
}

// DialTone plays the dial tone.
func (e *endpoint) DialTone(station.Line) { e.request(reqDial) }

// Digits stops the dial tone.
func (e *endpoint) Digits(station.Line) { e.request(reqCall) }

// Proceed keeps the line quiet while the call is routed.
func (e *endpoint) Proceed(station.Line, station.Party, station.Party) { e.request(reqCall) }

// RingOut plays the ringback tone.
func (e *endpoint) RingOut(station.Line) { e.request(reqRingback) }

// Connected stops the tones.
func (e *endpoint) Connected(station.Line) { e.request(reqCall) }

// RingIn rings the line with the caller ID.
func (e *endpoint) RingIn(_ station.Line, from, _ station.Party) {
	e.mu.Lock()
	e.from = callerID(time.Now(), from)
	e.mu.Unlock()
	e.request(reqRing)
}

// Answered stops the ring.
func (e *endpoint) Answered(station.Line) { e.request(reqCall) }

// Dead plays the tone after the end of a call, and waits for on hook.
func (e *endpoint) Dead(_ station.Line, t station.Tone) {
	switch t {
	case station.BusyTone:
		e.request(reqBusy)
	case station.ReorderTone:
		e.request(reqReorder)
	default:
		e.request(reqQuiet)
	}
}

// Idle asks the line for off hook.
func (e *endpoint) Idle(station.Line) { e.request(reqIdle) }

// callerID makes the caller ID signal of the line package (RFC 3660):
// L/ci(time, number, name), with the time as month/day/hour/minute.
func callerID(t time.Time, from station.Party) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < ' ' || strings.ContainsRune(`"(),`, r) {
				return -1
			}
			return r
		}, s)
	}
	return fmt.Sprintf(`L/ci(%02d/%02d/%02d/%02d,"%s","%s")`, int(t.Month()), t.Day(), t.Hour(), t.Minute(),
		clean(from.Number), clean(from.Name))
}
