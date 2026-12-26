// Package modem is the app.modem module: it answers a call with the Go
// modem of D-Modem (github.com/D-Modem/dmodem-go) in the D-PBX process.
// It needs no worker and no media bus. When the modems connect, it
// sends the data of the call to a TCP server or to a program, as the
// profiles of the C++ worker do.
//
// The Go modem has V.22bis, V.22, Bell 212A, V.21, V.23 and Bell 103.
// For faster modems, send the call to app.worker and the C++ worker.
//
// With V.23 (1200/75 bit/s) and 7-bit characters with parity, a
// videotex terminal (Minitel, Prestel, BTX) reaches a videotex server
// over TCP or WebSocket.
package modem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dmodem "github.com/D-Modem/dmodem-go"
	"github.com/D-Modem/dmodem-go/g711"
	"github.com/D-Modem/dmodem-go/pump"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/sandbox"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.modem", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.modem. A route can change each
// setting with a "key=value" argument.
type Config struct {
	// TCP is the address that gets the data of each call, for example
	// "127.0.0.1:2323".
	TCP string `json:"tcp"`
	// Exec is a command (sh -c) that gets the data of each call on its
	// standard input and output. Exec is used when TCP is empty.
	Exec string `json:"exec"`
	// Unix is the unix socket that gets the data of each call, for
	// example "/run/dmodem-login/dmodem-login.sock". Unix is used when
	// TCP is empty.
	Unix string `json:"unix"`
	// Header sends the details of the call first on a TCP or unix
	// socket, as app_dmodem does with "header = yes": one NAME=value
	// on each line (the DMODEM_ variables), then an empty line.
	Header bool `json:"header"`
	// Sandbox is the sandbox profile of the program of Exec: "script"
	// (the default) or "login", the profile of dmodem-login.
	Sandbox string `json:"sandbox"`
	// Dialed is the dialled number, for the DMODEM_DIALED variable.
	// A route sets it with the argument "dialed=${EXTEN}".
	Dialed string `json:"dialed"`
	// WS is the WebSocket address that gets the data of each call, for
	// example "wss://videotex.example.org/ws". WS is used when TCP is
	// empty.
	WS string `json:"ws"`
	// Modulation is the fastest modulation, as the +MS name: V32B,
	// V32, V22B (the default), V22, B212, V23, V21 or B103. V32B and V32
	// fall back to V.22bis, V.21 and V.23 when the caller does not do
	// V.32. V23 is the 1200/75 bit/s modem of videotex.
	Modulation string `json:"modulation"`
	// Parity is the parity of 7-bit characters: "even" or "odd". D-PBX
	// removes the parity bit from the data of the caller, and adds it
	// to the data of the server. Empty or "none": 8-bit characters with
	// no change. A Minitel uses "even".
	Parity string `json:"parity"`
	// DialBack turns on dial-back security: the caller logs in, the PBX
	// hangs up and calls back a stored number. A route turns it off
	// with the argument "dialback=no".
	DialBack *DialBack `json:"dial_back"`
}

// modulations maps the +MS names to the pumps of the Go modem.
var modulations = map[string]pump.ID{
	"V32B": pump.V32bis, "V32": pump.V32,
	"V22B": pump.V22bis, "V22": pump.V22, "B212": pump.Bell212A,
	"V23": pump.V23, "V21": pump.V21, "B103": pump.Bell103,
}

// The Q.850 causes that the app uses.
const (
	causeNormal       = 16
	causeBearerNotImp = 65 // the codec is not G.711
)

