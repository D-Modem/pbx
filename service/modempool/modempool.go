// Package modempool is the dial-out modem pool of D-PBX (a modem
// server). A computer on the network connects with Telnet or a raw TCP
// connection, and gets a modem with AT commands: the Go modem of
// D-Modem. ATD makes a call through the switch, for example to a SIP
// trunk, and the modem runs on the audio of the call.
package modempool

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	dmodem "github.com/D-Modem/dmodem-go"
	"github.com/D-Modem/dmodem-go/at"
	"github.com/D-Modem/dmodem-go/g711"
	"github.com/D-Modem/dmodem-go/pump"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "modem_pool" object of the configuration.
type Config struct {
	// Listen is the TCP address of the pool, for example
	// "0.0.0.0:2323".
	Listen string `json:"listen"`
	// Mode is "telnet" (the default), with the Telnet options, or
	// "raw" for a plain TCP connection, for example of a virtual serial
	// port program.
	Mode string `json:"mode"`
	// Modems is the number of modems: the connections at the same
	// time. Default 4.
	Modems int `json:"modems"`
	// Target is what to dial; "{number}" is the dialled number, for
	// example "sip:{number}@pstn".
	Target string `json:"target"`
	// Caller is the user of the calls, for the toll fraud policy and
	// the caller ID. A user that logs in makes the calls as that user,
	// when UserCaller is on.
	Caller string `json:"caller"`
	// UserCaller makes the calls of a user that logged in as that
	// user, not as Caller.
	UserCaller bool `json:"user_caller"`
	// Clients are the IP address prefixes that can connect with no log
	// in, for example ["10.0.0.0/8"]. The other clients must log in
	// with Users.
	Clients []string `json:"clients"`
	// Users are the user names and passwords of the log in.
	Users map[string]string `json:"users"`
	// Numbers are the prefixes of the numbers that the modems can dial,
	// for example ["1", "+1"]. Empty: all numbers that the toll fraud
	// policy lets Caller dial.
	Numbers []string `json:"numbers"`
	// Init are AT commands that each modem runs before the client
	// gets it, for example "AT+MS=V34". Their results are not sent.
	Init string `json:"init"`
	// Ring is the most time in seconds that a call rings. Default 60.
	// S7 of the modem can end the call before.
	Ring int `json:"ring"`
	// Idle is the time in seconds with no data and no call before the
	// pool ends a connection. Default 600.
	Idle int `json:"idle"`
	// Banner is the text after the connection, for example the name of
	// the pool; empty for none.
	Banner string `json:"banner"`
}

// Dialer makes the calls of the modems: the switch of D-PBX.
type Dialer interface {
	Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error)
}

// Pool is the modem pool.
type Pool struct {
	cfg     Config
	clients []netip.Prefix
	sw      Dialer
	log     *slog.Logger
	slots   chan struct{} // a token for each modem in use

	mu     sync.Mutex
	active map[*session]struct{}
}

// New checks a configuration and returns its pool.
//
//   - cfg: the "modem_pool" object.
//   - sw: makes the calls.
//   - log: the logger.
func New(cfg Config, sw Dialer, log *slog.Logger) (*Pool, error) {
	switch {
	case cfg.Listen == "":
		return nil, errors.New(`modem_pool: "listen" is empty`)
	case !strings.Contains(cfg.Target, "{number}"):
		return nil, errors.New(`modem_pool: the target has no "{number}"`)
	case cfg.Caller == "":
		return nil, errors.New(`modem_pool: no "caller"`)
	case len(cfg.Clients) == 0 && len(cfg.Users) == 0:
		return nil, errors.New(`modem_pool: set "clients" or "users": anyone could make calls`)
	}
	switch cfg.Mode {
	case "":
		cfg.Mode = "telnet"
	case "telnet", "raw":
	default:
		return nil, fmt.Errorf("modem_pool: mode %q is not telnet or raw", cfg.Mode)
	}
	p := &Pool{cfg: cfg, sw: sw, log: log, active: make(map[*session]struct{})}
	for _, s := range cfg.Clients {
		pre, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return nil, fmt.Errorf("modem_pool: client %q: %w", s, err)
			}
			pre = netip.PrefixFrom(a, a.BitLen())
		}
		p.clients = append(p.clients, pre)
	}
	if p.cfg.Modems <= 0 {
		p.cfg.Modems = 4
	}
	if p.cfg.Ring <= 0 {
		p.cfg.Ring = 60
	}
	if p.cfg.Idle <= 0 {
		p.cfg.Idle = 600
	}
	p.slots = make(chan struct{}, p.cfg.Modems)
	return p, nil
}

