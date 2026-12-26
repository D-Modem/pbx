// Package isdn is the ISDN channel (channel.isdn): calls on primary
// rate (E1, T1) and basic rate lines of DAHDI cards, as the user side
// or the network side of the line, with the ETSI protocol, QSIG or
// DPNSS (tie lines to another PBX).
package isdn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/protocol/dpnss"
	"github.com/D-Modem/pbx/protocol/isdn/q921"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
)

// Config is the "isdn" object of the configuration file.
type Config struct {
	Spans []SpanConfig `json:"spans"`
}

// SpanConfig is one ISDN line.
type SpanConfig struct {
	Name string `json:"name"`
	// Type is "pri" (the default) or "bri".
	Type string `json:"type,omitempty"`
	// Side is "user" (the default: the line comes from a telephone
	// company) or "network" (D-PBX is the exchange of the line, for
	// example for an old ISDN PBX).
	Side string `json:"side,omitempty"`
	// PTMP asks the network for a TEI on a basic rate line
	// (point-to-multipoint). Only the user side.
	PTMP bool `json:"ptmp,omitempty"`
	// Channel is the DAHDI channel number of timeslot 1 of the span.
	Channel int `json:"channel"`
	// Law is "alaw" (the default; E1 and most basic rate lines) or
	// "ulaw" (T1).
	Law string `json:"law,omitempty"`
	// DChannel is the timeslot of the D channel. Default: 16 for E1,
	// 24 for T1, 3 for basic rate.
	DChannel int `json:"dchannel,omitempty"`
	// BChannels are the timeslots of the B channels, for example
	// "1-15,17-31". Default: all the timeslots of the type.
	BChannels string `json:"bchannels,omitempty"`
	// Context is the dialplan context of incoming calls; default
	// "incoming".
	Context string `json:"context,omitempty"`
	// CallCompletion accepts the call completion offers of the network
	// (CCBS-T and CCNR-T). Only the user side of an ETSI line.
	CallCompletion bool `json:"call_completion,omitempty"`
	// Protocol is "etsi" (the default), "qsig" (a tie line to another
	// PBX, ECMA-143) or "dpnss" (a UK tie line to another PBX, BTNR
	// 188). On a DPNSS line, the network side is PBX A and the user
	// side is PBX B.
	Protocol string `json:"protocol,omitempty"`
	// MWI maps a voicemail box of D-PBX to the number of a phone on the
	// other PBX. D-PBX sends the message waiting lamp of the box to that
	// phone (ECMA-242). Only QSIG.
	MWI map[string]string `json:"mwi,omitempty"`
}

// bchan is a B channel: audio and a Close.
type bchan interface {
	media.Endpoint
	Close() error
}

// line opens the channels of a span.
type line interface {
	// D opens the D channel.
	D() (q921.Transport, error)
	// B opens the B channel of a timeslot. data turns off the echo
	// canceller and the gain.
	B(ts int, data bool) (bchan, error)
}

// dahdiLine opens the channels of a span with DAHDI.
type dahdiLine struct {
	base, d int
	ulaw    bool
	log     *slog.Logger
}

// D opens the D channel.
func (l *dahdiLine) D() (q921.Transport, error) { return dahdi.OpenD(l.base+l.d-1, l.log) }

// B opens a B channel.
func (l *dahdiLine) B(ts int, data bool) (bchan, error) {
	return dahdi.OpenB(l.base+ts-1, l.ulaw, data, l.log)
}

// span is one configured line.
type span struct {
	cfg     SpanConfig
	qsig    bool       // a QSIG line
	mwiMu   sync.Mutex // one message waiting indication at a time
	line    line
	q931    *q931.Span
	dpnss   *dpnss.Span // the call control of a DPNSS line; nil for ETSI and QSIG
	l2      q921.Config
	dl      *relink
	ulaw    bool
	context string
	log     *slog.Logger
}

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.isdn"}

// Channel is the ISDN channel driver.
type Channel struct {
	log   *slog.Logger
	spans []*span

	mu     sync.Mutex
	ctx    context.Context
	router module.Router
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "isdn".
func (*Channel) Scheme() string { return "isdn" }

// New checks the configuration and makes the channel. Receive opens
// the lines.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	return newChannel(cfg, log, nil)
}

// newChannel makes the channel with the lines of the tests, or with
// DAHDI when lines is nil.
func newChannel(cfg Config, log *slog.Logger, lines map[string]line) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{log: log}
	names := map[string]bool{}
	for _, sc := range cfg.Spans {
		s, err := c.resolve(sc)
		if err != nil {
			return nil, err
		}
		if names[sc.Name] {
			return nil, fmt.Errorf("isdn: span %q is twice", sc.Name)
		}
		names[sc.Name] = true
		if lines != nil {
			s.line = lines[sc.Name]
		}
		c.spans = append(c.spans, s)
	}
	return c, nil
}