// App is the modem application.
type App struct {
	cfg    Config
	log    *slog.Logger
	sw     module.Switch // makes the callbacks; nil in tests with no switch
	logins module.Logins // checks the passwords of clients; nil for none

	// The callbacks run after the end of the call that asked for them.
	// Close stops them.
	bg      context.Context
	stop    context.CancelFunc
	running sync.WaitGroup
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration.
func (a *App) Provision(host module.Host) error {
	a.log = slog.New(slog.DiscardHandler)
	a.bg, a.stop = context.WithCancel(context.Background())
	if host == nil {
		return nil
	}
	a.log = host.Logger()
	a.sw, _ = host.(module.Switch)
	a.logins, _ = host.(module.Logins)
	return host.Decode(&a.cfg)
}

// Close stops the callbacks of dial-back and waits for their end.
func (a *App) Close() error {
	if a.stop != nil {
		a.stop()
	}
	a.running.Wait()
	return nil
}

// yesNo reads a boolean argument of a route: yes, no, or a value that
// strconv.ParseBool reads.
//
//   - key: the name of the argument, for the error.
//   - v: the value.
func yesNo(key, v string) (bool, error) {
	switch v {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("app.modem: %s %q is not yes or no", key, v)
	}
	return b, nil
}

// settings returns the configuration with the key=value arguments of
// the route applied.
func (a *App) settings(args []string) (Config, pump.ID, error) {
	cfg := a.cfg
	dialBack := cfg.DialBack != nil
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		if !ok {
			return cfg, 0, fmt.Errorf("app.modem: argument %q is not key=value", arg)
		}
		switch k {
		case "tcp":
			cfg.TCP = v
		case "exec":
			cfg.Exec = v
		case "ws":
			cfg.WS = v
		case "unix":
			cfg.Unix = v
		case "dialed":
			cfg.Dialed = v
		case "sandbox":
			cfg.Sandbox = v
		case "header":
			b, err := yesNo(k, v)
			if err != nil {
				return cfg, 0, err
			}
			cfg.Header = b
		case "dialback":
			b, err := yesNo(k, v)
			if err != nil {
				return cfg, 0, err
			}
			dialBack = b
		case "modulation":
			cfg.Modulation = v
		case "parity":
			cfg.Parity = v
		default:
			return cfg, 0, fmt.Errorf("app.modem: unknown argument %q", k)
		}
	}
	id := pump.V22bis
	if cfg.Modulation != "" {
		var ok bool
		if id, ok = modulations[strings.ToUpper(cfg.Modulation)]; !ok {
			return cfg, 0, fmt.Errorf("app.modem: unknown modulation %q", cfg.Modulation)
		}
	}
	switch strings.ToLower(cfg.Parity) {
	case "", "none", "even", "odd":
		cfg.Parity = strings.ToLower(cfg.Parity)
	default:
		return cfg, 0, fmt.Errorf("app.modem: parity %q is not none, even or odd", cfg.Parity)
	}
	if cfg.WS != "" && !strings.HasPrefix(cfg.WS, "ws://") && !strings.HasPrefix(cfg.WS, "wss://") {
		return cfg, 0, fmt.Errorf("app.modem: ws %q is not a ws:// or wss:// address", cfg.WS)
	}
	// The setting of the configuration file is checked here too.
	if cfg.Sandbox != "" && cfg.Sandbox != sandbox.Script && cfg.Sandbox != sandbox.Login {
		return cfg, 0, fmt.Errorf("app.modem: sandbox %q is not script or login", cfg.Sandbox)
	}
	if cfg.TCP == "" && cfg.Unix == "" && cfg.WS == "" && cfg.Exec == "" {
		return cfg, 0, errors.New("app.modem: set tcp, unix, ws or exec")
	}
	if !dialBack {
		cfg.DialBack = nil
	} else if err := a.checkDialBack(cfg.DialBack); err != nil {
		return cfg, 0, err
	}
	return cfg, id, nil
}

