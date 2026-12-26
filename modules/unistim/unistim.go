// Package unistim is the "unistim" channel: the Nortel and Avaya IP
// phones of the 1100 and 1200 series, and the i2002, i2004 and i2050
// phones, with the UNISTIM protocol on UDP port 5000.
//
// A phone sends a discovery packet, then its MAC address. The MAC
// address selects the configuration of the phone: its lines, its speed
// dials and its dialplan context. The station of the phone
// (modules/internal/station) gives the dial tone, collects the digits,
// routes the number and rings the phone. The phone shows the calls on
// its display, and the soft keys under the display change with the
// state of the call.
package unistim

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
	"github.com/D-Modem/pbx/protocol/unistim"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "unistim" object of the configuration file.
type Config struct {
	// Addr is the UDP address to listen on; default "0.0.0.0:5000".
	Addr string `json:"addr,omitempty"`
	// Phones are the phones that can connect.
	Phones []PhoneConfig `json:"phones"`
	// Codec is the codec of the calls: PCMU or PCMA; default PCMU.
	Codec string `json:"codec,omitempty"`
	// Allow are the address prefixes that phones can connect from;
	// default the private address ranges. UNISTIM has no password: the
	// MAC address and the address are the only checks.
	Allow []string `json:"allow,omitempty"`
	// RTPAddr is the IPv4 address of D-PBX that the phones send their
	// RTP to; default the address of the route to each phone.
	RTPAddr string `json:"rtpaddr,omitempty"`
	// PhonePort is the RTP port of the phones; default 10000.
	PhonePort int `json:"phoneport,omitempty"`
	// DigitMap holds the numbers that start a call at once, as dialplan
	// patterns, for example ["911", "_NXXNXXXXXX"]. Other numbers start
	// after the digit timeout, the "#" key or the Dial soft key.
	DigitMap []string `json:"digitmap,omitempty"`
	// FirstDigit is the time for the first digit, in seconds; default 15.
	FirstDigit int `json:"firstdigit,omitempty"`
	// NextDigit is the time between two digits, in seconds; default 4.
	NextDigit int `json:"nextdigit,omitempty"`
	// DSCP is the DSCP mark of the RTP packets; default 46 (EF).
	DSCP int `json:"dscp,omitempty"`
}

// PhoneConfig is one phone.
type PhoneConfig struct {
	// MAC is the MAC address of the phone: 12 hex digits, with or
	// without ":" or "-" between the bytes.
	MAC string `json:"mac"`
	// Title is the text at the top of the display; default "D-PBX".
	Title string `json:"title,omitempty"`
	// Lines are the line keys of the phone: the first programmable
	// keys. A phone needs at least one line.
	Lines []LineConfig `json:"lines"`
	// SpeedDials are the programmable keys after the lines. The lines
	// and the speed dials together are 6 keys or less.
	SpeedDials []SpeedDial `json:"speeddials,omitempty"`
	// Context is the dialplan context of the calls of the phone; empty
	// for the default context of users.
	Context string `json:"context,omitempty"`
	// Ring is the ring melody, 0 to 7; default 0.
	Ring int `json:"ring,omitempty"`
	// Contrast is the contrast of the display, 0 to 15; default 8.
	Contrast int `json:"contrast,omitempty"`
}

// LineConfig is one line key.
type LineConfig struct {
	// User is the local user (the extension) of the line, for example
	// "201". "unistim:<user>" rings it, and the calls of the line come
	// from it.
	User string `json:"user"`
	// Label is the text next to the key and the caller name; default
	// User.
	Label string `json:"label,omitempty"`
}

// SpeedDial is one speed dial key.
type SpeedDial struct {
	Number string `json:"number"`
	Label  string `json:"label,omitempty"`
}

// label returns the label of a line.
func (l LineConfig) label() string { return cmpOr(l.Label, l.User) }

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.unistim"}

// privateRanges are the default Allow prefixes.
var privateRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"}

// codec is the audio codec of the calls.
type codec struct {
	format media.Format
	pt     uint8 // the RTP payload type
}

// codecs are the codecs that the configuration can name.
var codecs = map[string]codec{
	"PCMU": {media.G711u20, 0},
	"PCMA": {media.G711a20, 8},
}

// The timers of the sessions.
const (
	tickTime  = 250 * time.Millisecond // the time between two checks of the sessions
	pingTime  = 30 * time.Second       // the time between two pings of a phone
	setupTime = 30 * time.Second       // the time for a new phone to send its MAC address
	maxPhones = 512                    // the sessions, with the phones that are not known
)

