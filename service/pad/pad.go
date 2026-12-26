// Package pad is the X.25 PAD of D-PBX (ITU-T X.3, X.28 and X.29). A
// dial-up caller types X.28 commands, and the PAD makes X.25 calls to
// hosts over XOT (RFC 1613). The data of the modem comes to the PAD on
// a TCP socket, as for the other servers of a modem profile.
package pad

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/D-Modem/pbx/protocol/x25"
)

// Config is the "pad" object of dpbx serve.
type Config struct {
	// Listen is the TCP address of the PAD, for the modem profiles, for
	// example "127.0.0.1:2325".
	Listen string `json:"listen"`
	// XOT is the XOT address of the X.25 network, for example a Cisco
	// router: "10.1.1.1" (port 1998). A directory entry can have its
	// own address.
	XOT string `json:"xot"`
	// Calling is the X.121 address of the PAD in the call requests;
	// empty for none.
	Calling string `json:"calling"`
	// Directory gives short names to hosts, so that a caller types
	// "CALL name". The caller can also type the X.121 address of an
	// entry.
	Directory map[string]Entry `json:"directory"`
	// Allow lists the address prefixes that a caller can call when the
	// address is not in the directory. Empty: only the directory.
	Allow []string `json:"allow"`
	// Banner is the text after the connection, before the first prompt.
	Banner string `json:"banner"`
	// IdleTime is the time in seconds with no data in command mode
	// before the PAD ends the session; default 300.
	IdleTime int `json:"idle_time"`
}

// Entry is one host of the directory.
type Entry struct {
	Address  string `json:"address"`   // the X.121 address
	XOT      string `json:"xot"`       // the XOT address; empty for Config.XOT
	UserData string `json:"user_data"` // text after the PAD protocol identifier, for example a password
	Text     string `json:"text"`      // a description for HELP
}

// PAD answers dial-up sessions.
type PAD struct {
	cfg  Config
	log  *slog.Logger
	dial func(ctx context.Context, addr string, req x25.CallRequest) (*x25.Conn, error)
}

// New checks a configuration and returns its PAD.
//
//   - cfg: the configuration.
//   - log: the logger.
func New(cfg Config, log *slog.Logger) (*PAD, error) {
	if cfg.Calling != "" && !x25.Address(cfg.Calling).Valid() {
		return nil, fmt.Errorf("pad: calling %q is not an X.121 address", cfg.Calling)
	}
	for name, e := range cfg.Directory {
		if !x25.Address(e.Address).Valid() || e.Address == "" {
			return nil, fmt.Errorf("pad: directory %q: %q is not an X.121 address", name, e.Address)
		}
		if e.XOT == "" && cfg.XOT == "" {
			return nil, fmt.Errorf("pad: directory %q has no XOT address, and the PAD has none", name)
		}
	}
	for _, a := range cfg.Allow {
		if !x25.Address(a).Valid() {
			return nil, fmt.Errorf("pad: allow %q is not an X.121 prefix", a)
		}
	}
	if len(cfg.Allow) > 0 && cfg.XOT == "" {
		return nil, errors.New(`pad: "allow" needs the "xot" address of the network`)
	}
	if cfg.IdleTime <= 0 {
		cfg.IdleTime = 300
	}
	return &PAD{cfg: cfg, log: log, dial: x25.Dial}, nil
}

// Serve accepts sessions on the listener until it closes.
//
//   - ctx: ends the sessions.
//   - ln: the listener of Config.Listen.
func (p *PAD) Serve(ctx context.Context, ln net.Listener) error {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer nc.Close()
			if err := p.Session(ctx, nc); err != nil && !errors.Is(err, io.EOF) {
				p.log.Info("pad: session ended", "remote", nc.RemoteAddr().String(), "err", err)
			}
		}()
	}
}

// lookup finds the host of a name or an address that a caller typed.
// It returns the entry, or false if the caller cannot call it.
//
//   - s: the name or the X.121 address.
func (p *PAD) lookup(s string) (Entry, bool) {
	for name, e := range p.cfg.Directory {
		if strings.EqualFold(name, s) || e.Address == s {
			return e, true
		}
	}
	if !x25.Address(s).Valid() || s == "" {
		return Entry{}, false
	}
	for _, pre := range p.cfg.Allow {
		if strings.HasPrefix(s, pre) {
			return Entry{Address: s}, true
		}
	}
	return Entry{}, false
}

// The service signals of X.28.
const (
	sigCom     = "COM"
	sigErr     = "ERR"
	sigFree    = "FREE"
	sigEngaged = "ENGAGED"
	prompt     = "*"
	dle        = 0x10 // the escape character of parameter 1
)

// session is the state of one dial-up session.
type session struct {
	p    *PAD
	line io.ReadWriter
	par  params
	in   chan byte // the characters of the terminal
	call *x25.Conn // nil in command mode with no call
	host chan x25.Message
	done chan error // the end of the call
}