// Run answers the call in data mode and runs the modem on it until the
// call ends or the modem loses the carrier.
//
//   - call: the call.
//   - args: "key=value" settings: tcp, unix, ws, exec, modulation,
//     parity, header, dialed, sandbox, dialback.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	cfg, mod, err := a.settings(args)
	if err != nil {
		return err
	}
	if err := call.SetMode(media.ModeData); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	law, ok := lawOf(ep.Format())
	if !ok {
		// CLEARMODE (an ISDN data call) needs a pump that the Go modem
		// does not have yet.
		return errors.Join(fmt.Errorf("app.modem: codec %v is not supported", ep.Format().Codec),
			call.Hangup(ctx, causeBearerNotImp))
	}

	s := a.newSession(cfg, call.ID(), call.Caller().User, cfg.Dialed)
	s.dialBack = cfg.DialBack != nil
	reason, err := s.run(ctx, ep, law, mod, false)
	back := s.callBack()
	if back != nil {
		reason = "dial-back"
	}
	s.log.Info("app.modem: call ended", "reason", reason)
	module.NotesFrom(ctx).SetModem(s.note(reason))
	if back != nil {
		// The callback runs after the end of this call: the caller
		// hangs up now.
		a.running.Add(1)
		go func() {
			defer a.running.Done()
			a.callBackRun(a.bg, cfg, mod, back)
		}()
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	return call.Hangup(context.WithoutCancel(ctx), causeNormal)
}

// lawOf returns the G.711 law of a format, and false if the format is
// not G.711.
//
//   - format: the format of the media of a call.
func lawOf(format media.Format) (g711.Law, bool) {
	switch format.Codec {
	case media.CodecPCMU:
		return g711.ULaw, true
	case media.CodecPCMA:
		return g711.ALaw, true
	}
	return g711.ULaw, false
}

// newSession makes the state of one modem call.
//
//   - cfg: the settings of the call.
//   - id: the ID of the call, for the logs.
//   - callerID: the caller ID, for the data side.
//   - dialed: the dialled number, for the data side.
func (a *App) newSession(cfg Config, id, callerID, dialed string) *session {
	return &session{app: a, log: a.log.With("call", id), cfg: cfg, connected: make(chan struct{}),
		details: details{channel: id, callerID: callerID, dialed: dialed}}
}

// run runs the modem on the media of a call until the call ends or the
// modem loses the carrier. It returns the reason of the end.
//
//   - ep: the media of the call.
//   - law: the G.711 law of the media.
//   - mod: the fastest modulation.
//   - caller: true when the PBX made the call (the calling handshake).
func (s *session) run(ctx context.Context, ep media.Endpoint, law g711.Law, mod pump.ID, caller bool) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := dmodem.New(dmodem.Config{Law: law, Modulation: mod, Automode: true, OnEvent: s.event})
	defer m.Close()
	s.m = m
	s.answered = time.Now()
	if caller {
		m.Dial()
	} else {
		m.Answer()
	}
	go s.dataSide(ctx)
	defer s.closePeer()
	return s.media(ctx, ep, ep.Format())
}

// session is the state of one call.
type session struct {
	app       *App
	log       *slog.Logger
	cfg       Config
	m         *dmodem.Modem
	once      sync.Once
	connected chan struct{}
	details   details // complete when connected closes
	answered  time.Time

	// The bytes from the caller's modem to the data side, and back.
	bytesIn, bytesOut atomic.Int64

	// dialBack makes the data side a log-in for dial-back security.
	dialBack bool

	mu   sync.Mutex
	peer io.ReadWriteCloser
	back *callBack // the callback that the log-in asked for; nil for none
}

// note returns the line report of the call for its call record.
//
//   - reason: how the call ended.
func (s *session) note(reason string) module.ModemNote {
	n := module.ModemNote{Reason: reason, BytesIn: s.bytesIn.Load(), BytesOut: s.bytesOut.Load()}
	select {
	case <-s.connected:
	default:
		n.Reason = "no connect" // the handshake did not end
		return n
	}
	d := s.details
	n.Modulation, n.Protocol, n.Compression = d.modulation, d.protocol, d.compression
	n.TxRate, n.RxRate = d.txRate, d.rxRate
	n.Handshake = d.connected.Sub(s.answered)
	return n
}

// counter counts the bytes that go through a writer.
type counter struct {
	w io.Writer
	n *atomic.Int64
}

// Write writes b and counts the bytes written.
func (c counter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n.Add(int64(n))
	return n, err
}

