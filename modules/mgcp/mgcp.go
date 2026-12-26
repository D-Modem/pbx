// Package mgcp is the MGCP channel (channel.mgcp): D-PBX is the call
// agent of MGCP gateways (RFC 3435), for example ATAs and the FXS ports
// of Cisco IOS voice gateways. Each line of a gateway is an endpoint,
// for example "aaln/1@gw1.example". D-PBX asks the gateway for the
// hook and the keys of the line, plays the tones and the ring on it, and
// makes its RTP connection. The call logic is the same as for SCCP
// phones (package station). The messages come from package
// protocol/mgcp.
package mgcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/internal/digitmap"
	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/mgcp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// Config is the "mgcp" object of the configuration file.
type Config struct {
	// Addr is the UDP address of the call agent; default
	// "0.0.0.0:2727".
	Addr string `json:"addr,omitempty"`
	// Gateways are the media gateways and their lines.
	Gateways []GatewayConfig `json:"gateways"`
	// Codecs are the codecs in order of preference: PCMU and PCMA;
	// default PCMU, PCMA. A call uses the first one.
	Codecs []string `json:"codecs,omitempty"`
	// Allow are the address prefixes that gateways can send from;
	// default the private address ranges.
	Allow []string `json:"allow,omitempty"`
	// DigitMap holds the numbers that start a call at once, as dialplan
	// patterns. Other numbers start after the digit timeout or "#".
	DigitMap []string `json:"digitmap,omitempty"`
	// FirstDigit is the time for the first digit, in seconds; default 15.
	FirstDigit int `json:"firstdigit,omitempty"`
	// NextDigit is the time between two digits, in seconds; default 4.
	NextDigit int `json:"nextdigit,omitempty"`
	// DSCP is the DSCP mark of the RTP packets; default 46 (EF).
	DSCP int `json:"dscp,omitempty"`
}

// GatewayConfig is one media gateway.
type GatewayConfig struct {
	// Name is the domain name of the gateway in its endpoint names, for
	// example "gw1.example" for "aaln/1@gw1.example".
	Name string `json:"name"`
	// Addr is the address of the gateway: a host with an optional port;
	// default Name and port 2427. A RestartInProgress from another
	// address that is allowed changes it.
	Addr string `json:"addr,omitempty"`
	// Endpoints are the lines of the gateway.
	Endpoints []EndpointConfig `json:"endpoints"`
	// Context is the dialplan context of the calls of the lines; empty
	// for the default context of users.
	Context string `json:"context,omitempty"`
}

// EndpointConfig is one line of a gateway.
type EndpointConfig struct {
	// Name is the local endpoint name, for example "aaln/1" or
	// "aaln/S2/SU0/0".
	Name string `json:"name"`
	// User is the local user (the extension) of the line. "mgcp:<user>"
	// rings it, and the calls of the line come from it.
	User string `json:"user"`
	// Label is the caller name of the line; default User.
	Label string `json:"label,omitempty"`
}

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.mgcp"}

// privateRanges are the default Allow prefixes.
var privateRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"}

// Channel is the MGCP channel driver.
type Channel struct {
	cfg        Config
	log        *slog.Logger
	allow      []netip.Prefix
	prefer     []sdp.Codec
	digits     digitmap.Map
	firstDigit time.Duration
	nextDigit  time.Duration
	gateways   []*gateway
	endpoints  map[string]*endpoint // by the full endpoint name, in lower case
	users      map[string]*endpoint
	refs       atomic.Uint32

	mu     sync.Mutex
	conn   *mgcp.Conn
	ctx    context.Context // set by Receive; nil before
	router module.Router
}

// gateway is one media gateway and its address.
type gateway struct {
	cfg  GatewayConfig
	mu   sync.Mutex
	addr netip.AddrPort // not valid while the host does not resolve
}

// target returns the address of the gateway.
func (g *gateway) target() netip.AddrPort {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.addr.IsValid() {
		if a, err := resolve(cmpOr(g.cfg.Addr, g.cfg.Name)); err == nil {
			g.addr = a
		}
	}
	return g.addr
}

// setTarget changes the address of the gateway.
func (g *gateway) setTarget(a netip.AddrPort) {
	g.mu.Lock()
	g.addr = a
	g.mu.Unlock()
}

