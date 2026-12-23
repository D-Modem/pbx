package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/ppp"
	"github.com/D-Modem/pbx/protocol/ppp/pool"
	"github.com/D-Modem/pbx/protocol/ppp/tun"
	"github.com/D-Modem/pbx/service/clients"
)

// pppConfig is the "ppp" object of the configuration file: the PPP
// server that "dpbx -ppp" runs on a modem call.
type pppConfig struct {
	// Auth is "chap" (the default), "pap" or "none".
	Auth string `json:"auth"`
	// Local is the address of the server side of each link.
	Local string `json:"local"`
	// Pool is the range of caller addresses, for example
	// "10.77.0.10-10.77.0.99".
	Pool string `json:"pool"`
	// DNS are at most two DNS servers for the callers.
	DNS []string `json:"dns"`
	// MTU of the interface; 0 is 1500.
	MTU int `json:"mtu"`
	// Interface is the name of the TUN interface; "%d" is a number.
	// The default is "dpbx%d".
	Interface string `json:"interface"`
	// LockDir has the lock files of the pool. The default is
	// /run/dpbx/ppp.
	LockDir string `json:"lock_dir"`
	// Users maps a user name to its password.
	Users map[string]string `json:"users"`
	// Clients lets the users of the BBS log in, from the users table of
	// the database in "store" (clients.md). It needs auth "pap": the
	// BBS keeps only password hashes. Users stays first.
	Clients bool `json:"clients"`
	// Limits are the time and data limits of the clients; nil for none.
	Limits *clients.Limits `json:"limits"`
}

// pppSettings is a checked pppConfig.
type pppSettings struct {
	auth        string
	local       netip.Addr
	first, last netip.Addr
	dns         []netip.Addr
	mtu         int
	iface       string
	lockDir     string
	users       map[string]string
	clients     bool
}

// check validates the configuration and fills the defaults.
func (c *pppConfig) check() (*pppSettings, error) {
	s := &pppSettings{mtu: c.MTU, iface: c.Interface, lockDir: c.LockDir, users: c.Users, clients: c.Clients}
	switch c.Auth {
	case "", "chap":
		s.auth = ppp.AuthCHAP
	case "pap":
		s.auth = ppp.AuthPAP
	case "none":
		s.auth = ppp.AuthNone
	default:
		return nil, fmt.Errorf("ppp: auth %q: use chap, pap or none", c.Auth)
	}
	var err error
	if s.local, err = netip.ParseAddr(c.Local); err != nil || !s.local.Is4() {
		return nil, fmt.Errorf("ppp: local %q is not an IPv4 address", c.Local)
	}
	lo, hi, ok := strings.Cut(c.Pool, "-")
	if !ok {
		hi = lo
	}
	if s.first, err = netip.ParseAddr(strings.TrimSpace(lo)); err == nil {
		s.last, err = netip.ParseAddr(strings.TrimSpace(hi))
	}
	if err != nil || !s.first.Is4() || !s.last.Is4() || s.last.Less(s.first) {
		return nil, fmt.Errorf("ppp: pool %q: use first-last, for example 10.77.0.10-10.77.0.99", c.Pool)
	}
	if len(c.DNS) > 2 {
		return nil, errors.New("ppp: at most two dns servers")
	}
	for _, d := range c.DNS {
		a, err := netip.ParseAddr(d)
		if err != nil || !a.Is4() {
			return nil, fmt.Errorf("ppp: dns %q is not an IPv4 address", d)
		}
		s.dns = append(s.dns, a)
	}
	if s.mtu == 0 {
		s.mtu = 1500
	}
	if s.mtu < 576 || s.mtu > 1500 {
		return nil, fmt.Errorf("ppp: mtu %d: use 576 to 1500", s.mtu)
	}
	if s.iface == "" {
		s.iface = "dpbx%d"
	}
	if s.lockDir == "" {
		s.lockDir = "/run/dpbx/ppp"
	}
	if s.clients && s.auth != ppp.AuthPAP {
		return nil, errors.New(`ppp: clients needs auth "pap": the BBS keeps only password hashes, and CHAP needs the password`)
	}
	if s.auth != ppp.AuthNone && len(s.users) == 0 && !s.clients {
		return nil, errors.New("ppp: no users for the authentication")
	}
	return s, nil
}