// Status is the state of one modem in use, for the logs and the API.
type Status struct {
	Client string    // the address of the client
	User   string    // the user that logged in; "" for none
	Number string    // the number of the call; "" with no call
	State  string    // "idle", "dialling" or "online"
	Since  time.Time // the connection
}

// Modems returns the state of the modems in use.
func (p *Pool) Modems() []Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Status, 0, len(p.active))
	for s := range p.active {
		out = append(out, s.status())
	}
	return out
}

// Serve takes connections until the listener closes. ctx ends the
// sessions.
func (p *Pool) Serve(ctx context.Context, ln net.Listener) error {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer nc.Close()
			if err := p.Session(ctx, nc); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				p.log.Info("modem_pool: session ended", "client", nc.RemoteAddr().String(), "err", err)
			}
		}()
	}
}

// trusted tells if a client address can connect with no log in.
func (p *Pool) trusted(addr net.Addr) bool {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return false
	}
	a := ap.Addr().Unmap()
	for _, pre := range p.clients {
		if pre.Contains(a) {
			return true
		}
	}
	return false
}

// allowed tells if a modem can dial a number.
func (p *Pool) allowed(number string) bool {
	if len(p.cfg.Numbers) == 0 {
		return true
	}
	for _, pre := range p.cfg.Numbers {
		if strings.HasPrefix(number, pre) {
			return true
		}
	}
	return false
}

// Session serves one client: the log in, then a modem until the client
// goes, or until the time with no activity ends.
//
//   - nc: the connection of the client.
func (p *Pool) Session(ctx context.Context, nc net.Conn) error {
	var in io.Reader = nc
	var out io.Writer = nc
	if p.cfg.Mode == "telnet" {
		if _, err := nc.Write(telnetStart); err != nil {
			return err
		}
		in, out = &telnetReader{r: nc, w: nc}, &telnetWriter{w: nc}
	}
	br := bufio.NewReader(in)
	user := ""
	if !p.trusted(nc.RemoteAddr()) {
		var err error
		if user, err = p.login(nc, br, out); err != nil {
			return err
		}
	}
	select {
	case p.slots <- struct{}{}:
	default:
		io.WriteString(out, "\r\nNO MODEM IS FREE\r\n")
		p.log.Info("modem_pool: no modem is free", "client", nc.RemoteAddr().String())
		return nil
	}
	defer func() { <-p.slots }()
	if p.cfg.Banner != "" {
		io.WriteString(out, "\r\n"+p.cfg.Banner+"\r\n")
	}
	caller := p.cfg.Caller
	if user != "" && p.cfg.UserCaller {
		caller = user
	}
	s := newSession(p, nc.RemoteAddr().String(), user, caller)
	p.mu.Lock()
	p.active[s] = struct{}{}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.active, s)
		p.mu.Unlock()
	}()
	p.log.Info("modem_pool: modem taken", "client", s.client, "user", user)
	return s.run(ctx, nc, br, out)
}

// login asks for the user name and the password. The password is not
// echoed. After 3 failures the connection ends.
func (p *Pool) login(nc net.Conn, br *bufio.Reader, out io.Writer) (string, error) {
	nc.SetReadDeadline(time.Now().Add(time.Minute))
	defer nc.SetReadDeadline(time.Time{})
	for range 3 {
		io.WriteString(out, "\r\nlogin: ")
		name, err := readLine(br, out, true)
		if err != nil {
			return "", err
		}
		io.WriteString(out, "\r\npassword: ")
		pw, err := readLine(br, out, false)
		if err != nil {
			return "", err
		}
		if want, ok := p.cfg.Users[name]; ok && want != "" && pw == want {
			io.WriteString(out, "\r\n")
			return name, nil
		}
		p.log.Warn("modem_pool: failed log in", "client", nc.RemoteAddr().String(), "user", name)
		time.Sleep(time.Second)
		io.WriteString(out, "\r\nLogin incorrect\r\n")
	}
	return "", errors.New("modem_pool: too many failed log ins")
}

