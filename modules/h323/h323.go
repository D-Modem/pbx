// Package h323 is the channel driver of H.323 endpoints
// (channel.h323): video phones, conference systems, gateways and soft
// phones that use H.225.0 call signals and H.245 control on TCP.
//
// D-PBX knows each endpoint by its IP address. A call from the address
// of an endpoint comes from its user. "h323:<user>" calls the
// endpoint. The audio is G.711 on RTP. D-PBX uses Fast Start when the
// endpoint can, and else H.245 in the call signal connection
// (tunnelling) or in a separate connection.
package h323

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/h323"
)

// Config is the configuration of the channel.
type Config struct {
	// Addr is the TCP address for the call signals; the default is
	// "0.0.0.0:1720".
	Addr string `json:"addr,omitempty"`
	// Endpoints are the H.323 endpoints of the users.
	Endpoints []EndpointConfig `json:"endpoints"`
	// Codecs are the audio codecs in order of preference: "PCMU" and
	// "PCMA". The default is both.
	Codecs []string `json:"codecs,omitempty"`
	// DSCP is the DiffServ code point of the RTP; the default is 46.
	DSCP int `json:"dscp,omitempty"`
}

// EndpointConfig is one H.323 endpoint.
type EndpointConfig struct {
	// User is the user of the endpoint, for "h323:<user>" and for the
	// caller of its calls.
	User string `json:"user"`
	// Addr is the IP address of the endpoint, with the call signal
	// port if it is not 1720.
	Addr string `json:"addr"`
	// Name is the caller ID name of the user; empty for none.
	Name string `json:"name,omitempty"`
	// Context is the dialplan context of the calls of the endpoint;
	// empty for the default.
	Context string `json:"context,omitempty"`

	addr netip.AddrPort
}

// info is the registry entry of the channel.
var info = module.Info{ID: "channel.h323"}

// codec is one audio codec of H.323.
type codec struct {
	name   string
	format media.Format
	pt     uint8 // the static RTP payload type
}

// codecs are the codecs that D-PBX can use, by name.
var codecs = map[string]codec{
	"PCMU": {"PCMU", media.G711u20, 0},
	"PCMA": {"PCMA", media.G711a20, 8},
}

// Channel is the H.323 channel driver.
type Channel struct {
	cfg    Config
	log    *slog.Logger
	prefer []codec
	byAddr map[netip.Addr]*EndpointConfig
	byUser map[string]*EndpointConfig
	crv    atomic.Uint32 // the last call reference value

	mu     sync.Mutex
	ln     net.Listener
	ctx    context.Context // set by Receive; nil before
	router module.Router
	calls  map[*call]struct{}
}

// ModuleInfo returns the registry entry (module.Module).
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "h323" (module.Channel).
func (*Channel) Scheme() string { return "h323" }

// New makes the channel and checks the configuration.
//
//   - cfg: the configuration.
//   - log: the logger; nil uses the default logger.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{cfg: cfg, log: log, byAddr: map[netip.Addr]*EndpointConfig{},
		byUser: map[string]*EndpointConfig{}, calls: map[*call]struct{}{}}
	if c.cfg.Addr == "" {
		c.cfg.Addr = fmt.Sprintf("0.0.0.0:%d", h323.Port)
	}
	if c.cfg.DSCP == 0 {
		c.cfg.DSCP = 46
	}
	names := cfg.Codecs
	if len(names) == 0 {
		names = []string{"PCMU", "PCMA"}
	}
	for _, n := range names {
		cd, ok := codecs[strings.ToUpper(n)]
		if !ok {
			return nil, fmt.Errorf("h323: unknown codec %q", n)
		}
		c.prefer = append(c.prefer, cd)
	}
	for i := range c.cfg.Endpoints {
		e := &c.cfg.Endpoints[i]
		if e.User == "" || strings.ContainsAny(e.User, "@:") {
			return nil, fmt.Errorf("h323: endpoint %q: the user must not be empty or have @ or :", e.Addr)
		}
		a, err := parseAddr(e.Addr)
		if err != nil {
			return nil, fmt.Errorf("h323: endpoint %q: %w", e.User, err)
		}
		e.addr = a
		if c.byUser[e.User] != nil {
			return nil, fmt.Errorf("h323: user %q is twice", e.User)
		}
		if c.byAddr[a.Addr()] != nil {
			return nil, fmt.Errorf("h323: address %v is twice", a.Addr())
		}
		c.byUser[e.User], c.byAddr[a.Addr()] = e, e
	}
	return c, nil
}

