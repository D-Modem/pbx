// Package iax is the channel.iax module: the IAX2 channel driver of
// D-PBX (RFC 5456). It is a registrar for IAX2 phones, it receives
// calls from them and from IAX2 trunks, and it makes calls to them.
// The protocol messages come from package iax.
package iax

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
	"github.com/D-Modem/pbx/protocol/iax"
	"github.com/D-Modem/pbx/service/guard"
)

// info is the registry entry of the module.
var info = module.Info{ID: "channel.iax", New: func() module.Module { return new(Channel) }}

func init() { module.Register(info) }

// Config is the configuration of channel.iax.
type Config struct {
	Addr   string                 `json:"addr"`   // the UDP address to listen on; default "0.0.0.0:4569"
	Users  map[string]string      `json:"users"`  // IAX2 user name to secret, for phones
	Trunks map[string]TrunkConfig `json:"trunks"` // the IAX2 trunks by name
	Codecs []string               `json:"codecs"` // the codecs in order of preference: PCMU, PCMA, G722; default PCMU, PCMA
	// Anonymous is the dialplan context of a call with no user name,
	// or from an unknown user, from an address that is not a trunk.
	// Empty: such a call is refused.
	Anonymous string `json:"anonymous"`

	RatePerMinute int `json:"rate_per_minute"` // new calls and registrations from one IP address; default 120
	Burst         int `json:"burst"`           // default 30
	BanFailures   int `json:"ban_failures"`    // failed logins before a ban; default 5
	BanWindow     int `json:"ban_window"`      // seconds; default 600
	BanTime       int `json:"ban_time"`        // seconds; default 3600
}

// TrunkConfig is an IAX2 trunk: a provider or another PBX.
type TrunkConfig struct {
	Host     string `json:"host"`     // the host name or address, with an optional port; default port 4569
	User     string `json:"user"`     // the user name that D-PBX sends
	Secret   string `json:"secret"`   // the secret of User
	Register bool   `json:"register"` // register at the trunk, so that it can send calls
	Refresh  int    `json:"refresh"`  // the registration time in seconds; default 60
	Context  string `json:"context"`  // the dialplan context of calls from the trunk; default "incoming"
	FromUser string `json:"from_user"`
}

// setDefaults fills in the defaults of empty fields.
func (c *Config) setDefaults() {
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	if c.Addr == "" {
		c.Addr = "0.0.0.0:4569"
	}
	if len(c.Codecs) == 0 {
		c.Codecs = []string{"PCMU", "PCMA"}
	}
	def(&c.RatePerMinute, 120)
	def(&c.Burst, 30)
	def(&c.BanFailures, 5)
	def(&c.BanWindow, 600)
	def(&c.BanTime, 3600)
}

// codecsByName are the codecs that the configuration can name.
var codecsByName = map[string]media.Codec{"PCMU": media.CodecPCMU, "PCMA": media.CodecPCMA, "G722": media.CodecG722, "GSM": media.CodecGSM}

// trunk is a trunk with its resolved address.
type trunk struct {
	name string
	cfg  TrunkConfig
	addr netip.AddrPort // not valid if the host did not resolve
}

// remoteKey finds a call by its far end.
type remoteKey struct {
	addr   netip.AddrPort
	callNo uint16
}

// Channel is the IAX2 channel driver.
type Channel struct {
	cfg    Config
	log    *slog.Logger
	conn   *net.UDPConn
	prefer []media.Codec
	trunks map[string]*trunk
	tokens *iax.Tokens
	reg    *registrar

	limiter *guard.Limiter
	ban     *guard.Banlist

	mu       sync.Mutex
	calls    map[uint16]*pcall // by local call number
	byRemote map[remoteKey]*pcall
	nextNo   uint16

	ctx    context.Context
	router module.Router
	ready  chan struct{} // closed when Receive starts
	closed atomic.Bool
}

// ModuleInfo returns the registry entry of the module.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "iax": the targets of Dial are "iax:user" and
// "iax:number@trunk".
func (*Channel) Scheme() string { return "iax" }

