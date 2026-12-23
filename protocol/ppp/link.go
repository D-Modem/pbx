package ppp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"sync/atomic"
	"time"
)

// Config is the configuration of one PPP link. A link with no User is
// a server: it can ask the peer to authenticate, and it gives the peer
// its address. A link with a User is a client.
type Config struct {
	// Auth is the authentication that a server asks for: AuthPAP,
	// AuthCHAP or AuthNone.
	Auth string
	// Secret returns the password of a user, for PAP and CHAP.
	Secret func(user string) (string, bool)
	// Check checks a PAP password, for a user that Secret does not
	// know. Use it for a directory that keeps only password hashes
	// (CHAP needs the clear password). It can be slow: it runs in the
	// goroutine of the link. Nil for none.
	Check func(user, password string) bool
	// Name is the name of the server in a CHAP challenge. The default
	// is "dpbx".
	Name string
	// Local is the IP address of this side. Remote is the address that
	// a server gives to the peer.
	Local, Remote netip.Addr
	// DNS are the DNS servers that a server gives (RFC 1877), at most
	// two.
	DNS []netip.Addr

	// User and Password are the account of a client.
	User, Password string

	// OnUp is called when IP can go through the link, and OnDown when
	// it cannot any more. They run in the goroutine of the link and
	// must not block. Use ReadPacket and WritePacket in other
	// goroutines.
	OnUp, OnDown func(l *Link)

	Log *slog.Logger

	restart time.Duration // the restart timer; tests make it shorter
}

// Errors that Serve returns.
var (
	ErrTerminated = errors.New("ppp: the peer closed the link")
	ErrNoAnswer   = errors.New("ppp: the peer did not negotiate")
	ErrDown       = errors.New("ppp: IP is not up")
)

// AuthError tells that the authentication failed.
type AuthError struct{ Reason string }

// Error returns the reason.
func (e *AuthError) Error() string { return "ppp: " + e.Reason }

// tickInterval is how often the link runs its timers.
const tickInterval = 100 * time.Millisecond

// Link is one PPP link. Serve makes it and runs it.
type Link struct {
	cfg Config
	log *slog.Logger
	r   *Reader
	w   *Writer

	lcp     *fsm
	lcpOpts *lcp
	ipcp    *fsm
	ipOpts  *ipcp
	auth    *authenticator

	user   string     // the user that the server accepted
	local  netip.Addr // the addresses when IPCP is open
	remote netip.Addr
	ipOpen atomic.Bool
	in     chan []byte   // IPv4 packets from the peer
	done   chan struct{} // closed when the link ends
	err    error         // why the link ended
	rejID  byte          // the identifier of the last Protocol-Reject

	// Counters of the IP packets and bytes in each direction.
	PacketsIn, PacketsOut, BytesIn, BytesOut atomic.Uint64
}

// Serve runs a PPP link on a byte stream until the link ends or ctx
// ends. When ctx ends, it sends LCP Terminate-Request and returns nil.
//
//   - rw: the byte stream, for example the data of a modem call.
//   - cfg: the configuration of the link.
func Serve(ctx context.Context, rw io.ReadWriter, cfg Config) error {
	if cfg.Name == "" {
		cfg.Name = "dpbx"
	}
	if cfg.restart == 0 {
		cfg.restart = restartTime
	}
	if len(cfg.DNS) > 2 {
		return errors.New("ppp: at most two DNS servers")
	}
	switch cfg.Auth {
	case AuthNone, AuthPAP, AuthCHAP:
	default:
		return fmt.Errorf("ppp: unknown authentication %q", cfg.Auth)
	}
	l := &Link{cfg: cfg, log: cfg.Log, r: NewReader(rw), w: NewWriter(rw),
		in: make(chan []byte, 64), done: make(chan struct{})}
	if l.log == nil {
		l.log = slog.New(slog.DiscardHandler)
	}
	l.lcpOpts, l.ipOpts = newLCP(l), newIPCP(l)
	l.lcp = newFSM(ProtoLCP, l.lcpOpts, l.sendControl, cfg.restart)
	l.ipcp = newFSM(ProtoIPCP, l.ipOpts, l.sendControl, cfg.restart)
	defer close(l.done)
	return l.run(ctx)
}

// server tells if the link is a server.
func (l *Link) server() bool { return l.cfg.User == "" }

// frame is one frame from the reader goroutine, or the error that
// stopped it.
type frame struct {
	b   []byte
	err error
}

// run is the loop of the link. All protocol state changes in this
// goroutine.
func (l *Link) run(ctx context.Context) error {
	frames := make(chan frame, 16)
	readCtx, stopRead := context.WithCancel(context.Background())
	defer stopRead()
	go l.readFrames(readCtx, frames)

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	l.lcp.open(time.Now())
	closing := ctx.Done()
	stopped := false // ctx ended, and the link is closing
	var giveUp <-chan time.Time
	for {
		select {
		case <-closing:
			closing, stopped = nil, true // close once, then wait for the answer
			l.lcp.close(time.Now())
			giveUp = time.After(2 * l.cfg.restart)
		case <-giveUp:
			l.ipDown()
			return nil
		case now := <-ticker.C:
			l.lcp.tick(now)
			l.ipcp.tick(now)
			if l.auth != nil {
				l.auth.tick(now)
			}
		case f := <-frames:
			if f.err != nil {
				l.ipDown()
				if stopped {
					return nil
				}
				return f.err
			}
			l.input(f.b, time.Now())
		}
		if l.lcp.finished {
			l.ipDown()
			switch {
			case stopped:
				return nil // ctx ended, and the peer answered
			case l.err != nil:
				return l.err
			case l.lcp.state == stateStopped && l.lcp.retries <= 0:
				return ErrNoAnswer
			}
			return ErrTerminated
		}
	}
}

