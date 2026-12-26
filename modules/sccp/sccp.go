// Package sccp is the channel driver of Cisco SCCP (Skinny) phones
// (channel.sccp), for example the 7940, 7960 and 7970 with the SCCP
// firmware. D-PBX is the call manager: each phone registers over TCP
// with its device name (SEP and its MAC address), and D-PBX gives it its
// lines, its speed dials, the dial tone, the ring and the call states.
// The audio is RTP between the phone and D-PBX. The messages come from
// package protocol/sccp.
package sccp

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
	"github.com/D-Modem/pbx/protocol/sccp"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "sccp" object of the configuration file.
type Config struct {
	// Addr is the TCP address to listen on; default "0.0.0.0:2000".
	Addr string `json:"addr,omitempty"`
	// Devices are the phones that can register.
	Devices []DeviceConfig `json:"devices"`
	// Codecs are the codecs in order of preference: PCMU and PCMA;
	// default PCMU, PCMA. A phone gets the first codec that it has.
	Codecs []string `json:"codecs,omitempty"`
	// Allow are the address prefixes that phones can register from;
	// default the private address ranges. SCCP has no password: the
	// device name and the address are the only checks.
	Allow []string `json:"allow,omitempty"`
	// KeepAlive is the time between two keep-alive messages of a phone,
	// in seconds; default 30. A phone that sends nothing for three
	// times this time is lost.
	KeepAlive int `json:"keepalive,omitempty"`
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

// DeviceConfig is one phone.
type DeviceConfig struct {
	// Name is the device name: "SEP" and the 12 hex digits of the MAC
	// address, for example "SEP001122334455".
	Name string `json:"name"`
	// Lines are the line buttons of the phone, from the top. A phone
	// needs at least one line.
	Lines []LineConfig `json:"lines"`
	// SpeedDials are the speed dial buttons, after the lines.
	SpeedDials []SpeedDial `json:"speeddials,omitempty"`
	// Context is the dialplan context of the calls of the phone; empty
	// for the default context of users.
	Context string `json:"context,omitempty"`
}

// LineConfig is one line button.
type LineConfig struct {
	// User is the local user (the extension) of the line, for example
	// "201". "sccp:<user>" rings it, and the calls of the line come
	// from it.
	User string `json:"user"`
	// Label is the text next to the button and the caller name; default
	// User.
	Label string `json:"label,omitempty"`
}

// SpeedDial is one speed dial button.
type SpeedDial struct {
	Number string `json:"number"`
	Label  string `json:"label,omitempty"`
}

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.sccp"}

// privateRanges are the default Allow prefixes.
var privateRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"}

// codecs are the codecs that the configuration can name.
var codecs = map[string]codec{
	"PCMU": {sccp.CodecULaw, media.G711u20, 0},
	"PCMA": {sccp.CodecALaw, media.G711a20, 8},
}

// codec is an audio codec of the phones.
type codec struct {
	id     uint32 // the SCCP number
	format media.Format
	pt     uint8 // the RTP payload type
}

// Channel is the SCCP channel driver.
type Channel struct {
	cfg        Config
	log        *slog.Logger
	allow      []netip.Prefix
	prefer     []codec
	digits     digitmap.Map
	firstDigit time.Duration
	nextDigit  time.Duration
	keepAlive  time.Duration
	devices    map[string]*DeviceConfig // by device name
	users      map[string]string        // the device name of each line user
	refs       atomic.Uint32            // the last call reference

	mu     sync.Mutex
	ln     net.Listener
	ctx    context.Context // set by Receive; nil before
	router module.Router
	phones map[string]*phone // the registered phones, by device name
	mwi    map[string]int    // the new voicemail of each user
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "sccp": "sccp:<user>" rings the line of a user.
func (*Channel) Scheme() string { return "sccp" }

// New checks the configuration and makes the channel. Receive opens the
// TCP socket.
//
//   - cfg: the configuration.
//   - log: the logger; nil for the default.
func New(cfg Config, log *slog.Logger) (*Channel, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Channel{cfg: cfg, log: log, devices: map[string]*DeviceConfig{}, users: map[string]string{},
		phones: map[string]*phone{}, mwi: map[string]int{}}
	if c.cfg.Addr == "" {
		c.cfg.Addr = fmt.Sprintf("0.0.0.0:%d", sccp.Port)
	}
	allow := cfg.Allow
	if allow == nil {
		allow = privateRanges
	}
	for _, a := range allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return nil, fmt.Errorf("sccp: allow: %w", err)
		}
		c.allow = append(c.allow, p)
	}
	names := cfg.Codecs
	if len(names) == 0 {
		names = []string{"PCMU", "PCMA"}
	}
	for _, n := range names {
		cd, ok := codecs[strings.ToUpper(n)]
		if !ok {
			return nil, fmt.Errorf("sccp: unknown codec %q", n)
		}
		c.prefer = append(c.prefer, cd)
	}
	dm, err := digitmap.New(cfg.DigitMap)
	if err != nil {
		return nil, fmt.Errorf("sccp: %w", err)
	}
	c.digits = dm
	c.firstDigit = seconds(cfg.FirstDigit, 15)
	c.nextDigit = seconds(cfg.NextDigit, 4)
	c.keepAlive = seconds(cfg.KeepAlive, 30)
	if c.cfg.DSCP == 0 {
		c.cfg.DSCP = 46
	}
	for i := range c.cfg.Devices {
		d := &c.cfg.Devices[i]
		d.Name = strings.ToUpper(d.Name)
		if !validName(d.Name) {
			return nil, fmt.Errorf("sccp: device %q: the name must be SEP and 12 hex digits", d.Name)
		}
		if c.devices[d.Name] != nil {
			return nil, fmt.Errorf("sccp: device %q is twice", d.Name)
		}
		if len(d.Lines) == 0 {
			return nil, fmt.Errorf("sccp: device %q has no lines", d.Name)
		}
		for _, l := range d.Lines {
			if l.User == "" || strings.ContainsAny(l.User, "@:") {
				return nil, fmt.Errorf("sccp: device %q: a line user must not be empty or have @ or :", d.Name)
			}
			if other, ok := c.users[l.User]; ok {
				return nil, fmt.Errorf("sccp: user %q is on devices %q and %q", l.User, other, d.Name)
			}
			c.users[l.User] = d.Name
		}
		c.devices[d.Name] = d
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

// validName tells if a device name is "SEP" and 12 hex digits.
func validName(n string) bool {
	hex, ok := strings.CutPrefix(n, "SEP")
	if !ok || len(hex) != 12 {
		return false
	}
	for _, r := range hex {
		if !strings.ContainsRune("0123456789ABCDEF", r) {
			return false
		}
	}
	return true
}

// Listen opens the TCP socket. Receive calls it if it is not open; a
// test calls it first to learn the port.
func (c *Channel) Listen() (net.Addr, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ln == nil {
		ln, err := net.Listen("tcp", c.cfg.Addr)
		if err != nil {
			return nil, fmt.Errorf("sccp: %w", err)
		}
		c.ln = ln
	}
	return c.ln.Addr(), nil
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
			c.log.Warn("sccp: accept", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go c.serve(ctx, conn)
	}
}

// routerCtx returns the context and the router of Receive.
func (c *Channel) routerCtx() (context.Context, module.Router) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx, c.router
}

// allowed tells if a phone can connect from an address.
func (c *Channel) allowed(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range c.allow {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// attach records a registered phone. An older session of the same
// device ends: the phone restarted.
func (c *Channel) attach(p *phone) {
	c.mu.Lock()
	old := c.phones[p.dev.Name]
	c.phones[p.dev.Name] = p
	c.mu.Unlock()
	if old != nil {
		old.conn.Close()
	}
}

// detach removes a phone whose session ended.
func (c *Channel) detach(p *phone) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phones[p.dev.Name] == p {
		delete(c.phones, p.dev.Name)
	}
}

// phoneOf returns the registered phone of a line user, and the line
// instance (from 1); nil if the phone is not registered.
func (c *Channel) phoneOf(user string) (*phone, uint32) {
	name, ok := c.users[user]
	if !ok {
		return nil, 0
	}
	c.mu.Lock()
	p := c.phones[name]
	c.mu.Unlock()
	if p == nil {
		return nil, 0
	}
	for i, l := range p.dev.Lines {
		if l.User == user {
			return p, uint32(i + 1)
		}
	}
	return nil, 0
}

// userOf returns the user of a target "sccp:<user>".
func userOf(target string) string {
	u, _ := strings.CutPrefix(target, "sccp:")
	return u
}

// Dial rings the line of a user and returns when the phone answers:
// "sccp:<user>". A phone with a call is busy (cause 17); a phone that
// is not registered is absent (cause 20).
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	user := userOf(target)
	if _, ok := c.users[user]; !ok {
		return nil, &module.DialError{Cause: 1, Text: "no sccp line " + target}
	}
	p, inst := c.phoneOf(user)
	if p == nil {
		return nil, &module.DialError{Cause: 20, Text: "sccp: the phone of " + user + " is not registered"}
	}
	return p.dial(ctx, inst, opts)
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

// SetMessageWaiting lights the message lamp of the phone of a user
// when the user has new voicemail (module.MessageWaiting).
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

// stationConfig returns the configuration of the station of a phone.
//
//   - d: the device.
//   - log: the logger of the phone.
//   - addr: gives the address of the phone for the caller of its calls.
func (c *Channel) stationConfig(d *DeviceConfig, log *slog.Logger, addr func() guard.Caller) station.Config {
	lines := make([]station.LineConfig, len(d.Lines))
	for i, l := range d.Lines {
		lines[i] = station.LineConfig{User: l.User, Label: l.Label}
	}
	return station.Config{ID: "sccp-" + d.Name, Lines: lines, Context: d.Context, Digits: c.digits,
		FirstDigit: c.firstDigit, NextDigit: c.nextDigit, Addr: addr, Router: c.routerCtx,
		NextRef: func() uint32 { return c.refs.Add(1) }, Log: log}
}

// Close closes the socket and ends the sessions of the phones.
func (c *Channel) Close() error {
	c.mu.Lock()
	ln := c.ln
	phones := make([]*phone, 0, len(c.phones))
	for _, p := range c.phones {
		phones = append(phones, p)
	}
	c.mu.Unlock()
	for _, p := range phones {
		p.conn.Close()
	}
	if ln == nil {
		return nil
	}
	if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