// Provision reads the configuration and opens the UDP socket.
//
//   - host: the host of the instance. A nil host gives the defaults.
func (c *Channel) Provision(host module.Host) error {
	c.log = slog.Default()
	if host != nil {
		c.log = host.Logger()
		if err := host.Decode(&c.cfg); err != nil {
			return err
		}
	}
	c.cfg.setDefaults()
	for _, n := range c.cfg.Codecs {
		cd, ok := codecsByName[strings.ToUpper(n)]
		if !ok {
			return fmt.Errorf("iax: unknown codec %q", n)
		}
		c.prefer = append(c.prefer, cd)
	}
	c.trunks = make(map[string]*trunk)
	for name, tc := range c.cfg.Trunks {
		if tc.Host == "" {
			return fmt.Errorf("iax: trunk %q has no host", name)
		}
		t := &trunk{name: name, cfg: tc}
		if t.cfg.Context == "" {
			t.cfg.Context = "incoming"
		}
		if t.cfg.Refresh <= 0 {
			t.cfg.Refresh = 60
		}
		if a, err := resolve(tc.Host); err == nil {
			t.addr = a
		} else {
			c.log.Warn("iax: trunk host not resolved", "trunk", name, "err", err)
		}
		c.trunks[name] = t
	}
	addr, err := net.ResolveUDPAddr("udp", c.cfg.Addr)
	if err != nil {
		return fmt.Errorf("iax: addr: %w", err)
	}
	if c.conn, err = net.ListenUDP("udp", addr); err != nil {
		return fmt.Errorf("iax: %w", err)
	}
	c.tokens = iax.NewTokens()
	c.reg = newRegistrar()
	c.calls, c.byRemote, c.nextNo = make(map[uint16]*pcall), make(map[remoteKey]*pcall), 1
	c.limiter = guard.NewLimiter(c.cfg.RatePerMinute, c.cfg.Burst, nil)
	c.ban = guard.NewBanlist(c.cfg.BanFailures, time.Duration(c.cfg.BanWindow)*time.Second,
		time.Duration(c.cfg.BanTime)*time.Second, nil)
	c.ready = make(chan struct{})
	return nil
}

// resolve returns the address of a "host[:port]" with the default port
// 4569.
func resolve(host string) (netip.AddrPort, error) {
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "4569")
	}
	a, err := net.ResolveUDPAddr("udp", host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	ap := a.AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
}

// LocalAddr returns the address of the socket.
func (c *Channel) LocalAddr() netip.AddrPort {
	ap := c.conn.LocalAddr().(*net.UDPAddr).AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// Receive serves IAX2 on the socket until ctx ends. It gives each call
// to r.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	c.mu.Unlock()
	close(c.ready)
	for _, t := range c.trunks {
		if t.cfg.Register {
			go c.registerLoop(ctx, t)
		}
	}
	go c.timers(ctx)
	stop := context.AfterFunc(ctx, func() { c.conn.Close() })
	defer stop()
	buf := make([]byte, 4096)
	for {
		n, from, err := c.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || c.closed.Load() {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		c.handle(buf[:n], from)
	}
}

// timers sends late frames again, and prunes the guards and the
// registrations.
func (c *Channel) timers(ctx context.Context) {
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	prune := time.NewTicker(time.Minute)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-retry.C:
			c.mu.Lock()
			calls := make([]*pcall, 0, len(c.calls))
			for _, p := range c.calls {
				calls = append(calls, p)
			}
			c.mu.Unlock()
			for _, p := range calls {
				p.retry(now)
			}
		case <-prune.C:
			c.limiter.Prune()
			c.ban.Prune()
			c.reg.prune()
		}
	}
}

// handle dispatches one packet.
//
//   - pkt: the packet; it refers to the read buffer.
//   - from: the sender.
func (c *Channel) handle(pkt []byte, from netip.AddrPort) {
	if !iax.IsFull(pkt) {
		m, err := iax.ParseMini(pkt)
		if err != nil {
			return
		}
		c.mu.Lock()
		p := c.byRemote[remoteKey{from, m.Src}]
		c.mu.Unlock()
		if p != nil {
			p.mini(m)
		}
		return
	}
	f, err := iax.ParseFull(pkt)
	if err != nil {
		return
	}
	c.mu.Lock()
	p := c.calls[f.Dst]
	if f.Dst == 0 {
		p = c.byRemote[remoteKey{from, f.Src}] // a retransmitted first frame
	}
	c.mu.Unlock()
	if p != nil {
		if p.addr == from {
			p.receive(f)
		}
		return
	}
	if f.Dst != 0 || f.Type != iax.TypeIAX {
		return // a frame of a call that ended
	}
	switch f.Sub {
	case iax.CmdNew, iax.CmdRegReq, iax.CmdRegRel:
		c.first(f, from)
	case iax.CmdPoke:
		p, ok := c.newCall(from)
		if !ok {
			return
		}
		p.receive(f) // it answers PONG
		go func() { p.waitAcked(2 * time.Second); p.end(nil) }()
	}
}

