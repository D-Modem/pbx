// Package r2 is the R2 channel (channel.r2): calls on E1 lines with
// channel associated signalling (CAS) and MFC-R2 register signals, on
// DAHDI cards. Each timeslot is a trunk with line signals in its ABCD
// bits; the called number, the calling number and the category go as
// multifrequency tones in the audio.
package r2

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/protocol/r2"
)

// Config is the "r2" object of the configuration file.
type Config struct {
	Spans []SpanConfig `json:"spans"`
}

// SpanConfig is one E1 line.
type SpanConfig struct {
	Name string `json:"name"`
	// Channel is the DAHDI channel number of timeslot 1 of the span.
	Channel int `json:"channel"`
	// Timeslots are the timeslots of the trunks, for example
	// "1-15,17-31" (the default).
	Timeslots string `json:"timeslots,omitempty"`
	// Variant is the R2 variant of the country, for example "MX";
	// default "ITU".
	Variant string `json:"variant,omitempty"`
	// Law is "alaw" (the default) or "ulaw".
	Law string `json:"law,omitempty"`
	// Context is the dialplan context of incoming calls; default
	// "incoming".
	Context string `json:"context,omitempty"`
	// MaxDNIS is the number of digits of the called number; 0 waits
	// for the end signal or for 4 seconds with no digit.
	MaxDNIS int `json:"max_dnis,omitempty"`
	// MaxANI is the most digits of the calling number to ask for;
	// default 10. -1 asks for no calling number.
	MaxANI int `json:"max_ani,omitempty"`
}

// slot is the DAHDI channel of a timeslot (dahdi.CAS).
type slot interface {
	media.Endpoint
	SetBits(abcd byte) error
	Bits() (byte, error)
	Events() <-chan dahdi.Event
	Close() error
}

// opener opens the timeslots of a span.
type opener func(ts int) (slot, error)

// span is one configured line.
type span struct {
	cfg     SpanConfig
	v       *r2.Variant
	ulaw    bool
	context string
	maxANI  int
	open    opener
	slots   []*timeslot
	log     *slog.Logger
}

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.r2"}

// Channel is the R2 channel driver.
type Channel struct {
	log    *slog.Logger
	spans  []*span
	timers r2.Timers

	mu     sync.Mutex
	ctx    context.Context
	router module.Router
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "r2".
func (*Channel) Scheme() string { return "r2" }

// New checks the configuration and makes the channel. Receive opens
// the timeslots.
//
//   - cfg: the configuration.
//   - log: the logger; nil for the default.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	return newChannel(cfg, log, nil)
}

// newChannel makes the channel with the timeslots of the tests, or
// with DAHDI when open is nil.
//
//   - open: gives the opener of each span by name; nil for DAHDI.
func newChannel(cfg Config, log *slog.Logger, open func(name string) opener) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{log: log}
	names := map[string]bool{}
	for _, sc := range cfg.Spans {
		s, err := resolve(sc, log)
		if err != nil {
			return nil, err
		}
		if names[sc.Name] {
			return nil, fmt.Errorf("r2: span %q is twice", sc.Name)
		}
		names[sc.Name] = true
		if open != nil {
			s.open = open(sc.Name)
		}
		c.spans = append(c.spans, s)
	}
	return c, nil
}

// resolve checks a span configuration.
//
//   - sc: the configuration of the span.
//   - log: the logger of the channel.
func resolve(sc SpanConfig, log *slog.Logger) (*span, error) {
	bad := func(format string, args ...any) (*span, error) {
		return nil, fmt.Errorf("r2: span %q: "+format, append([]any{sc.Name}, args...)...)
	}
	if sc.Name == "" {
		return bad("no name")
	}
	v, ok := r2.Lookup(sc.Variant)
	if !ok {
		return bad("variant %q is not one of %s", sc.Variant, strings.Join(r2.Names(), ", "))
	}
	s := &span{cfg: sc, v: v, context: sc.Context, maxANI: sc.MaxANI, log: log.With("span", sc.Name)}
	if s.context == "" {
		s.context = "incoming"
	}
	switch {
	case s.maxANI == 0:
		s.maxANI = 10
	case s.maxANI < 0:
		s.maxANI = 0
	}
	switch sc.Law {
	case "", "alaw":
	case "ulaw":
		s.ulaw = true
	default:
		return bad("law %q is not alaw or ulaw", sc.Law)
	}
	if sc.MaxDNIS < 0 {
		return bad("max_dnis is negative")
	}
	if sc.Channel < 1 {
		return bad("channel must be the DAHDI number of timeslot 1")
	}
	list := sc.Timeslots
	if list == "" {
		list = "1-15,17-31"
	}
	slots, err := parseRanges(list)
	if err != nil {
		return bad("timeslots: %v", err)
	}
	s.open = func(ts int) (slot, error) { return dahdi.OpenCAS(sc.Channel+ts-1, s.ulaw, s.log) }
	for _, n := range slots {
		s.slots = append(s.slots, &timeslot{s: s, n: n, frames: make(chan *media.Frame, 25)})
	}
	return s, nil
}

// parseRanges reads a list of numbers and ranges, for example
// "1-15,17-31".
//
//   - list: the list.
func parseRanges(list string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(list, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(part), "-")
		first, err := strconv.Atoi(a)
		last := first
		if err == nil && isRange {
			last, err = strconv.Atoi(b)
		}
		if err != nil || first < 1 || last > 31 || first > last {
			return nil, fmt.Errorf("%q is not a timeslot or a range", part)
		}
		for n := first; n <= last; n++ {
			out = append(out, n)
		}
	}
	return out, nil
}

// format returns the G.711 format of the span.
func (s *span) format() media.Format {
	if s.ulaw {
		return media.G711u20
	}
	return media.G711a20
}

// Receive opens the timeslots and takes the incoming calls until ctx
// ends.
//
//   - ctx: the life of the channel.
//   - r: routes the incoming calls.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range c.spans {
		for _, ts := range s.slots {
			wg.Go(func() { c.runSlot(ctx, ts) })
		}
	}
	wg.Wait()
	return nil
}

// runSlot opens a timeslot, keeps it open, and takes its incoming
// calls until ctx ends. It opens it again after an error.
//
//   - ctx: the life of the channel.
//   - ts: the timeslot.
func (c *Channel) runSlot(ctx context.Context, ts *timeslot) {
	for ctx.Err() == nil {
		dev, err := ts.s.open(ts.n)
		if err != nil {
			ts.s.log.Warn("r2: timeslot", "timeslot", ts.n, "err", err)
			sleep(ctx, 10*time.Second)
			continue
		}
		ts.serve(ctx, dev, func(ctx context.Context) { c.incoming(ctx, ts) })
		dev.Close()
		sleep(ctx, time.Second)
	}
}

// sleep waits for d or the end of ctx.
//
//   - ctx: ends the wait.
//   - d: the time.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