// Session runs the PAD for one terminal until it hangs up or types
// BYE.
//
//   - ctx: ends the session.
//   - line: the data of the modem.
func (p *PAD) Session(ctx context.Context, line io.ReadWriter) error {
	s := &session{p: p, line: line, par: params(defaultParams), in: make(chan byte, 256)}
	readErr := make(chan error, 1)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := line.Read(buf)
			for _, c := range buf[:n] {
				select {
				case s.in <- c:
				case <-quit:
					return
				}
			}
			if err != nil {
				readErr <- err
				close(s.in)
				return
			}
		}
	}()
	defer s.clear()
	if p.cfg.Banner != "" {
		s.signal(p.cfg.Banner)
	}
	for {
		s.write(prompt)
		cmd, err := s.readLine(ctx)
		if err != nil {
			if errors.Is(err, errHangup) {
				return <-readErr
			}
			return err
		}
		bye, err := s.command(ctx, cmd)
		if bye || err != nil {
			return err
		}
	}
}

// errHangup tells that the terminal closed the line.
var errHangup = errors.New("pad: the line closed")

// errIdle tells that the terminal typed nothing for the idle time.
var errIdle = errors.New("pad: idle time in command mode")

// write sends text to the terminal, with a LF after each CR when
// parameter 13 asks for it.
func (s *session) write(text string) {
	b := []byte(text)
	if s.par[parLFInsert]&1 != 0 {
		b = bytes.ReplaceAll(b, []byte("\r"), []byte("\r\n"))
	}
	s.line.Write(b)
}

// signal sends a service signal on its own line.
func (s *session) signal(text string) { s.line.Write([]byte("\r\n" + text + "\r\n")) }