// Channel is the UNISTIM channel driver.
type Channel struct {
	cfg        Config
	log        *slog.Logger
	allow      []netip.Prefix
	codec      codec
	rtpAddr    netip.Addr // the configured RTP address; not valid for the route
	phonePort  uint16
	digits     digitmap.Map
	firstDigit time.Duration
	nextDigit  time.Duration
	byMAC      map[string]*PhoneConfig // the configured phones, by MAC address
	users      map[string]string       // the MAC address of the phone of each line user
	refs       atomic.Uint32           // the last call reference

	mu       sync.Mutex
	conn     *net.UDPConn
	ctx      context.Context // set by Receive; nil before
	router   module.Router
	sessions map[netip.AddrPort]*phone // the sessions, by address of the phone
	phones   map[string]*phone         // the phones with a station, by MAC address
	mwi      map[string]int            // the new voicemail of each user
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "unistim": "unistim:<user>" rings the line of a user.
func (*Channel) Scheme() string { return "unistim" }

// New checks the configuration and makes the channel. Receive opens the
// UDP socket.
//
//   - cfg: the configuration.
//   - log: the logger; nil for the default.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{cfg: cfg, log: log, byMAC: map[string]*PhoneConfig{}, users: map[string]string{},
		sessions: map[netip.AddrPort]*phone{}, phones: map[string]*phone{}, mwi: map[string]int{}}
	if c.cfg.Addr == "" {
		c.cfg.Addr = fmt.Sprintf("0.0.0.0:%d", unistim.Port)
	}
	allow := cfg.Allow
	if allow == nil {
		allow = privateRanges
	}
	for _, a := range allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return nil, fmt.Errorf("unistim: allow: %w", err)
		}
		c.allow = append(c.allow, p)
	}
	cd, ok := codecs[strings.ToUpper(cmpOr(cfg.Codec, "PCMU"))]
	if !ok {
		return nil, fmt.Errorf("unistim: unknown codec %q", cfg.Codec)
	}
	c.codec = cd
	if cfg.RTPAddr != "" {
		a, err := netip.ParseAddr(cfg.RTPAddr)
		if err != nil || !a.Unmap().Is4() {
			return nil, fmt.Errorf("unistim: rtpaddr %q is not an IPv4 address", cfg.RTPAddr)
		}
		c.rtpAddr = a.Unmap()
	}
	if cfg.PhonePort < 0 || cfg.PhonePort > 65534 {
		return nil, fmt.Errorf("unistim: phoneport %d is not a port", cfg.PhonePort)
	}
	c.phonePort = uint16(cmpInt(cfg.PhonePort, 10000))
	dm, err := digitmap.New(cfg.DigitMap)
	if err != nil {
		return nil, fmt.Errorf("unistim: %w", err)
	}
	c.digits = dm
	c.firstDigit = time.Duration(cmpInt(cfg.FirstDigit, 15)) * time.Second
	c.nextDigit = time.Duration(cmpInt(cfg.NextDigit, 4)) * time.Second
	c.cfg.DSCP = cmpInt(cfg.DSCP, 46)
	for i := range c.cfg.Phones {
		if err := c.addPhone(&c.cfg.Phones[i]); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// addPhone checks the configuration of a phone and records it.
//
//   - p: the phone.
func (c *Channel) addPhone(p *PhoneConfig) error {
	mac, ok := normalMAC(p.MAC)
	if !ok {
		return fmt.Errorf("unistim: phone %q: the MAC address must have 12 hex digits", p.MAC)
	}
	p.MAC = mac
	if c.byMAC[mac] != nil {
		return fmt.Errorf("unistim: phone %q is twice", mac)
	}
	if len(p.Lines) == 0 {
		return fmt.Errorf("unistim: phone %q has no lines", mac)
	}
	if len(p.Lines)+len(p.SpeedDials) > unistim.FavKeys {
		return fmt.Errorf("unistim: phone %q: the lines and the speed dials are more than %d keys", mac, unistim.FavKeys)
	}
	if p.Ring < 0 || p.Ring > 7 || p.Contrast < 0 || p.Contrast > 15 {
		return fmt.Errorf("unistim: phone %q: ring must be 0 to 7 and contrast 0 to 15", mac)
	}
	if p.Contrast == 0 {
		p.Contrast = 8
	}
	for _, l := range p.Lines {
		if l.User == "" || strings.ContainsAny(l.User, "@:") {
			return fmt.Errorf("unistim: phone %q: a line user must not be empty or have @ or :", mac)
		}
		if other, ok := c.users[l.User]; ok {
			return fmt.Errorf("unistim: user %q is on phones %q and %q", l.User, other, mac)
		}
		c.users[l.User] = mac
	}
	for _, s := range p.SpeedDials {
		if s.Number == "" {
			return fmt.Errorf("unistim: phone %q: a speed dial has no number", mac)
		}
	}
	c.byMAC[mac] = p
	return nil
}

// normalMAC returns a MAC address as 12 lowercase hex digits.
//
//   - s: the address, with or without ":" or "-".
func normalMAC(s string) (string, bool) {
	s = strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(s))
	if len(s) != 12 || strings.Trim(s, "0123456789abcdef") != "" {
		return "", false
	}
	return s, true
}

