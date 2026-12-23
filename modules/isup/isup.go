// Package isup is the ISUP trunk channel (channel.isup): calls on the
// circuits of SS7 exchanges, with the signalling over the ss7 service
// and the audio over RTP to a media gateway.
package isup

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/ss7"
	"github.com/D-Modem/pbx/protocol/ss7/isup"
	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
)

// Config is the "isup" object of the configuration file.
type Config struct {
	Groups []GroupConfig `json:"groups"`
}

// GroupConfig is a circuit group: the circuits to one far exchange.
type GroupConfig struct {
	Name string `json:"name"`
	// PointCode is the point code of the far exchange.
	PointCode string `json:"pointCode"`
	// CICs are the circuit identification codes, "first-last", for
	// example "1-31".
	CICs string `json:"cics"`
	// Context is the dialplan context of incoming calls; default
	// "incoming".
	Context string `json:"context,omitempty"`
	// Nature is the nature of address of numbers with no "+":
	// "national" (the default) or "subscriber". Numbers with "+" are
	// international.
	Nature string `json:"nature,omitempty"`
	// Codec is "PCMA" (the default) or "PCMU".
	Codec string `json:"codec,omitempty"`
	// Media is the RTP of the circuits.
	Media MediaConfig `json:"media"`
}

// MediaConfig maps each circuit to an RTP port. The circuit first+n
// uses the ports local+2n and remote+2n.
type MediaConfig struct {
	Local  string `json:"local"`  // the local address and port of the first circuit
	Remote string `json:"remote"` // the media gateway address and port of the first circuit
	// EventPT is the payload type of telephone-event (RFC 4733) at the
	// gateway; 0 for DTMF in the audio only.
	EventPT uint8 `json:"eventPT,omitempty"`
}

// group is one configured circuit group.
type group struct {
	cfg     GroupConfig
	pc      uint32
	first   uint16
	count   int
	nature  uint8
	format  media.Format
	pt      uint8
	local   netip.AddrPort
	remote  netip.AddrPort
	isup    *isup.Group
	context string
}

// info is the registry entry of the channel. serve makes the channel
// with New, as it needs the ss7 service.
var info = module.Info{ID: "channel.isup"}