// readLine reads one line up to CR or LF, at most 64 characters.
//
//   - echo: send each character back (not for a password).
func readLine(br *bufio.Reader, out io.Writer, echo bool) (string, error) {
	var b []byte
	for {
		c, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		switch {
		case c == '\r' || c == '\n':
			if len(b) == 0 {
				continue // the LF of a CR LF before the line
			}
			return string(b), nil
		case c == 8 || c == 127:
			if len(b) > 0 {
				b = b[:len(b)-1]
				if echo {
					io.WriteString(out, "\b \b")
				}
			}
		case c >= ' ' && len(b) < 64:
			b = append(b, c)
			if echo {
				out.Write([]byte{c})
			}
		}
	}
}

// session is one client with its modem.
type session struct {
	p      *Pool
	client string
	user   string
	caller string
	since  time.Time
	term   *at.Terminal
	dials  chan string // the numbers of EvDial, from Process

	mu     sync.Mutex
	number string
	state  string
}

// newSession makes the modem of a client.
func newSession(p *Pool, client, user, caller string) *session {
	s := &session{p: p, client: client, user: user, caller: caller, since: time.Now(), dials: make(chan string, 1), state: "idle"}
	s.term = at.New(dmodem.Config{Law: g711.ULaw, OnEvent: s.event})
	return s
}

// status returns the state of the session.
func (s *session) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Client: s.client, User: s.user, Number: s.number, State: s.state, Since: s.since}
}

// setState changes the state of the session.
func (s *session) setState(state, number string) {
	s.mu.Lock()
	s.state, s.number = state, number
	s.mu.Unlock()
}

// event takes an event of the modem. It runs in Process: it must not
// block.
func (s *session) event(e dmodem.Event) {
	switch e.Kind {
	case dmodem.EvDial:
		select {
		case s.dials <- e.Text:
		default:
		}
	case dmodem.EvConnect, dmodem.EvDisconnect:
		s.p.log.Info("modem_pool: "+e.Text, "client", s.client, "kind", e.Kind)
	}
}