// cmpOr returns the first value that is not empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// cmpInt returns v, or def for 0 or less.
func cmpInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// Listen opens the UDP socket. Receive calls it if it is not open; a
// test calls it first to learn the port.
func (c *Channel) Listen() (netip.AddrPort, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		a, err := net.ResolveUDPAddr("udp", c.cfg.Addr)
		if err != nil {
			return netip.AddrPort{}, fmt.Errorf("unistim: %w", err)
		}
		conn, err := net.ListenUDP("udp", a)
		if err != nil {
			return netip.AddrPort{}, fmt.Errorf("unistim: %w", err)
		}
		c.conn = conn
	}
	return c.conn.LocalAddr().(*net.UDPAddr).AddrPort(), nil
}

// Receive serves the phones until ctx ends. It gives the calls of the
// phones to r. At the end, it closes the socket and the sessions.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	if _, err := c.Listen(); err != nil {
		return err
	}
	defer c.Close()
	c.mu.Lock()
	c.ctx, c.router = ctx, r
	conn := c.conn
	c.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	go c.tick(ctx)
	buf := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			c.log.Warn("unistim: read", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		c.packet(ctx, buf[:n], netip.AddrPortFrom(from.Addr().Unmap(), from.Port()))
	}
}

// packet handles one packet from a phone.
//
//   - ctx: the context of Receive.
//   - b: the packet; valid only in this call.
//   - from: the address of the phone.
func (c *Channel) packet(ctx context.Context, b []byte, from netip.AddrPort) {
	if !from.Addr().Is4() || !c.allowed(from.Addr()) {
		// UNISTIM has IPv4 addresses only.
		return
	}
	c.mu.Lock()
	p := c.sessions[from]
	c.mu.Unlock()
	if unistim.IsDiscovery(b) {
		switch {
		case p != nil && p.mac() == "":
			// The phone sent its discovery packet again.
			p.sess.Reset()
		case p != nil:
			// The phone restarted.
			c.drop(p)
			p = c.newPhone(from)
		default:
			p = c.newPhone(from)
		}
		if p != nil {
			c.write(unistim.DiscoveryAck, from)
		}
		return
	}
	if p == nil {
		return
	}
	if d, ok := p.sess.Receive(b); ok {
		p.onEvent(ctx, unistim.ParseEvent(d))
	}
}

// newPhone makes the session of a phone after its discovery packet;
// nil when there are too many sessions.
//
//   - from: the address of the phone.
func (c *Channel) newPhone(from netip.AddrPort) *phone {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sessions) >= maxPhones {
		c.log.Warn("unistim: too many sessions", "addr", from)
		return nil
	}
	p := &phone{c: c, addr: from, log: c.log.With("addr", from), born: time.Now()}
	p.sess = unistim.NewSession(func(b []byte) error { return c.write(b, from) })
	p.nextPing = time.Now().Add(pingTime)
	c.sessions[from] = p
	return p
}

// write sends a packet to a phone.
//
//   - b: the packet.
//   - to: the address of the phone.
func (c *Channel) write(b []byte, to netip.AddrPort) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return net.ErrClosed
	}
	_, err := conn.WriteToUDPAddrPort(b, to)
	return err
}

// tick sends the requests that the phones did not acknowledge again,
// pings the phones, and drops the phones that do not answer.
//
//   - ctx: the context of Receive.
func (c *Channel) tick(ctx context.Context) {
	t := time.NewTicker(tickTime)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.mu.Lock()
			ps := make([]*phone, 0, len(c.sessions))
			for _, p := range c.sessions {
				ps = append(ps, p)
			}
			c.mu.Unlock()
			for _, p := range ps {
				if err := p.check(now); err != nil {
					p.log.Info("unistim: session ended", "err", err)
					c.drop(p)
				}
			}
		}
	}
}