// Channel is the ISUP channel driver.
type Channel struct {
	sig    *ss7.Service
	log    *slog.Logger
	groups []*group
	byPC   map[uint32]*group

	mu     sync.Mutex
	ctx    context.Context
	router module.Router
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "isup".
func (*Channel) Scheme() string { return "isup" }

// New checks the configuration and makes the channel. Receive starts
// the circuit groups.
//
//   - sig: the ss7 service; it carries the ISUP messages.
func New(cfg Config, sig *ss7.Service, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{sig: sig, log: log, byPC: make(map[uint32]*group)}
	names := map[string]bool{}
	for _, gc := range cfg.Groups {
		g, err := c.resolve(gc)
		if err != nil {
			return nil, err
		}
		if names[gc.Name] || c.byPC[g.pc] != nil {
			return nil, fmt.Errorf("isup: group %q: the name or the point code is twice", gc.Name)
		}
		names[gc.Name] = true
		c.byPC[g.pc] = g
		c.groups = append(c.groups, g)
	}
	sig.Router.Register(m3ua.SIISUP, c.deliver)
	return c, nil
}

// resolve checks a group configuration and makes its call control.
func (c *Channel) resolve(gc GroupConfig) (*group, error) {
	bad := func(format string, args ...any) (*group, error) {
		return nil, fmt.Errorf("isup: group %q: "+format, append([]any{gc.Name}, args...)...)
	}
	if gc.Name == "" {
		return bad("no name")
	}
	g := &group{cfg: gc, nature: isup.NatureNational, format: media.G711a20, pt: 8, context: gc.Context}
	if g.context == "" {
		g.context = "incoming"
	}
	var err error
	if g.pc, err = c.sig.Format.ParsePC(gc.PointCode); err != nil {
		return bad("%v", err)
	}
	a, b, ok := strings.Cut(gc.CICs, "-")
	first, err1 := strconv.ParseUint(a, 10, 12)
	last, err2 := strconv.ParseUint(b, 10, 12)
	if !ok || err1 != nil || err2 != nil || last < first {
		return bad("cics %q is not first-last, from 0 to 4095", gc.CICs)
	}
	g.first, g.count = uint16(first), int(last-first+1)
	switch gc.Nature {
	case "", "national":
	case "subscriber":
		g.nature = isup.NatureSubscriber
	default:
		return bad("nature %q is not national or subscriber", gc.Nature)
	}
	switch strings.ToUpper(gc.Codec) {
	case "", "PCMA":
	case "PCMU":
		g.format, g.pt = media.G711u20, 0
	default:
		return bad("codec %q is not PCMA or PCMU", gc.Codec)
	}
	if g.local, err = netip.ParseAddrPort(gc.Media.Local); err != nil {
		return bad("media local: %v", err)
	}
	if g.remote, err = netip.ParseAddrPort(gc.Media.Remote); err != nil {
		return bad("media remote: %v", err)
	}
	if int(g.local.Port())+2*g.count > 65536 || int(g.remote.Port())+2*g.count > 65536 {
		return bad("the media ports pass 65535")
	}
	pc := g.pc
	g.isup = isup.NewGroup(isup.GroupConfig{First: g.first, Count: g.count, Controls: c.sig.Router.Local() > pc},
		func(sls uint8, data []byte) error {
			return c.sig.Router.Send(m3ua.ProtocolData{DPC: pc, SI: m3ua.SIISUP, SLS: sls, Data: data})
		},
		func(call *isup.Call) { c.incoming(g, call) }, c.log.With("group", gc.Name))
	return g, nil
}

// deliver takes an ISUP message from the MTP3 router.
func (c *Channel) deliver(_ string, d m3ua.ProtocolData) {
	g := c.byPC[d.OPC]
	if g == nil {
		c.log.Debug("isup: message from an unknown point code", "opc", c.sig.Format.FormatPC(d.OPC))
		return
	}
	m, err := isup.Decode(d.Data)
	if err != nil {
		c.log.Info("isup: bad message", "group", g.cfg.Name, "err", err)
		return
	}
	g.isup.Handle(m)
}

// Receive resets the circuits and takes the incoming calls until ctx
// ends.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, g := range c.groups {
		wg.Go(func() { g.isup.Start(ctx) })
	}
	wg.Wait()
	<-ctx.Done()
	return nil
}

// Circuits returns the state of the circuits of each group, for the
// status page.
func (c *Channel) Circuits() map[string][]isup.Status {
	out := make(map[string][]isup.Status, len(c.groups))
	for _, g := range c.groups {
		out[g.cfg.Name] = g.isup.Circuits()
	}
	return out
}

// Block blocks or unblocks circuits of a group for maintenance.
func (c *Channel) Block(groupName string, first uint16, n int, on bool) error {
	for _, g := range c.groups {
		if g.cfg.Name == groupName {
			return g.isup.Block(first, n, on)
		}
	}
	return fmt.Errorf("isup: no group %q", groupName)
}

// openMedia opens the RTP of a circuit.
func (g *group) openMedia(cic uint16) (*rtp.Session, error) {
	n := 2 * (cic - g.first)
	return rtp.Listen(netip.AddrPortFrom(g.local.Addr(), g.local.Port()+n), rtp.SessionConfig{
		Format: g.format, PT: g.pt, EventPT: g.cfg.Media.EventPT,
		Remote: netip.AddrPortFrom(g.remote.Addr(), g.remote.Port()+n)})
}

// number makes the ISUP number of a dialled or calling number.
func (g *group) number(s string) isup.Number {
	n := isup.Number{Digits: s, Nature: g.nature, Plan: 1}
	if d, ok := strings.CutPrefix(s, "+"); ok {
		n.Digits, n.Nature = d, isup.NatureInternational
	}
	return n
}

// text returns a received number as a dialplan string: "+" before an
// international number.
func text(n isup.Number) string {
	if n.Nature == isup.NatureInternational && n.Digits != "" {
		return "+" + n.Digits
	}
	return n.Digits
}