// readLine reads one command line in command mode, with echo and the
// delete character. While a call runs, the data of the host still goes
// to the terminal.
//
//   - ctx: ends the wait.
func (s *session) readLine(ctx context.Context) (string, error) {
	var line []byte
	idle := time.NewTimer(time.Duration(s.p.cfg.IdleTime) * time.Second)
	defer idle.Stop()
	for {
		select {
		case c, ok := <-s.in:
			if !ok {
				return "", errHangup
			}
			idle.Reset(time.Duration(s.p.cfg.IdleTime) * time.Second)
			switch {
			case c == '\r' || c == '\n':
				if c == '\n' && len(line) == 0 {
					continue // the LF after a CR
				}
				s.line.Write([]byte("\r\n"))
				return strings.TrimSpace(string(line)), nil
			case c == s.par[parDelete] || c == 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					s.line.Write([]byte("\b \b"))
				}
			case c >= 0x20 && len(line) < 128:
				line = append(line, c)
				if s.par[parEcho] != 0 {
					s.line.Write([]byte{c})
				}
			}
		case m := <-s.host:
			s.fromHost(m)
		case err := <-s.done:
			s.callEnded(err)
		case <-idle.C:
			if s.call == nil {
				s.signal("CLR IDLE")
				return "", errIdle
			}
			idle.Reset(time.Duration(s.p.cfg.IdleTime) * time.Second)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// command runs one X.28 command. It tells if the session ends.
//
//   - ctx: the session context.
//   - cmd: the command line.
func (s *session) command(ctx context.Context, cmd string) (bye bool, err error) {
	word, rest, _ := strings.Cut(cmd, " ")
	switch strings.ToUpper(word) {
	case "":
		if s.call != nil {
			return false, s.dataMode(ctx) // an empty line goes back to the call
		}
	case "CALL", "C":
		return false, s.dialHost(ctx, strings.TrimSpace(rest))
	case "CLR":
		if s.call == nil {
			s.signal(sigErr)
			return false, nil
		}
		s.clear()
		s.signal("CLR CONF")
	case "STAT":
		if s.call != nil {
			s.signal(sigEngaged)
		} else {
			s.signal(sigFree)
		}
	case "PAR?":
		var nums []int
		if strings.TrimSpace(rest) != "" {
			for f := range strings.SplitSeq(rest, ",") {
				var n int
				if _, err := fmt.Sscan(strings.TrimSpace(f), &n); err != nil || n < 1 || n > maxParam {
					s.signal(sigErr)
					return false, nil
				}
				nums = append(nums, n)
			}
		}
		s.signal(s.par.text(nums))
	case "SET", "SET?":
		pairs, err := parsePairs(rest)
		if err != nil {
			s.signal(sigErr)
			return false, nil
		}
		var nums []int
		for _, pv := range pairs {
			s.par[pv[0]] = byte(pv[1])
			nums = append(nums, pv[0])
		}
		if strings.EqualFold(word, "SET?") {
			s.signal(s.par.text(nums))
		}
	case "HELP", "?":
		s.help()
	case "BYE", "LOGOFF", "OFF":
		s.signal("CLR CONF")
		return true, nil
	case "CONT":
		if s.call != nil {
			return false, s.dataMode(ctx)
		}
		s.signal(sigErr)
	default:
		// A line with only an address or a name is a call (X.28
		// selection without a command).
		return false, s.dialHost(ctx, cmd)
	}
	return false, nil
}

// help lists the commands and the names of the directory.
func (s *session) help() {
	var b strings.Builder
	b.WriteString("Commands: CALL name, CLR, STAT, PAR?, SET n:v, CONT, BYE\r\n")
	names := make([]string, 0, len(s.p.cfg.Directory))
	for n := range s.p.cfg.Directory {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		e := s.p.cfg.Directory[n]
		fmt.Fprintf(&b, "%-12s %-15s %s\r\n", n, e.Address, e.Text)
	}
	s.line.Write([]byte("\r\n" + b.String()))
}

// callTimeout is the longest wait for the answer of a host.
const callTimeout = 30 * time.Second

// dialHost calls a host and then runs the data transfer.
//
//   - ctx: the session context.
//   - target: the name or the address, with "*text" for user data.
func (s *session) dialHost(ctx context.Context, target string) error {
	if s.call != nil {
		s.signal(sigErr) // one call at a time
		return nil
	}
	target, data, _ := strings.Cut(target, "*")
	e, ok := s.p.lookup(strings.TrimSpace(target))
	if !ok {
		s.signal("CLR NA") // access barred
		return nil
	}
	xot := e.XOT
	if xot == "" {
		xot = s.p.cfg.XOT
	}
	ud := append([]byte(nil), x25.PADUserData...)
	ud = append(ud, e.UserData...)
	ud = append(ud, data...)
	if len(ud) > 16 {
		ud = ud[:16] // the call user data of a call without fast select
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	c, err := s.p.dial(cctx, xot, x25.CallRequest{Called: x25.Address(e.Address), Calling: x25.Address(s.p.cfg.Calling), UserData: ud})
	if err != nil {
		var ce *x25.ClearError
		if errors.As(err, &ce) {
			s.signal(fmt.Sprintf("CLR %s C:%d D:%d", x25.CauseMnemonic(ce.Cause), ce.Cause, ce.Diagnostic))
		} else {
			s.p.log.Warn("pad: call failed", "address", e.Address, "xot", xot, "err", err)
			s.signal("CLR DER") // out of order
		}
		return nil
	}
	s.p.log.Info("pad: call", "address", e.Address, "xot", xot)
	s.call, s.host, s.done = c, make(chan x25.Message, 16), make(chan error, 1)
	go func(host chan x25.Message, done chan error) {
		for {
			m, err := c.ReadMessage()
			if err != nil {
				done <- err
				return
			}
			host <- m
		}
	}(s.host, s.done)
	s.signal(sigCom)
	return s.dataMode(ctx)
}

// dataMode copies the data between the terminal and the host until the
// call ends or the terminal types the escape character.
//
//   - ctx: the session context.
func (s *session) dataMode(ctx context.Context) error {
	var buf []byte
	var idle <-chan time.Time
	var timer *time.Timer
	forward := func() {
		if len(buf) > 0 {
			s.call.Write(buf)
			buf = buf[:0]
		}
		idle = nil
	}
	for {
		select {
		case c, ok := <-s.in:
			if !ok {
				return errHangup
			}
			if c == dle && s.par[parEscape] == 1 {
				forward()
				return nil // command mode; the call stays
			}
			if s.par[parEcho] != 0 {
				s.line.Write([]byte{c})
			}
			buf = append(buf, c)
			if s.par.isForward(c) || len(buf) >= s.call.PacketSize() {
				forward()
				continue
			}
			if t := s.par[parIdle]; t > 0 {
				d := time.Duration(t) * time.Second / 20
				if timer == nil {
					timer = time.NewTimer(d)
					defer timer.Stop()
				} else {
					timer.Reset(d)
				}
				idle = timer.C
			}
		case <-idle:
			forward()
		case m := <-s.host:
			if s.fromHost(m) {
				return nil // the host asked to clear the call
			}
		case err := <-s.done:
			// The data that came before the clear goes out first.
			for len(s.host) > 0 {
				if m := <-s.host; !m.Q {
					s.line.Write(m.Data)
				}
			}
			s.callEnded(err)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// fromHost acts on one message of the host: data goes to the
// terminal, and an X.29 message (Q bit) sets or reads the parameters.
// It tells if the host asked to clear the call; the call is then
// cleared.
func (s *session) fromHost(m x25.Message) (cleared bool) {
	if !m.Q {
		s.line.Write(m.Data)
		return false
	}
	answer, clear := s.par.x29(m.Data)
	if answer != nil {
		s.call.WriteQ(answer)
	}
	if clear {
		s.clear()
		s.signal("CLR CONF")
	}
	return clear
}

// callEnded tells the terminal why the host ended the call.
func (s *session) callEnded(err error) {
	var ce *x25.ClearError
	if errors.As(err, &ce) {
		s.signal(fmt.Sprintf("CLR %s C:%d D:%d", x25.CauseMnemonic(ce.Cause), ce.Cause, ce.Diagnostic))
	} else {
		s.signal("CLR DER")
	}
	s.call, s.host, s.done = nil, nil, nil
}

// clear ends the call of the session, if there is one.
func (s *session) clear() {
	if s.call != nil {
		s.call.Clear(0, 0)
		s.call, s.host, s.done = nil, nil, nil
	}
}