// runPPP runs one PPP link on a byte stream, normally the pty of a
// modem call, until the caller hangs up or ctx ends. When IP is up, it
// opens a TUN interface for the caller and copies the packets.
//
//   - cfg: the "ppp" object of the configuration file.
//   - cl: the client directory (ppp "clients"): it checks the
//     passwords of BBS users and keeps the session in the usage
//     history. nil if the configuration does not use the clients.
//   - in, out: the stream; standard input and output for a modem call.
func runPPP(ctx context.Context, cfg *pppConfig, cl pppClients, in, out *os.File, log *slog.Logger) error {
	if cfg == nil {
		return errors.New("ppp: the configuration has no \"ppp\" object")
	}
	s, err := cfg.check()
	if err != nil {
		return err
	}
	if s.clients && cl == nil {
		return errors.New(`ppp: clients needs the "store" object`)
	}
	restore, err := makeRaw(in)
	if err != nil {
		return fmt.Errorf("ppp: raw mode: %w", err)
	}
	defer restore()

	p, err := pool.New(s.lockDir, s.first, s.last)
	if err != nil {
		return err
	}
	lease, err := p.Take()
	if err != nil {
		return err
	}
	defer lease.Release()
	log = log.With("caller", lease.Addr)

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	n := &tunNet{ctx: ctx, s: s, log: log}
	var onlineID int64
	if cl != nil {
		n.onUp = func(l *ppp.Link) {
			onlineID = cl.GoOnline(n.session(time.Time{}))
			var beat func() bool
			if id := onlineID; id != 0 {
				beat = func() bool { return cl.Beat(id, int64(l.BytesIn.Load()), int64(l.BytesOut.Load())) }
			}
			go enforce(ctx, l, cl.Allowance(l.User()), beat, stop, beatEvery, log)
		}
	}
	err = ppp.Serve(ctx, struct {
		io.Reader
		io.Writer
	}{in, out}, ppp.Config{
		Auth:   s.auth,
		Secret: func(u string) (string, bool) { pw, ok := s.users[u]; return pw, ok },
		Check:  check(cl),
		Local:  s.local, Remote: lease.Addr, DNS: s.dns,
		OnUp: n.up, OnDown: n.down, Log: log,
	})
	n.down(nil)
	if cl != nil && n.link != nil {
		if onlineID != 0 {
			cl.GoOffline(onlineID)
		}
		cl.Record(n.session(time.Now()))
	}
	return err
}

// pppClients is what "dpbx -ppp" uses from the client directory.
type pppClients interface {
	// Check checks the PAP password of a client.
	Check(user, password string) bool
	// Record keeps a session in the usage history.
	Record(s clients.Session)
	// Allowance returns what a client that Check accepted can use.
	Allowance(user string) clients.Allowance
	// GoOnline adds the session to the online list and returns its ID,
	// or 0 if it is not in the list.
	GoOnline(s clients.Session) int64
	// Beat updates the session in the online list, and tells if a
	// sysop asked to end it.
	Beat(id, in, out int64) bool
	// GoOffline removes the session from the online list.
	GoOffline(id int64)
}

// beatEvery is how often "dpbx -ppp" updates the online list and
// compares the bytes with the allowance.
const beatEvery = 5 * time.Second