// parseAddr reads an IP address with an optional port.
//
//   - s: "192.0.2.10", "192.0.2.10:1721" or "[2001:db8::10]:1720".
func parseAddr(s string) (netip.AddrPort, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.AddrPortFrom(a.Unmap(), h323.Port), nil
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return netip.AddrPort{}, errors.New("the address must be an IP address, with an optional port")
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil || p == 0 {
		return netip.AddrPort{}, fmt.Errorf("bad port %q", port)
	}
	return netip.AddrPortFrom(a.Unmap(), uint16(p)), nil
}

// Listen opens the TCP listener, once. Receive calls it; tests call it
// first to learn the port.
func (c *Channel) Listen() (net.Addr, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ln == nil {
		ln, err := net.Listen("tcp", c.cfg.Addr)
		if err != nil {
			return nil, fmt.Errorf("h323: %w", err)
		}
		c.ln = ln
	}
	return c.ln.Addr(), nil
}

// Receive accepts the call signal connections of the endpoints until
// ctx ends (module.Receiver).
//
//   - ctx: ends the listener and the calls.
//   - r: routes the incoming calls.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	if _, err := c.Listen(); err != nil {
		return err
	}
	defer c.Close()
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	ln := c.ln
	c.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			c.log.Warn("h323: accept", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go c.accept(ctx, conn)
	}
}

// Close closes the listener and ends the calls.
func (c *Channel) Close() error {
	c.mu.Lock()
	ln := c.ln
	calls := make([]*call, 0, len(c.calls))
	for k := range c.calls {
		calls = append(calls, k)
	}
	c.mu.Unlock()
	for _, k := range calls {
		k.end(16)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// routerCtx returns the context and the router of Receive.
func (c *Channel) routerCtx() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// track adds or removes a call from the list of calls.
//
//   - k: the call.
//   - on: true to add.
func (c *Channel) track(k *call, on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if on {
		c.calls[k] = struct{}{}
	} else {
		delete(c.calls, k)
	}
}

// accept takes a call signal connection from an endpoint.
//
//   - ctx: the context of Receive.
//   - conn: the connection.
func (c *Channel) accept(ctx context.Context, conn net.Conn) {
	remote := conn.RemoteAddr().(*net.TCPAddr).AddrPort()
	ep := c.byAddr[remote.Addr().Unmap()]
	if ep == nil {
		c.log.Warn("h323: connection from an unknown address", "addr", remote)
		conn.Close()
		return
	}
	k := newCall(c, ep, conn, false)
	k.serve(ctx)
}

// userOf returns the user of a target "h323:<user>".
//
//   - target: the target.
func userOf(target string) string {
	u, _ := strings.CutPrefix(target, "h323:")
	return u
}

// LocalUser returns the user of a target (module.LocalUsers).
//
//   - target: "h323:<user>".
func (c *Channel) LocalUser(target string) (string, bool) {
	u := userOf(target)
	return u, c.byUser[u] != nil
}

// InCall tells if the endpoint of a user has a call (module.LineState).
//
//   - user: the user.
func (c *Channel) InCall(user string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.calls {
		if k.ep.User == user {
			return true
		}
	}
	return false
}

// Dial calls the endpoint of a user and returns when it answers:
// "h323:<user>".
//
//   - ctx: ends the call attempt.
//   - target: "h323:<user>".
//   - opts: the options of the leg.
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	ep := c.byUser[userOf(target)]
	if ep == nil {
		return nil, &module.DialError{Cause: 1, Text: "no h323 endpoint " + target}
	}
	lctx, _ := c.routerCtx()
	if lctx == nil {
		return nil, &module.DialError{Cause: 38, Text: "h323: the channel does not run"}
	}
	var d net.Dialer
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	conn, err := d.DialContext(dctx, "tcp", ep.addr.String())
	cancel()
	if err != nil {
		return nil, &module.DialError{Cause: 20, Text: "h323: " + err.Error()}
	}
	k := newCall(c, ep, conn, true)
	return k.dial(ctx, lctx, opts)
}