// event takes an event of the modem. It runs in Process: it must not
// block.
func (s *session) event(e dmodem.Event) {
	switch e.Kind {
	case dmodem.EvConnect:
		s.log.Info("app.modem: " + e.Text)
		s.once.Do(func() {
			s.details.connect(e, time.Now())
			close(s.connected)
		})
	case dmodem.EvDisconnect:
		s.log.Info("app.modem: disconnect", "reason", e.Text)
	default:
		s.log.Debug("app.modem: event", "kind", e.Kind, "text", e.Text)
	}
}

// media runs the modem on the frames of the call: one frame out for
// each frame in. It returns the reason of the end.
func (s *session) media(ctx context.Context, ep media.Endpoint, format media.Format) (string, error) {
	for {
		in, err := ep.ReadFrame(ctx)
		if err != nil {
			return "hangup", err
		}
		// A data-mode call has no comfort noise; telephone events
		// (DTMF) are not audio.
		if in.Event || in.CN {
			in.Release()
			continue
		}
		out := media.NewFrame(format, len(in.Payload))
		out.Seq, out.Timestamp = in.Seq, in.Timestamp
		s.m.ProcessG711(in.Payload, out.Payload)
		in.Release()
		if err := ep.WriteFrame(ctx, out); err != nil {
			return "hangup", err
		}
		if s.m.State() == dmodem.Idle {
			return "NO CARRIER", nil
		}
	}
}

// dataSide connects the data of the call to the server or the program
// when the modems connect.
func (s *session) dataSide(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-s.connected:
	}
	if s.dialBack {
		s.login(ctx, s.line())
		return
	}
	p, err := s.dial(ctx)
	if err != nil {
		s.log.Warn("app.modem: data side", "err", err)
		s.m.Hangup()
		return
	}
	s.mu.Lock()
	s.peer = p
	s.mu.Unlock()
	line := s.line()
	go io.Copy(counter{p, &s.bytesIn}, line)
	io.Copy(counter{line, &s.bytesOut}, p)
	// The server or the program ended: hang up.
	s.m.Hangup()
}

// line returns the data of the modem, with the parity of the
// settings.
func (s *session) line() io.ReadWriter {
	if s.cfg.Parity == "even" || s.cfg.Parity == "odd" {
		return &parity{rw: s.m, odd: s.cfg.Parity == "odd"}
	}
	return s.m
}

// closePeer closes the data side at the end of the call.
func (s *session) closePeer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peer != nil {
		s.peer.Close()
	}
}

// dial opens the data side: a TCP connection, a WebSocket or a
// program.
func (s *session) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	if s.cfg.TCP != "" || s.cfg.Unix != "" {
		network, addr := "tcp", s.cfg.TCP
		if addr == "" {
			network, addr = "unix", s.cfg.Unix
		}
		d := net.Dialer{Timeout: 10 * time.Second}
		c, err := d.DialContext(ctx, network, addr)
		if err == nil && s.cfg.Header {
			if _, err = io.WriteString(c, s.details.header()); err != nil {
				c.Close()
			}
		}
		return c, err
	}
	if s.cfg.WS != "" {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return dialWS(dctx, s.cfg.WS, s.cfg.Parity == "even" || s.cfg.Parity == "odd")
	}
	cmd := exec.Command("/bin/sh", "-c", s.cfg.Exec)
	cmd.Env = append(os.Environ(), s.details.env()...)
	profile := s.cfg.Sandbox
	if profile == "" {
		profile = sandbox.Script
	}
	done := sandbox.Apply(cmd, profile)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		done()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		done()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		done()
		return nil, err
	}
	return &program{cmd: cmd, in: stdin, out: stdout, done: done}, nil
}

// program is a running command as a ReadWriteCloser.
type program struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	done func() // the end of the sandbox of the program
}

// Read reads the output of the program.
func (p *program) Read(b []byte) (int, error) { return p.out.Read(b) }

// Write writes to the input of the program.
func (p *program) Write(b []byte) (int, error) { return p.in.Write(b) }

// Close closes the input of the program and stops it.
func (p *program) Close() error {
	p.in.Close()
	p.cmd.Process.Kill()
	p.cmd.Wait()
	p.done()
	return nil
}
