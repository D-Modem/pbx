// Package telex is the app.telex module: a telex gateway. It connects
// teleprinters on ED1000 lines, i-Telex peers on the Internet, text
// messages and email.
//
// A teleprinter calls the dialplan entry of app.telex. D-PBX asks for
// the destination ("NR?"). The user types a telex number, "M" and a
// phone for a text message, or "E" and a name for an email. An i-Telex
// peer calls the listener of D-PBX; the extension that it dials selects
// an inbox: a phone for text messages, an email address, or a
// teleprinter line.
package telex

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/itelex"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/mailer"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.telex", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// The number servers of i-Telex.
var defaultDirectory = []string{"tlnserv.teleprinter.net", "tlnserv2.teleprinter.net", "tlnserv3.teleprinter.net"}

// Config is the configuration of app.telex.
type Config struct {
	// Listen is the i-Telex address of D-PBX, for example ":2342";
	// empty for no incoming connections.
	Listen string `json:"listen"`
	// Number is the telex number of D-PBX.
	Number string `json:"number"`
	// Answerback is the answer to WRU, for example "234200 DPBX D";
	// default the number and "DPBX".
	Answerback string `json:"answerback"`
	// Inbox gives the target of each extension that an i-Telex peer
	// dials; "" is no extension and "*" is all other extensions. A
	// target is "mailto:" and an address, "line:" and the target of a
	// teleprinter line (for example "line:sip:250"), or a phone for
	// text messages (for example "sip:201").
	Inbox map[string]string `json:"inbox"`
	// Peers are fixed i-Telex peers: the number and "host:port", with
	// "/" and an extension if necessary. D-PBX asks the number servers
	// for the other numbers.
	Peers map[string]string `json:"peers"`
	// Directory are the i-Telex number servers, "host" or "host:port";
	// default the three servers of i-Telex. NoDirectory turns them off.
	Directory   []string `json:"directory"`
	NoDirectory bool     `json:"no_directory"`
	// Text is the target of a text message ("M" on a teleprinter), with
	// {to} for the number that the user types; default "sip:{to}".
	Text string `json:"text"`
	// Mail are the email addresses for "E" on a teleprinter, by name.
	// ITA2 has no "@", so the user types the name.
	Mail map[string]string `json:"mail"`
	// SMTP sends the email; nil for no email.
	SMTP *mailer.SMTP `json:"smtp"`
}

// The texts to the teleprinter, and the reasons of a failed
// connection. The reasons are the service signals of telex.
const (
	textPrompt   = "\r\nNR? "
	reasonNP     = "np"  // the number is not known
	reasonDER    = "der" // the connection failed
	causeNormal  = 16
	causeTimeout = 102
	selectLimit  = 60 * time.Second // the time to type the destination
	ringLimit    = 60 * time.Second // the time for a teleprinter line to answer
	lookupLimit  = 10 * time.Second // the time of a number server
	versionName  = "D-PBX"
)