// enforce ends the session when the client has used its allowance (the
// time, or the bytes in both directions), or when a sysop asks for it.
// It returns when ctx ends.
//
//   - l: the link, after IP went up.
//   - a: the allowance of the client.
//   - beat: updates the online list and tells if a sysop asked to end
//     the session; nil for none.
//   - stop: ends the session.
//   - every: how often to call beat and compare the bytes.
func enforce(ctx context.Context, l *ppp.Link, a clients.Allowance, beat func() bool, stop context.CancelFunc, every time.Duration, log *slog.Logger) {
	var timeUp <-chan time.Time
	if a.HasTime {
		t := time.NewTimer(a.Time)
		defer t.Stop()
		timeUp = t.C
	}
	var tick <-chan time.Time
	if a.HasBytes || beat != nil {
		t := time.NewTicker(every)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeUp:
			log.Info("ppp: the client used the time of today; the session ends", "user", l.User())
			stop()
			return
		case <-tick:
			if beat != nil && beat() {
				log.Info("ppp: a sysop ended the session", "user", l.User())
				stop()
				return
			}
			if a.HasBytes && int64(l.BytesIn.Load()+l.BytesOut.Load()) >= a.Bytes {
				log.Info("ppp: the client used the data of this month; the session ends", "user", l.User())
				stop()
				return
			}
		}
	}
}

// check returns the PAP check of cl, or nil if cl is nil.
func check(cl pppClients) func(user, password string) bool {
	if cl == nil {
		return nil
	}
	return cl.Check
}

// session returns the session of the link that went up, with the line
// details that the modem worker gives in the environment.
//
//   - end: the end of the session.
func (n *tunNet) session(end time.Time) clients.Session {
	link := strings.Trim(os.Getenv("DMODEM_PROTOCOL")+"/"+os.Getenv("DMODEM_COMPRESSION"), "/")
	return clients.Session{
		Client: n.link.User(), Caller: os.Getenv("DMODEM_CALLERID"), Protocol: "ppp",
		Address: n.link.Remote().String(), Started: n.started, Ended: end,
		Rate: os.Getenv("DMODEM_RATE"), Modulation: os.Getenv("DMODEM_MODULATION"), Link: link,
		BytesIn: int64(n.link.BytesIn.Load()), BytesOut: int64(n.link.BytesOut.Load()),
	}
}

// tunNet connects a PPP link to a TUN interface while IP is up.
type tunNet struct {
	ctx context.Context
	s   *pppSettings
	log *slog.Logger

	mu   sync.Mutex
	dev  *tun.Device
	done chan struct{} // closed when Forward returns

	link    *ppp.Link         // the link after IP went up; nil before
	started time.Time         // when IP went up
	onUp    func(l *ppp.Link) // runs once when IP goes up; nil for none
}

// up opens the interface and starts the copy. It runs in the link
// goroutine, so it does not wait.
func (n *tunNet) up(l *ppp.Link) {
	n.mu.Lock()
	first := n.link == nil
	if first {
		n.link, n.started = l, time.Now()
	}
	n.mu.Unlock()
	if first && n.onUp != nil {
		n.onUp(l)
	}
	dev, err := tun.Open(tun.Config{Name: n.s.iface, Local: l.Local(), Remote: l.Remote(), MTU: n.s.mtu})
	if err != nil {
		n.log.Error("ppp: no interface for the caller", "err", err)
		return
	}
	n.log.Info("ppp: interface up", "interface", dev.Name(), "user", l.User())
	done := make(chan struct{})
	n.mu.Lock()
	n.dev, n.done = dev, done
	n.mu.Unlock()
	go func() {
		defer close(done)
		if err := ppp.Forward(n.ctx, l, dev); err != nil && !errors.Is(err, ppp.ErrDown) && !errors.Is(err, os.ErrClosed) {
			n.log.Debug("ppp: forward", "err", err)
		}
	}()
}

// down closes the interface. The kernel then removes its route.
func (n *tunNet) down(*ppp.Link) {
	n.mu.Lock()
	dev, done := n.dev, n.done
	n.dev = nil
	n.mu.Unlock()
	if dev == nil {
		return
	}
	dev.Close()
	<-done
}