// routerCtx returns the context and the router of Receive.
func (c *Channel) routerCtx() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// allowed tells if a phone can connect from an address.
//
//   - a: the address of the phone.
func (c *Channel) allowed(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range c.allow {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// attach records a phone with its station. An older session of the
// same phone ends: the phone has a new address.
//
//   - p: the phone.
func (c *Channel) attach(p *phone) {
	c.mu.Lock()
	old := c.phones[p.cfg.MAC]
	c.phones[p.cfg.MAC] = p
	c.mu.Unlock()
	if old != nil && old != p {
		c.drop(old)
	}
}

// drop ends the session of a phone and its station.
//
//   - p: the phone.
func (c *Channel) drop(p *phone) {
	p.mu.Lock()
	cfg := p.cfg
	p.mu.Unlock()
	c.mu.Lock()
	if c.sessions[p.addr] == p {
		delete(c.sessions, p.addr)
	}
	if cfg != nil && c.phones[cfg.MAC] == p {
		delete(c.phones, cfg.MAC)
	}
	c.mu.Unlock()
	p.close()
}

// phoneOf returns the phone of a line user and the line number (from
// 1); nil if the phone is not connected.
//
//   - user: the user.
func (c *Channel) phoneOf(user string) (*phone, uint32) {
	mac, ok := c.users[user]
	if !ok {
		return nil, 0
	}
	c.mu.Lock()
	p := c.phones[mac]
	c.mu.Unlock()
	if p == nil {
		return nil, 0
	}
	for i, l := range p.cfg.Lines {
		if l.User == user {
			return p, uint32(i + 1)
		}
	}
	return nil, 0
}

// userOf returns the user of a target "unistim:<user>".
func userOf(target string) string {
	u, _ := strings.CutPrefix(target, "unistim:")
	return u
}

// Dial rings the line of a user and returns when the phone answers:
// "unistim:<user>". A phone with a call is busy (cause 17); a phone
// that is not connected is absent (cause 20).
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	user := userOf(target)
	if _, ok := c.users[user]; !ok {
		return nil, &module.DialError{Cause: 1, Text: "no unistim line " + target}
	}
	p, inst := c.phoneOf(user)
	if p == nil {
		return nil, &module.DialError{Cause: 20, Text: "unistim: the phone of " + user + " is not connected"}
	}
	return p.st.Dial(ctx, inst, opts)
}

// LocalUser returns the user of a target (module.LocalUsers).
func (c *Channel) LocalUser(target string) (string, bool) {
	u := userOf(target)
	_, ok := c.users[u]
	return u, ok
}

// InCall tells if the phone of a user has a call (module.LineState).
func (c *Channel) InCall(user string) bool {
	p, _ := c.phoneOf(user)
	return p != nil && p.st.Busy()
}

// SetMessageWaiting lights the message bar of the phone of a user when
// the user has new voicemail (module.MessageWaiting).
func (c *Channel) SetMessageWaiting(user string, newMsgs, _ int) {
	if _, ok := c.users[user]; !ok {
		return
	}
	c.mu.Lock()
	c.mwi[user] = newMsgs
	c.mu.Unlock()
	if p, _ := c.phoneOf(user); p != nil {
		p.setMWI()
	}
}

// waiting tells if a user has new voicemail.
func (c *Channel) waiting(user string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mwi[user] > 0
}

// localFor returns the RTP address of D-PBX for a phone: the configured
// address, or the address of the route to the phone.
//
//   - to: the address of the phone.
func (c *Channel) localFor(to netip.AddrPort) netip.Addr {
	if c.rtpAddr.IsValid() {
		return c.rtpAddr
	}
	if u, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to)); err == nil {
		defer u.Close()
		return u.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	}
	return netip.IPv4Unspecified()
}

// stationConfig returns the configuration of the station of a phone.
//
//   - p: the phone.
func (c *Channel) stationConfig(p *phone) station.Config {
	lines := make([]station.LineConfig, len(p.cfg.Lines))
	for i, l := range p.cfg.Lines {
		lines[i] = station.LineConfig{User: l.User, Label: l.Label}
	}
	return station.Config{ID: "unistim-" + p.cfg.MAC, Lines: lines, Context: p.cfg.Context, Digits: c.digits,
		FirstDigit: c.firstDigit, NextDigit: c.nextDigit,
		Addr:   func() guard.Caller { return guard.Caller{Addr: p.addr.Addr()} },
		Router: c.routerCtx, NextRef: func() uint32 { return c.refs.Add(1) }, Log: p.log.With("mac", p.cfg.MAC)}
}

// Close closes the socket and ends the sessions of the phones.
func (c *Channel) Close() error {
	c.mu.Lock()
	conn := c.conn
	ps := make([]*phone, 0, len(c.sessions))
	for _, p := range c.sessions {
		ps = append(ps, p)
	}
	c.mu.Unlock()
	for _, p := range ps {
		c.drop(p)
	}
	if conn == nil {
		return nil
	}
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