// App is the telex gateway.
type App struct {
	cfg      Config
	log      *slog.Logger
	sw       module.Switch // nil when the host cannot make calls
	texts    module.Texter // nil when the host has no text messages
	sendMail func(ctx context.Context, m mailer.Message) error
	query    func(server string, number uint32, timeout time.Duration) (itelex.Peer, error)

	ln   net.Listener
	stop context.CancelFunc
	wg   sync.WaitGroup
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration and starts the i-Telex listener.
//
//   - host: the core.
func (a *App) Provision(host module.Host) error {
	if err := host.Decode(&a.cfg); err != nil {
		return fmt.Errorf("app.telex: %w", err)
	}
	if err := a.cfg.defaults(); err != nil {
		return err
	}
	a.log = host.Logger()
	a.sw, _ = host.(module.Switch)
	a.texts, _ = host.(module.Texter)
	if a.cfg.SMTP != nil {
		if err := a.cfg.SMTP.Validate(); err != nil {
			return fmt.Errorf("app.telex: %w", err)
		}
		a.sendMail = a.cfg.SMTP.Send
	}
	a.query = itelex.Query
	if a.cfg.Listen == "" {
		return nil
	}
	ln, err := net.Listen("tcp", a.cfg.Listen)
	if err != nil {
		return fmt.Errorf("app.telex: %w", err)
	}
	a.serve(ln)
	return nil
}

// defaults sets the default values and checks the configuration.
func (c *Config) defaults() error {
	c.Answerback = strings.ToUpper(cmp.Or(c.Answerback, strings.TrimSpace(c.Number+" DPBX")))
	c.Text = cmp.Or(c.Text, "sip:{to}")
	if !strings.Contains(c.Text, "{to}") {
		return errors.New("app.telex: the text target has no {to}")
	}
	if c.Directory == nil {
		c.Directory = defaultDirectory
	}
	if c.NoDirectory {
		c.Directory = nil
	}
	for ext := range c.Inbox {
		if ext == "*" {
			continue
		}
		if _, err := itelex.EncodeExtension(ext); err != nil {
			return fmt.Errorf("app.telex: inbox %q: %w", ext, err)
		}
	}
	for n, addr := range c.Peers {
		if _, err := strconv.ParseUint(n, 10, 32); err != nil {
			return fmt.Errorf("app.telex: peer %q: not a telex number", n)
		}
		if _, err := parsePeer(addr); err != nil {
			return fmt.Errorf("app.telex: peer %s: %w", n, err)
		}
	}
	mail := make(map[string]string, len(c.Mail))
	for name, addr := range c.Mail {
		mail[strings.ToUpper(name)] = addr
	}
	c.Mail = mail
	return nil
}

// parsePeer reads a fixed peer: "host:port", with "/" and an extension
// if necessary.
//
//   - s: the peer.
func parsePeer(s string) (itelex.Peer, error) {
	addr, ext, _ := strings.Cut(s, "/")
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return itelex.Peer{}, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return itelex.Peer{}, fmt.Errorf("port %q", port)
	}
	if _, err := itelex.EncodeExtension(ext); err != nil {
		return itelex.Peer{}, err
	}
	peer := itelex.Peer{Type: 1, Host: host, Port: uint16(p), Extension: ext}
	if ip, err := netip.ParseAddr(host); err == nil {
		peer.Type, peer.Addr = 2, ip
	}
	return peer, nil
}

// Close stops the listener and waits for its connections.
func (a *App) Close() error {
	if a.ln == nil {
		return nil
	}
	a.stop()
	a.ln.Close()
	a.wg.Wait()
	return nil
}

// Addr returns the address of the listener, and nil for none.
func (a *App) Addr() net.Addr {
	if a.ln == nil {
		return nil
	}
	return a.ln.Addr()
}

// serve accepts the i-Telex connections in a goroutine.
//
//   - ln: the listener.
func (a *App) serve(ln net.Listener) {
	ctx, stop := context.WithCancel(context.Background())
	a.ln, a.stop = ln, stop
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			a.wg.Add(1)
			go func() {
				defer a.wg.Done()
				a.incoming(ctx, conn)
			}()
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
}

// incoming connects an i-Telex peer to the inbox of the extension that
// it dials.
//
//   - ctx: ends at Close.
//   - conn: the connection of the peer.
func (a *App) incoming(ctx context.Context, conn net.Conn) {
	p, ext, first, err := accept(conn, versionName)
	if err != nil {
		a.log.Info("app.telex: incoming connection", "peer", conn.RemoteAddr(), "err", err)
		conn.Close()
		return
	}
	target, ok := a.cfg.Inbox[ext]
	if !ok {
		target, ok = a.cfg.Inbox["*"]
	}
	if !ok {
		a.log.Info("app.telex: no inbox", "peer", conn.RemoteAddr(), "ext", ext)
		p.close(itelex.RejectNoConn)
		return
	}
	inbox, reason := a.inbox(ctx, target, "telex", "Telex "+conn.RemoteAddr().String())
	if inbox == nil {
		p.close(reason)
		return
	}
	a.log.Info("app.telex: incoming connection", "peer", conn.RemoteAddr(), "ext", ext, "target", target)
	if first != "" {
		inbox.write(ctx, first)
	}
	bridge(ctx, p, inbox)
}