// resolve returns the address of "host[:port]" with the default port
// 2427.
func resolve(host string) (netip.AddrPort, error) {
	host = strings.Trim(host, "[]")
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, fmt.Sprint(mgcp.GatewayPort))
	}
	a, err := net.ResolveUDPAddr("udp", host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	ap := a.AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "mgcp": "mgcp:<user>" rings the line of a user.
func (*Channel) Scheme() string { return "mgcp" }

// New checks the configuration and makes the channel. Receive opens the
// UDP socket.
//
//   - cfg: the configuration.
//   - log: the logger; nil for the default.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{cfg: cfg, log: log, endpoints: map[string]*endpoint{}, users: map[string]*endpoint{}}
	if c.cfg.Addr == "" {
		c.cfg.Addr = fmt.Sprintf("0.0.0.0:%d", mgcp.CallAgentPort)
	}
	if c.cfg.DSCP == 0 {
		c.cfg.DSCP = 46
	}
	allow := cfg.Allow
	if allow == nil {
		allow = privateRanges
	}
	for _, a := range allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return nil, fmt.Errorf("mgcp: allow: %w", err)
		}
		c.allow = append(c.allow, p)
	}
	names := cfg.Codecs
	if len(names) == 0 {
		names = []string{"PCMU", "PCMA"}
	}
	for _, n := range names {
		switch strings.ToUpper(n) {
		case "PCMU":
			c.prefer = append(c.prefer, sdp.PCMU)
		case "PCMA":
			c.prefer = append(c.prefer, sdp.PCMA)
		default:
			return nil, fmt.Errorf("mgcp: unknown codec %q", n)
		}
	}
	dm, err := digitmap.New(cfg.DigitMap)
	if err != nil {
		return nil, fmt.Errorf("mgcp: %w", err)
	}
	c.digits = dm
	c.firstDigit = seconds(cfg.FirstDigit, 15)
	c.nextDigit = seconds(cfg.NextDigit, 4)
	for _, gc := range cfg.Gateways {
		if gc.Name == "" || strings.ContainsAny(gc.Name, "@ ") {
			return nil, fmt.Errorf("mgcp: gateway %q: the name must not be empty or have @ or a space", gc.Name)
		}
		g := &gateway{cfg: gc}
		for _, ec := range gc.Endpoints {
			full := strings.ToLower(ec.Name + "@" + gc.Name)
			switch {
			case ec.Name == "" || strings.ContainsAny(ec.Name, "@* "):
				return nil, fmt.Errorf("mgcp: gateway %q: endpoint %q is not a valid name", gc.Name, ec.Name)
			case ec.User == "" || strings.ContainsAny(ec.User, "@:"):
				return nil, fmt.Errorf("mgcp: endpoint %q: the user must not be empty or have @ or :", full)
			case c.endpoints[full] != nil:
				return nil, fmt.Errorf("mgcp: endpoint %q is twice", full)
			case c.users[ec.User] != nil:
				return nil, fmt.Errorf("mgcp: user %q is on two endpoints", ec.User)
			}
			e := c.newEndpoint(g, ec)
			c.endpoints[full], c.users[ec.User] = e, e
		}
		c.gateways = append(c.gateways, g)
	}
	return c, nil
}

// seconds returns a time in seconds from the configuration, or a
// default for 0 or less.
func seconds(v, def int) time.Duration {
	if v <= 0 {
		v = def
	}
	return time.Duration(v) * time.Second
}

// cmpOr returns the first value that is not empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Listen opens the UDP socket. Receive calls it if it is not open; a
// test calls it first to learn the port.
func (c *Channel) Listen() (netip.AddrPort, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		conn, err := mgcp.Listen(c.cfg.Addr)
		if err != nil {
			return netip.AddrPort{}, fmt.Errorf("mgcp: %w", err)
		}
		c.conn = conn
	}
	return c.conn.LocalAddr(), nil
}

// Receive serves the gateways until ctx ends. It gives the calls of the
// lines to r.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	if _, err := c.Listen(); err != nil {
		return err
	}
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	conn := c.conn
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range c.endpoints {
		wg.Add(2)
		go func() { defer wg.Done(); e.st.Run(ctx) }()
		go func() { defer wg.Done(); e.sender(ctx) }()
		// Ask each line for its hook.
		e.request(reqIdle)
	}
	err := conn.Serve(ctx, c.handle)
	wg.Wait()
	return err
}