// first handles the first frame of a call or a registration from a far
// end: it checks the rate, the ban and the call token, and starts the
// logic.
func (c *Channel) first(f iax.Full, from netip.AddrPort) {
	ip := from.Addr().String()
	if c.ban.Banned(ip) || !c.limiter.Allow(ip) {
		return
	}
	ies, err := iax.ParseIEs(f.Data)
	if err != nil {
		return
	}
	if tok, ok := ies.Get(iax.IECallToken); ok {
		if len(tok) == 0 {
			// Ask for the frame again with a token: it proves that the
			// far end gets packets at its address.
			// Asterisk sends the token from call number 1, and it
			// drops a token from call number 0.
			r := iax.Full{Src: 1, Dst: f.Src, TS: f.TS, OSeq: 0, ISeq: f.ISeq + 1, Type: iax.TypeIAX, Sub: iax.CmdCallToken,
				Data: iax.IEs{}.AddStr(iax.IECallToken, c.tokens.Make(from)).Append(nil)}
			c.write(r.Append(nil), from)
			return
		}
		if !c.tokens.Check(string(tok), from) {
			return
		}
	}
	select {
	case <-c.ready:
	default:
		return // Receive has not started
	}
	p, ok := c.newCall(from)
	if !ok {
		return
	}
	p.receive(f)
	switch f.Sub {
	case iax.CmdNew:
		go c.incoming(p)
	default:
		go c.registration(p)
	}
}

// newCall makes a call with a free local call number.
//
//   - addr: the far end.
func (c *Channel) newCall(addr netip.AddrPort) (*pcall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for range 0x7ffe {
		n := c.nextNo
		c.nextNo++
		if c.nextNo > 0x7fff {
			c.nextNo = 1
		}
		if _, used := c.calls[n]; used {
			continue
		}
		p := &pcall{ch: c, local: n, addr: addr, start: time.Now(), in: make(chan iax.Full, inDepth), done: make(chan struct{})}
		c.calls[n] = p
		return p, true
	}
	c.log.Warn("iax: no free call number")
	return nil, false
}

// bindRemote records the far call number of a call. The pcall lock is
// held.
func (c *Channel) bindRemote(p *pcall) {
	c.mu.Lock()
	c.byRemote[remoteKey{p.addr, p.remote}] = p
	c.mu.Unlock()
}

// unbindRemote removes the far call number of a call. The pcall lock
// is held.
func (c *Channel) unbindRemote(p *pcall) {
	c.mu.Lock()
	if k := (remoteKey{p.addr, p.remote}); c.byRemote[k] == p {
		delete(c.byRemote, k)
	}
	c.mu.Unlock()
}

// free removes a call that ended. The pcall lock is held.
func (c *Channel) free(p *pcall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls[p.local] == p {
		delete(c.calls, p.local)
	}
	if k := (remoteKey{p.addr, p.remote}); c.byRemote[k] == p {
		delete(c.byRemote, k)
	}
}

// write sends a packet.
func (c *Channel) write(pkt []byte, to netip.AddrPort) {
	if _, err := c.conn.WriteToUDPAddrPort(pkt, to); err != nil && !c.closed.Load() {
		c.log.Debug("iax: write", "to", to, "err", err)
	}
}

// Close closes the socket.
func (c *Channel) Close() error {
	c.closed.Store(true)
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// The errors of the end of a call.
var (
	errNoAnswer = errors.New("iax: the far end does not acknowledge")
	errInval    = errors.New("iax: the far end does not know the call")
	errEnded    = errors.New("iax: the call ended")
	errTimeout  = errors.New("iax: no answer in time")
)