// inbox makes the party of an inbox target.
//
//   - ctx: the connection.
//   - target: the target, as in Config.Inbox.
//   - from, name: the sender of the text messages and of the email.
//
// It returns nil and a reject reason when the target cannot take the
// connection.
func (a *App) inbox(ctx context.Context, target, from, name string) (party, string) {
	switch {
	case strings.HasPrefix(target, "mailto:"):
		return a.mailbox(strings.TrimPrefix(target, "mailto:"), name)
	case strings.HasPrefix(target, "line:"):
		return a.dialLine(ctx, strings.TrimPrefix(target, "line:"))
	}
	return a.phone(target, from, name)
}

// phone makes an inbox that sends the text as a text message.
//
//   - target: the phone, for example "sip:201".
//   - from, name: the sender.
func (a *App) phone(target, from, name string) (party, string) {
	if a.texts == nil {
		return nil, itelex.RejectDisabled
	}
	return newSink(a.cfg.Answerback, func(text string) error {
		ctx, cancel := context.WithTimeout(context.Background(), lookupLimit)
		defer cancel()
		_, user, _ := strings.Cut(target, ":")
		err := a.texts.SendText(ctx, target, module.Text{From: from, Name: name, To: user, Body: text})
		a.log.Info("app.telex: text message", "target", target, "err", err)
		return err
	}), ""
}

// mailbox makes an inbox that sends the text as an email.
//
//   - to: the email address.
//   - name: the sender, for the subject.
func (a *App) mailbox(to, name string) (party, string) {
	if a.sendMail == nil {
		return nil, itelex.RejectDisabled
	}
	return newSink(a.cfg.Answerback, func(text string) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := a.sendMail(ctx, mailer.Message{To: to, Subject: name, Date: time.Now(), Text: text + "\n"})
		a.log.Info("app.telex: email", "to", to, "err", err)
		return err
	}), ""
}

// legLine is a teleprinter on a leg that D-PBX called. Its close also
// ends the leg.
type legLine struct {
	*line
	leg module.Leg
}

// close stops the line and hangs up the leg.
//
//   - reason: as in party.
func (l legLine) close(reason string) {
	l.line.close(reason)
	l.leg.Hangup(context.Background(), causeNormal)
}

// dialLine calls a teleprinter line and waits for its signal.
//
//   - ctx: the connection.
//   - target: the target of the line, for example "sip:250".
func (a *App) dialLine(ctx context.Context, target string) (party, string) {
	if a.sw == nil {
		return nil, itelex.RejectDisabled
	}
	rctx, cancel := context.WithTimeout(ctx, ringLimit)
	defer cancel()
	leg, err := a.sw.Dial(rctx, target, module.DialOptions{
		Caller:  guard.Caller{Authenticated: true, User: "telex"},
		From:    a.cfg.Number,
		Formats: []media.Format{media.G711a20, media.G711u20},
		Mode:    media.ModeData,
	})
	if err != nil {
		a.log.Info("app.telex: the line does not answer", "target", target, "err", err)
		var de *module.DialError
		if errors.As(err, &de) && de.Cause == 17 {
			return nil, itelex.RejectOccupied
		}
		return nil, itelex.RejectDisabled
	}
	l := legLine{line: newLine(ctx, leg.Media()), leg: leg}
	if !l.waitStart(ctx) {
		l.close("")
		return nil, itelex.RejectDerailed
	}
	return l, ""
}