// routerCtx returns the context and the router of Receive.
func (c *Channel) routerCtx() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// allowed tells if a gateway can send from an address.
func (c *Channel) allowed(a netip.Addr) bool {
	for _, p := range c.allow {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// handle answers a command from a gateway.
func (c *Channel) handle(m *mgcp.Message, from netip.AddrPort) *mgcp.Message {
	if !c.allowed(from.Addr()) {
		c.log.Warn("mgcp: command from an address that is not allowed", "addr", from)
		return &mgcp.Message{Code: 403, Text: "Not allowed"}
	}
	switch m.Verb {
	case mgcp.RSIP:
		return c.restart(m, from)
	case mgcp.NTFY:
		e := c.endpoints[strings.ToLower(m.Endpoint)]
		if e == nil {
			return &mgcp.Message{Code: mgcp.CodeUnknownEP, Text: "Unknown endpoint"}
		}
		e.notify(mgcp.ParseEvents(m.Get(mgcp.Observed)))
		return &mgcp.Message{Code: mgcp.CodeOK}
	case mgcp.DLCX:
		// The gateway deleted a connection by itself; the call ends
		// with the hook of the line.
		return &mgcp.Message{Code: mgcp.CodeOK}
	}
	return &mgcp.Message{Code: mgcp.CodeUnknownCmd, Text: "Unknown command"}
}

// restart handles RestartInProgress: the gateway or some of its lines
// start or stop. D-PBX asks the lines that start for their hook again.
func (c *Channel) restart(m *mgcp.Message, from netip.AddrPort) *mgcp.Message {
	local, domain := mgcp.Endpoint(m.Endpoint)
	method := strings.ToLower(cmpOr(m.Get(mgcp.RestartMeth), "restart"))
	found := false
	for full, e := range c.endpoints {
		l, d := mgcp.Endpoint(full)
		if !strings.EqualFold(d, domain) || !matchLocal(strings.ToLower(local), l) {
			continue
		}
		found = true
		e.g.setTarget(from)
		switch method {
		case "forced", "graceful", "cancel-graceful":
			if method == "forced" {
				e.st.OnHook()
			}
		default:
			c.log.Info("mgcp: line in service", "endpoint", full, "addr", from, "method", method)
			e.request(reqIdle)
		}
	}
	if !found {
		return &mgcp.Message{Code: mgcp.CodeUnknownEP, Text: "Unknown endpoint"}
	}
	return &mgcp.Message{Code: mgcp.CodeOK}
}

// matchLocal tells if a local endpoint name matches a name of a
// command, with the wildcard "*" (all) and "$" (any one).
func matchLocal(pattern, name string) bool {
	if pattern == "*" || pattern == "$" {
		return true
	}
	p, n := strings.Split(pattern, "/"), strings.Split(name, "/")
	for i, part := range p {
		if part == "*" {
			return true
		}
		if i >= len(n) || (part != "$" && part != n[i]) {
			return false
		}
	}
	return len(p) == len(n)
}

// send sends a command to the gateway of an endpoint.
func (c *Channel) send(ctx context.Context, g *gateway, m *mgcp.Message) (*mgcp.Message, error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	to := g.target()
	if conn == nil || !to.IsValid() {
		return nil, errors.New("mgcp: the gateway has no address")
	}
	return conn.Send(ctx, m, to)
}

// localFor returns the address of D-PBX that the gateway reaches, for
// the RTP of its calls.
func (c *Channel) localFor(g *gateway) netip.Addr {
	to := g.target()
	if to.IsValid() {
		if u, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to)); err == nil {
			defer u.Close()
			return u.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		}
	}
	return netip.IPv4Unspecified()
}

// userOf returns the user of a target "mgcp:<user>".
func userOf(target string) string {
	u, _ := strings.CutPrefix(target, "mgcp:")
	return u
}

// Dial rings the line of a user and returns when it answers:
// "mgcp:<user>". A line with a call is busy (cause 17).
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	e := c.users[userOf(target)]
	if e == nil {
		return nil, &module.DialError{Cause: 1, Text: "no mgcp line " + target}
	}
	if lctx, _ := c.routerCtx(); lctx == nil {
		return nil, &module.DialError{Cause: 38, Text: "mgcp: the channel does not run"}
	}
	return e.st.Dial(ctx, 1, opts)
}

// LocalUser returns the user of a target (module.LocalUsers).
func (c *Channel) LocalUser(target string) (string, bool) {
	u := userOf(target)
	return u, c.users[u] != nil
}

// InCall tells if the line of a user has a call (module.LineState).
func (c *Channel) InCall(user string) bool {
	e := c.users[user]
	return e != nil && e.st.Busy()
}

// SetMessageWaiting turns on the message waiting signal of the line of
// a user when the user has new voicemail (module.MessageWaiting).
func (c *Channel) SetMessageWaiting(user string, newMsgs, _ int) {
	if e := c.users[user]; e != nil {
		e.setMWI(newMsgs > 0)
	}
}

// Close closes the socket.
func (c *Channel) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	if err := c.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// format returns the media format of an SDP codec.
func format(cd sdp.Codec) media.Format { return cd.Format(20 * time.Millisecond) }

// stationConfig returns the configuration of the station of a line.
func (c *Channel) stationConfig(g *gateway, ec EndpointConfig) station.Config {
	return station.Config{ID: "mgcp-" + ec.Name + "@" + g.cfg.Name,
		Lines:   []station.LineConfig{{User: ec.User, Label: ec.Label}},
		Context: g.cfg.Context, Digits: c.digits, FirstDigit: c.firstDigit, NextDigit: c.nextDigit,
		Router: c.routerCtx, NextRef: func() uint32 { return c.refs.Add(1) },
		Log: c.log.With("endpoint", ec.Name+"@"+g.cfg.Name)}
}