// readFrames reads frames and gives a copy of each to the loop. It
// stops at the first read error.
func (l *Link) readFrames(ctx context.Context, out chan<- frame) {
	for {
		b, err := l.r.ReadFrame()
		if err != nil {
			b = nil
		} else {
			b = append([]byte(nil), b...)
		}
		select {
		case out <- frame{b, err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// input dispatches one frame by its protocol.
func (l *Link) input(f []byte, now time.Time) {
	proto, info, err := splitFrame(f)
	if err != nil {
		return
	}
	if proto != ProtoLCP && !l.lcp.opened() {
		return // RFC 1661: only LCP before the link is open
	}
	switch proto {
	case ProtoLCP:
		if c, err := parseControl(info); err == nil {
			l.lcp.input(c, now)
		}
	case ProtoPAP, ProtoCHAP:
		if c, err := parseControl(info); err == nil && l.auth != nil && l.auth.protocol() == proto {
			l.auth.input(c)
		}
	case ProtoIPCP:
		if c, err := parseControl(info); err == nil && l.networkPhase() {
			l.ipcp.input(c, now)
			if l.ipcp.finished && l.lcp.opened() {
				l.lcp.close(now) // the peer stopped IP: end the link
			}
		}
	case ProtoIPv4:
		if !l.ipOpen.Load() {
			return
		}
		l.PacketsIn.Add(1)
		l.BytesIn.Add(uint64(len(info)))
		select {
		case l.in <- append([]byte(nil), info...):
		default: // the network side is slow: drop, as a router does
		}
	default:
		// IPv6, compression and all other protocols.
		b := append([]byte{byte(proto >> 8), byte(proto)}, info...)
		l.rejID++
		l.sendControl(ProtoLCP, control{code: codeProtoRej, id: l.rejID, data: b})
	}
}

// networkPhase tells if the authentication is done, so that IPCP can
// run.
func (l *Link) networkPhase() bool {
	return l.lcp.opened() && (l.auth == nil || l.auth.done && l.err == nil)
}

// sendControl sends a control packet.
func (l *Link) sendControl(proto uint16, c control) {
	b := c.append(appendFrame(nil, proto))
	if err := l.w.WriteFrame(b); err != nil {
		l.log.Debug("ppp: write", "err", err)
	}
}

// lcpUp starts the authentication or IPCP.
func (l *Link) lcpUp() {
	now := time.Now()
	switch {
	case l.server() && l.cfg.Auth != AuthNone:
		l.auth = newAuthenticator(l, l.cfg.Auth, true)
	case !l.server() && l.lcpOpts.peerAuth != AuthNone:
		l.auth = newAuthenticator(l, l.lcpOpts.peerAuth, false)
	default:
		l.ipcp.open(now)
		return
	}
	l.auth.start(now)
}

// lcpDown stops IPCP and the authentication.
func (l *Link) lcpDown() {
	if l.ipcp.opened() {
		l.ipOpts.down()
	}
	l.ipcp.stop(stateClosed)
	l.auth = nil
}

// authOK starts IPCP after the authentication.
func (l *Link) authOK(user string) {
	if user != "" {
		l.user = user
		l.log.Info("ppp: authenticated", "user", user)
	}
	l.ipcp.open(time.Now())
}

// authFailed ends the link.
func (l *Link) authFailed(reason string) {
	l.log.Warn("ppp: authentication failed", "reason", reason)
	l.err = &AuthError{Reason: reason}
	l.lcp.close(time.Now())
}

// ipUp tells the network side that IP is up.
func (l *Link) ipUp(local, remote netip.Addr) {
	l.local, l.remote = local, remote
	l.ipOpen.Store(true)
	l.log.Info("ppp: IP up", "local", local, "remote", remote, "user", l.user)
	if l.cfg.OnUp != nil {
		l.cfg.OnUp(l)
	}
}

// ipDown tells the network side that IP is down.
func (l *Link) ipDown() {
	if !l.ipOpen.Swap(false) {
		return
	}
	l.log.Info("ppp: IP down", "in", l.BytesIn.Load(), "out", l.BytesOut.Load())
	if l.cfg.OnDown != nil {
		l.cfg.OnDown(l)
	}
}

// User returns the user that the server accepted, or "" with no
// authentication.
func (l *Link) User() string { return l.user }

// Local returns the IP address of this side, after IPCP opens.
func (l *Link) Local() netip.Addr { return l.local }

// DNS returns the DNS servers that the server gave to a client, or
// the servers that a server gives.
func (l *Link) DNS() [2]netip.Addr { return l.ipOpts.dns }

// Remote returns the IP address of the peer, after IPCP opens.
func (l *Link) Remote() netip.Addr { return l.remote }

// ReadPacket returns the next IPv4 packet from the peer. It returns
// ErrDown after the link ends.
func (l *Link) ReadPacket(ctx context.Context) ([]byte, error) {
	select {
	case p := <-l.in:
		return p, nil
	case <-l.done:
		return nil, ErrDown
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WritePacket sends an IPv4 packet to the peer. It returns ErrDown if
// IP is not up.
func (l *Link) WritePacket(p []byte) error {
	if !l.ipOpen.Load() {
		return ErrDown
	}
	l.PacketsOut.Add(1)
	l.BytesOut.Add(uint64(len(p)))
	return l.w.WriteFrame(append(appendFrame(make([]byte, 0, 4+len(p)), ProtoIPv4), p...))
}