// resolve checks a span configuration.
func (c *Channel) resolve(sc SpanConfig) (*span, error) {
	bad := func(format string, args ...any) (*span, error) {
		return nil, fmt.Errorf("isdn: span %q: "+format, append([]any{sc.Name}, args...)...)
	}
	if sc.Name == "" {
		return bad("no name")
	}
	s := &span{cfg: sc, context: sc.Context, log: c.log.With("span", sc.Name)}
	if s.context == "" {
		s.context = "incoming"
	}
	switch sc.Law {
	case "", "alaw":
	case "ulaw":
		s.ulaw = true
	default:
		return bad("law %q is not alaw or ulaw", sc.Law)
	}
	pri := true
	d, slots := 16, "1-15,17-31"
	switch {
	case sc.Type == "bri":
		pri, d, slots = false, 3, "1-2"
	case sc.Type != "" && sc.Type != "pri":
		return bad("type %q is not pri or bri", sc.Type)
	case s.ulaw:
		d, slots = 24, "1-23"
	}
	if sc.DChannel != 0 {
		d = sc.DChannel
	}
	if sc.BChannels != "" {
		slots = sc.BChannels
	}
	chans, err := parseRanges(slots)
	if err != nil {
		return bad("bchannels: %v", err)
	}
	var network bool
	switch sc.Side {
	case "", "user":
	case "network":
		network = true
	default:
		return bad("side %q is not user or network", sc.Side)
	}
	switch sc.Protocol {
	case "", "etsi":
	case "qsig":
		s.qsig = true
	case "dpnss":
		if !pri {
			return bad("dpnss is only for a primary rate line")
		}
	default:
		return bad("protocol %q is not etsi, qsig or dpnss", sc.Protocol)
	}
	tie := s.qsig || sc.Protocol == "dpnss"
	if sc.CallCompletion && (network || tie) {
		return bad("call_completion is only for the user side of an etsi line")
	}
	if len(sc.MWI) > 0 && !s.qsig {
		return bad("mwi is only for a qsig line")
	}
	if sc.PTMP && (network || pri || tie) {
		return bad("ptmp is only for the user side of an etsi basic rate line")
	}
	if sc.Channel < 1 {
		return bad("channel must be the DAHDI number of timeslot 1")
	}
	s.line = &dahdiLine{base: sc.Channel, d: d, ulaw: s.ulaw, log: s.log}
	if sc.Protocol == "dpnss" {
		s.dpnss = dpnss.NewSpan(dpnss.Config{A: network, Channels: chans, ULaw: s.ulaw, Log: s.log,
			Open: func() (dpnss.Transport, error) { return s.line.D() }},
			func(call *dpnss.Call) { c.incomingDPNSS(s, call) })
		return s, nil
	}
	s.l2 = q921.Config{Network: network, PTMP: sc.PTMP, Log: s.log}
	s.dl = &relink{in: make(chan []byte, 64)}
	s.q931 = q931.NewSpan(q931.Config{Network: network, PRI: pri, Channels: chans, ULaw: s.ulaw, Log: s.log},
		s.dl, func(call *q931.Call) { c.incoming(s, call) })
	return s, nil
}

// parseRanges reads a list of numbers and ranges, for example
// "1-15,17-31".
func parseRanges(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(part), "-")
		first, err := strconv.Atoi(a)
		last := first
		if err == nil && isRange {
			last, err = strconv.Atoi(b)
		}
		if err != nil || first < 1 || last < first || last > 31 {
			return nil, fmt.Errorf("%q is not a timeslot or a range of timeslots from 1 to 31", part)
		}
		for n := first; n <= last; n++ {
			out = append(out, n)
		}
	}
	return out, nil
}

// relink is the data link of a span. It forwards the messages of the
// current Q.921 link, so that the call control stays when the D
// channel opens again.
type relink struct {
	in  chan []byte
	mu  sync.Mutex
	cur *q921.Link
}

// errNoLink tells that the D channel is not open.
var errNoLink = errors.New("isdn: the D channel is not open")

// Send sends a message on the current link.
func (r *relink) Send(msg []byte) error {
	r.mu.Lock()
	cur := r.cur
	r.mu.Unlock()
	if cur == nil {
		return errNoLink
	}
	return cur.Send(msg)
}

// Messages returns the messages of all the links, in order.
func (r *relink) Messages() <-chan []byte { return r.in }

// run opens the D channel and runs Q.921 until ctx ends. It opens the
// D channel again 5 seconds after a failure.
func (s *span) run(ctx context.Context) {
	for ctx.Err() == nil {
		t, err := s.line.D()
		if err != nil {
			s.log.Warn("isdn: D channel", "err", err)
			sleep(ctx, 5*time.Second)
			continue
		}
		l := q921.New(t, s.l2)
		s.dl.mu.Lock()
		s.dl.cur = l
		s.dl.mu.Unlock()
		go func() {
			for {
				select {
				case m := <-l.Messages():
					s.dl.in <- m
				case <-l.Done():
					return
				}
			}
		}()
		if err := l.Run(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("isdn: D channel ended", "err", err)
		}
		s.dl.mu.Lock()
		s.dl.cur = nil
		s.dl.mu.Unlock()
		sleep(ctx, 5*time.Second)
	}
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// Receive opens the lines and takes the incoming calls until ctx ends.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range c.spans {
		if s.dpnss != nil {
			wg.Go(func() { s.dpnss.Run(ctx) })
			continue
		}
		wg.Go(func() { s.run(ctx) })
		wg.Go(func() { s.q931.Run(ctx) })
	}
	wg.Wait()
	<-ctx.Done()
	return nil
}