// run connects the client to the modem until the client goes.
//
//   - nc: the connection, for the deadlines.
//   - in: the data of the client, without the Telnet commands.
//   - out: to the client.
func (s *session) run(ctx context.Context, nc net.Conn, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.term.Close()
	if s.p.cfg.Init != "" {
		s.init(s.p.cfg.Init)
	}
	// The modem to the client.
	go func() {
		defer cancel()
		buf := make([]byte, 4096)
		for {
			n, err := s.term.Read(buf)
			if err != nil {
				return
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	// The client to the modem. The deadline ends a client that does
	// nothing; a call keeps it open.
	active := make(chan struct{}, 1)
	go func() {
		defer cancel()
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			if n > 0 {
				s.term.Write(buf[:n])
				select {
				case active <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	idle := time.Duration(s.p.cfg.Idle) * time.Second
	nc.SetReadDeadline(time.Now().Add(idle))
	return s.line(ctx, func() { nc.SetReadDeadline(time.Now().Add(idle)) }, active)
}

// init runs the Init commands with no echo and no results, then gives
// the factory echo and results back. The last OK is not sent.
//
//   - cmds: the AT commands, with or without "AT".
func (s *session) init(cmds string) {
	cmds = strings.TrimSpace(cmds)
	if len(cmds) >= 2 && strings.EqualFold(cmds[:2], "AT") {
		cmds = cmds[2:]
	}
	s.term.Write([]byte("ATE0Q1" + cmds + "\rATQ0E1\r"))
	// (Write runs the commands at once: the OK of ATQ0 is there.)
	s.term.Read(make([]byte, 64))
}

// line runs the clock of the modem: silence every 20 ms with no call,
// and the audio of the call when there is one. It returns when ctx
// ends.
//
//   - touch: extends the deadline of the client.
//   - active: a token for each read of the client.
func (s *session) line(ctx context.Context, touch func(), active <-chan struct{}) error {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	quiet, out := make([]int16, 160), make([]int16, 160)
	type dialResult struct {
		leg module.Leg
		err error
	}
	var (
		dialing    context.CancelFunc
		results    = make(chan dialResult, 1)
		number     string
		dialCtx    context.Context
		cancelDial = func() {}
	)
	defer func() { cancelDial() }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-active:
			touch()
		case n := <-s.dials:
			if dialing != nil {
				continue // one call at a time
			}
			number = n
			if !s.p.allowed(n) || n == "" {
				s.p.log.Info("modem_pool: number not allowed", "client", s.client, "number", n)
				s.term.M.DialFailed(pump.SIT)
				continue
			}
			s.setState("dialling", n)
			dialCtx, dialing = context.WithTimeout(ctx, time.Duration(s.p.cfg.Ring)*time.Second)
			cancelDial = dialing
			go func(ctx context.Context) {
				leg, err := s.dial(ctx, number)
				results <- dialResult{leg, err}
			}(dialCtx)
		case r := <-results:
			dialing = nil
			cancelDial()
			if r.err != nil {
				s.setState("idle", "")
				s.p.log.Info("modem_pool: call failed", "client", s.client, "number", number, "err", r.err)
				s.term.M.DialFailed(dialStatus(r.err))
				continue
			}
			if s.term.M.State() == dmodem.Idle {
				// The client stopped the call while it rang.
				r.leg.Hangup(context.WithoutCancel(ctx), 16)
				s.setState("idle", "")
				continue
			}
			s.setState("online", number)
			s.p.log.Info("modem_pool: call up", "client", s.client, "number", number)
			err := s.call(ctx, r.leg, touch, active)
			r.leg.Hangup(context.WithoutCancel(ctx), 16)
			s.setState("idle", "")
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.p.log.Info("modem_pool: call ended", "client", s.client, "number", number, "err", err)
		case <-tick.C:
			// No call: silence on the line. Call progress counts S7 while
			// the call rings.
			s.term.M.Process(quiet, out)
			s.term.Tick()
			if dialing != nil && s.term.M.State() == dmodem.Idle {
				cancelDial() // NO ANSWER after S7, or a key of the client
			}
		}
	}
}

// dial makes the call of a number.
func (s *session) dial(ctx context.Context, number string) (module.Leg, error) {
	target := strings.ReplaceAll(s.p.cfg.Target, "{number}", number)
	caller := guard.Caller{Authenticated: true, User: s.caller}
	return s.p.sw.Dial(ctx, target, module.DialOptions{
		Caller: caller, From: caller.User, Mode: media.ModeData,
		Formats: []media.Format{media.G711u20, media.G711a20},
	})
}

// call runs the modem on the audio of a call until the modem goes to
// Idle (NO CARRIER, ATH) or the call ends. When the far end hangs up,
// the modem gets silence and finds the loss of the carrier.
func (s *session) call(ctx context.Context, leg module.Leg, touch func(), active <-chan struct{}) error {
	ep := leg.Media()
	format := ep.Format()
	law := g711.ULaw
	switch format.Codec {
	case media.CodecPCMU:
	case media.CodecPCMA:
		law = g711.ALaw
	default:
		s.term.M.DialFailed(pump.SIT)
		return fmt.Errorf("modem_pool: codec %v is not G.711", format.Codec)
	}
	lin, lout := make([]int16, 160), make([]int16, 160)
	frames := 0
	for {
		select {
		case <-active:
			touch()
		default:
		}
		in, err := ep.ReadFrame(ctx)
		if err != nil {
			return err // the far end hung up: the line clock goes on with silence
		}
		if in.Event || in.CN {
			in.Release()
			continue
		}
		// The law of the call, not that of the modem: no conversion,
		// so the codewords stay the same.
		n := len(in.Payload)
		if cap(lin) < n {
			lin, lout = make([]int16, n), make([]int16, n)
		}
		lin, lout = lin[:n], lout[:n]
		g711.Decode(law, lin, in.Payload)
		fr := media.NewFrame(format, n)
		fr.Seq, fr.Timestamp = in.Seq, in.Timestamp
		in.Release()
		s.term.M.Process(lin, lout)
		g711.Encode(law, fr.Payload, lout)
		s.term.Tick()
		if err := ep.WriteFrame(ctx, fr); err != nil {
			return err
		}
		if frames++; frames%50 == 0 {
			touch() // a call keeps the client, once a second
		}
		if s.term.M.State() == dmodem.Idle {
			return nil
		}
	}
}

// dialStatus returns the call progress status of a failed call: busy,
// no answer, no circuit (no dial tone), or another failure.
func dialStatus(err error) pump.Status {
	var de *module.DialError
	if errors.As(err, &de) {
		switch de.Cause {
		case 17:
			return pump.Busy
		case 18, 19:
			return pump.NoAnswer
		case 34, 38, 41, 42:
			return pump.NoDialtone
		}
		if de.Declined {
			return pump.Busy
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return pump.NoAnswer
	}
	return pump.SIT
}