// Run connects a teleprinter on a line: it asks for the destination,
// and connects the teleprinter to it until one side ends.
//
//   - call: the call of the teleprinter line.
//   - args: not used.
func (a *App) Run(ctx context.Context, call module.Call, _ []string) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	l := newLine(ctx, call.Media())
	if !l.waitStart(ctx) {
		l.close("")
		return call.Hangup(ctx, causeTimeout)
	}
	l.write(ctx, textPrompt)
	dest, err := l.readLine(ctx, selectLimit)
	if err != nil {
		l.close("")
		return call.Hangup(ctx, causeNormal)
	}
	caller := cmp.Or(call.Caller().User, "telex")
	other, reason := a.open(ctx, dest, caller)
	if other == nil {
		a.log.Info("app.telex: no connection", "caller", caller, "dest", dest, "reason", reason)
		l.close(reason)
		return call.Hangup(ctx, causeNormal)
	}
	a.log.Info("app.telex: connected", "caller", caller, "dest", dest)
	l.write(ctx, "\r\n")
	bridge(ctx, l, other)
	return call.Hangup(context.WithoutCancel(ctx), causeNormal)
}

// open makes the party of the destination that a teleprinter typed.
//
//   - ctx: the call.
//   - dest: "M" and a phone, "E" and a name, or a telex number with
//     "/" or "-" and an extension if necessary.
//   - caller: the user of the teleprinter line.
//
// It returns nil and the reason when there is no connection.
func (a *App) open(ctx context.Context, dest, caller string) (party, string) {
	dest = strings.ToUpper(strings.TrimSpace(dest))
	name := "Telex " + caller
	switch {
	case strings.HasPrefix(dest, "M"):
		to := strings.ReplaceAll(strings.TrimSpace(dest[1:]), " ", "")
		if to == "" {
			return nil, reasonNP
		}
		return a.phone(strings.ReplaceAll(a.cfg.Text, "{to}", to), caller, name)
	case strings.HasPrefix(dest, "E"):
		to, ok := a.cfg.Mail[strings.TrimSpace(dest[1:])]
		if !ok {
			return nil, reasonNP
		}
		return a.mailbox(to, name)
	}
	peer, ok := a.lookup(dest)
	if !ok {
		return nil, reasonNP
	}
	p, err := connect(ctx, peer, versionName)
	if err != nil {
		a.log.Info("app.telex: i-Telex connection", "dest", dest, "addr", peer.Target(), "err", err)
		return nil, reasonDER
	}
	return p, ""
}

// lookup finds the i-Telex peer of a number: a fixed peer, or the
// entry in a number server.
//
//   - dest: the number, with "/" or "-" and an extension if necessary.
func (a *App) lookup(dest string) (itelex.Peer, bool) {
	dest = strings.ReplaceAll(dest, " ", "")
	number, ext, hasExt := strings.Cut(strings.ReplaceAll(dest, "-", "/"), "/")
	n, err := strconv.ParseUint(number, 10, 32)
	if err != nil {
		return itelex.Peer{}, false
	}
	var peer itelex.Peer
	if s, ok := a.cfg.Peers[number]; ok {
		peer, _ = parsePeer(s) // checked in defaults
	} else {
		found := false
		for _, server := range a.cfg.Directory {
			if _, _, err := net.SplitHostPort(server); err != nil {
				server = net.JoinHostPort(server, strconv.Itoa(itelex.TNSPort))
			}
			p, err := a.query(server, uint32(n), lookupLimit)
			if err == nil {
				peer, found = p, true
				break
			}
			a.log.Info("app.telex: number server", "server", server, "number", number, "err", err)
			if errors.Is(err, itelex.ErrNotFound) {
				return itelex.Peer{}, false
			}
		}
		if !found {
			return itelex.Peer{}, false
		}
	}
	if hasExt {
		if _, err := itelex.EncodeExtension(ext); err != nil {
			return itelex.Peer{}, false
		}
		peer.Extension = ext
	}
	return peer, true
}
