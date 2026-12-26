// Package csta is a CTI server: CSTA XML (ECMA-323) over TCP, as in
// Annex J.2 of the standard. A CRM, a desktop dialer or a TAPI driver
// that speaks CSTA monitors the phones of the users, gets an event
// for each call (screen pop), and controls the calls: it dials,
// hangs up and transfers.
package csta

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "csta" object of the configuration.
type Config struct {
	Listen string `json:"listen"` // the TCP address; default 127.0.0.1:1040
	// Allow are the IP prefixes of the CTI clients; default the
	// loopback addresses only. CSTA has no password: keep the server
	// on a trusted network.
	Allow []string `json:"allow"`
	Ring  int      `json:"ring"` // MakeCall: the seconds that the phone of the user rings; default 30
}

// Deps are the parts of D-PBX that the server uses.
type Deps struct {
	// Watch gives the line events of the phones (module.LineEvents).
	Watch func(f func(module.LineEvent)) (stop func())
	// Originate rings a phone and routes the answered call to a number
	// (core.Switch.Originate).
	Originate func(target, dest string, caller guard.Caller, ring time.Duration) (string, <-chan error, error)
	EndCall   func(id string) bool                 // ends a call (core.Dialplan.EndCall)
	Redirect  func(id, context, exten string) bool // moves a call (core.Dialplan.Redirect)
	// Phone does an action on the call of a desk phone: "answer",
	// "hold" or "resume" (service/phonectl). Nil refuses AnswerCall,
	// HoldCall and RetrieveCall.
	Phone func(ctx context.Context, user, action string) error
	Log   *slog.Logger
}

// The limits of the server.
const (
	defaultListen = "127.0.0.1:1040"
	prefixLen     = 8                // the header, the length and the invoke ID (Annex J.2)
	eventInvoke   = "9999"           // the invoke ID of events
	queueLen      = 256              // the events that wait for a slow client
	idleTimeout   = 10 * time.Minute // a client with no message for this time is gone
	writeTimeout  = 10 * time.Second
)

// nsDefault is the namespace of the answers to a client that did not
// send a request yet.
const nsDefault = "http://www.ecma-international.org/standards/ecma-323/csta/ed6"

// Server is the CTI server.
type Server struct {
	cfg   Config
	deps  Deps
	allow []netip.Prefix
	ring  time.Duration

	mu       sync.Mutex
	sessions map[*session]struct{}
	lines    map[string]map[string]string // user, then line ID, to the call ID (Parent)
	nextRef  int                          // the last monitor cross reference ID
}

// New checks the configuration and makes the server.
func New(cfg Config, deps Deps) (*Server, error) {
	s := &Server{cfg: cfg, deps: deps, sessions: map[*session]struct{}{}, lines: map[string]map[string]string{}}
	s.cfg.Listen = cmp.Or(cfg.Listen, defaultListen)
	if s.deps.Log == nil {
		s.deps.Log = slog.Default()
	}
	allow := cfg.Allow
	if len(allow) == 0 {
		allow = []string{"127.0.0.0/8", "::1/128"}
	}
	for _, a := range allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return nil, fmt.Errorf("csta: allow %q: %w", a, err)
		}
		s.allow = append(s.allow, p.Masked())
	}
	s.ring = time.Duration(cmp.Or(cfg.Ring, 30)) * time.Second
	if deps.Watch == nil || deps.Originate == nil || deps.EndCall == nil || deps.Redirect == nil {
		return nil, errors.New("csta: the server needs the phones and the dialplan")
	}
	return s, nil
}

// Listen opens the TCP address of the configuration, for Serve.
func (s *Server) Listen() (net.Listener, error) {
	l, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("csta: %w", err)
	}
	return l, nil
}

// Serve takes the clients on l until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	unwatch := s.deps.Watch(s.lineEvent)
	defer unwatch()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("csta: %w", err)
		}
		if !s.allowed(conn.RemoteAddr()) {
			s.deps.Log.Warn("csta: client refused", "addr", conn.RemoteAddr())
			conn.Close()
			continue
		}
		wg.Go(func() { s.serveConn(ctx, conn) })
	}
}

// allowed tells if a client address is in Allow.
func (s *Server) allowed(a net.Addr) bool {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return slices.ContainsFunc(s.allow, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// session is one CTI client.
type session struct {
	conn     net.Conn
	out      chan []byte // the framed messages to send
	mu       sync.Mutex
	ns       string            // the namespace of the client
	monitors map[string]string // cross reference ID to device
}

// serveConn reads the requests of one client until it goes.
func (s *Server) serveConn(ctx context.Context, conn net.Conn) {
	ss := &session{conn: conn, out: make(chan []byte, queueLen), ns: nsDefault, monitors: map[string]string{}}
	s.mu.Lock()
	s.sessions[ss] = struct{}{}
	s.mu.Unlock()
	s.deps.Log.Info("csta: client", "addr", conn.RemoteAddr())
	cctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.sessions, ss)
		s.mu.Unlock()
		conn.Close()
	}()
	go ss.writer(cctx)
	stop := context.AfterFunc(cctx, func() { conn.Close() })
	defer stop()
	br := bufio.NewReader(conn)
	for {
		conn.SetReadDeadline(time.Now().Add(idleTimeout))
		invoke, body, err := readMessage(br)
		if err != nil {
			if !errors.Is(err, io.EOF) && cctx.Err() == nil {
				s.deps.Log.Info("csta: client gone", "addr", conn.RemoteAddr(), "err", err)
			}
			return
		}
		ss.send(invoke, s.handle(ss, body))
	}
}

// writer sends the messages of the session in order.
func (ss *session) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-ss.out:
			ss.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := ss.conn.Write(m); err != nil {
				ss.conn.Close()
				return
			}
		}
	}
}

// send frames an XML message and puts it in the queue. A client that
// does not read loses its connection.
func (ss *session) send(invoke string, msg []byte) {
	if msg == nil {
		return
	}
	select {
	case ss.out <- frame(invoke, msg):
	default:
		ss.conn.Close()
	}
}

// ErrFrame tells that a message does not have the format of Annex J.2.
var ErrFrame = errors.New("csta: bad message prefix")

// readMessage reads one message: the two byte header 0x0000, the two
// byte length of the whole message, the four digit invoke ID and the
// XML.
func readMessage(r io.Reader) (invoke string, body []byte, err error) {
	var pre [prefixLen]byte
	if _, err := io.ReadFull(r, pre[:]); err != nil {
		return "", nil, err
	}
	n := int(binary.BigEndian.Uint16(pre[2:4]))
	if pre[0] != 0 || pre[1] != 0 || n < prefixLen {
		return "", nil, fmt.Errorf("%w: % x", ErrFrame, pre[:4])
	}
	body = make([]byte, n-prefixLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return "", nil, err
	}
	return string(pre[4:]), body, nil
}

// frame returns a message with its prefix.
//
//   - invoke: the four digit invoke ID; eventInvoke for an event.
func frame(invoke string, msg []byte) []byte {
	out := make([]byte, prefixLen, prefixLen+len(msg))
	binary.BigEndian.PutUint16(out[2:4], uint16(prefixLen+len(msg)))
	copy(out[4:], fmt.Sprintf("%-4.4s", invoke))
	return append(out, msg...)
}

// The requests of the clients. The XML names have no namespace, so
// that the editions 3 to 6 of the standard all match.
type (
	connectionID struct {
		CallID   string `xml:"callID"`
		DeviceID string `xml:"deviceID"`
	}
	deviceList struct {
		Text string   `xml:",chardata"`
		IDs  []string `xml:"deviceID"`
	}
	monitorStart struct {
		Device string `xml:"monitorObject>deviceObject"`
	}
	monitorStop struct {
		Ref string `xml:"monitorCrossRefID"`
	}
	makeCall struct {
		Calling string `xml:"callingDevice"`
		Called  string `xml:"calledDirectoryNumber"`
	}
	clearConnection struct {
		Conn connectionID `xml:"connectionToBeCleared"`
	}
	// phoneCall is AnswerCall, HoldCall or RetrieveCall: each has one
	// connection, with a different element name.
	phoneCall struct {
		Conns []connectionID `xml:",any"`
	}
	singleStep struct {
		Active connectionID `xml:"activeCall"`
		To     string       `xml:"transferredTo"`
	}
	deflectCall struct {
		Conn connectionID `xml:"callToBeDiverted"`
		To   deviceList   `xml:"newDestination"`
	}
)

// handle runs one request and returns the answer.
func (s *Server) handle(ss *session, body []byte) []byte {
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(body, &root); err != nil {
		return ss.fail("operation", "generic")
	}
	if strings.HasPrefix(root.XMLName.Space, "http://www.ecma-international.org/standards/ecma-323/csta/") {
		ss.mu.Lock()
		ss.ns = root.XMLName.Space
		ss.mu.Unlock()
	}
	switch root.XMLName.Local {
	case "MonitorStart":
		var r monitorStart
		if xml.Unmarshal(body, &r) != nil || device(r.Device) == "" {
			return ss.fail("operation", "invalidMonitorObject")
		}
		s.mu.Lock()
		s.nextRef++
		ref := strconv.Itoa(s.nextRef)
		s.mu.Unlock()
		ss.mu.Lock()
		ss.monitors[ref] = device(r.Device)
		ss.mu.Unlock()
		return ss.msg("MonitorStartResponse", el("monitorCrossRefID", ref))
	case "MonitorStop":
		var r monitorStop
		xml.Unmarshal(body, &r)
		ss.mu.Lock()
		_, ok := ss.monitors[r.Ref]
		delete(ss.monitors, r.Ref)
		ss.mu.Unlock()
		if !ok {
			return ss.fail("operation", "invalidCrossRefID")
		}
		return ss.msg("MonitorStopResponse")
	case "MakeCall":
		var r makeCall
		if xml.Unmarshal(body, &r) != nil || device(r.Calling) == "" || device(r.Called) == "" {
			return ss.fail("operation", "invalidCallingDeviceID")
		}
		dev := device(r.Calling)
		id, _, err := s.deps.Originate("sip:"+dev, device(r.Called), guard.Caller{User: dev, Authenticated: true}, s.ring)
		if err != nil {
			s.deps.Log.Info("csta: MakeCall failed", "device", dev, "err", err)
			return ss.fail("stateIncompatibility", "invalidCallingDeviceState")
		}
		return ss.msg("MakeCallResponse", el("callingDevice", el("callID", id)+el("deviceID", dev)))
	case "ClearConnection":
		var r clearConnection
		if xml.Unmarshal(body, &r) != nil || !s.deps.EndCall(r.Conn.CallID) {
			return ss.fail("operation", "invalidConnectionID")
		}
		return ss.msg("ClearConnectionResponse")
	case "AnswerCall", "HoldCall", "RetrieveCall":
		return s.phoneCall(ss, root.XMLName.Local, body)
	case "SingleStepTransferCall":
		var r singleStep
		if xml.Unmarshal(body, &r) != nil || device(r.To) == "" {
			return ss.fail("operation", "invalidDestination")
		}
		if !s.deps.Redirect(r.Active.CallID, "", device(r.To)) {
			return ss.fail("operation", "invalidConnectionID")
		}
		return ss.msg("SingleStepTransferCallResponse", el("transferredCall", el("callID", r.Active.CallID)+el("deviceID", device(r.To))))
	case "DeflectCall":
		var r deflectCall
		xml.Unmarshal(body, &r)
		to := device(r.To.Text)
		if len(r.To.IDs) > 0 {
			to = device(r.To.IDs[0])
		}
		if to == "" {
			return ss.fail("operation", "invalidDestination")
		}
		if !s.deps.Redirect(r.Conn.CallID, "", to) {
			return ss.fail("operation", "invalidConnectionID")
		}
		return ss.msg("DeflectCallResponse")
	case "SystemStatus":
		return ss.msg("SystemStatusResponse")
	case "SystemStatusResponse":
		return nil // the answer to our status; D-PBX sends none
	default:
		return ss.fail("systemResourceAvailibility", "serviceNotSupported")
	}
}

// phoneActions are the phone actions of the CSTA services.
var phoneActions = map[string]string{"AnswerCall": "answer", "HoldCall": "hold", "RetrieveCall": "resume"}

// phoneCall presses a key on the desk phone of a connection: answer,
// hold or retrieve. The device of the connection is the phone. With no
// device, the server finds the phone that has the call.
//
//   - ss: the session of the client.
//   - service: "AnswerCall", "HoldCall" or "RetrieveCall".
//   - body: the request.
func (s *Server) phoneCall(ss *session, service string, body []byte) []byte {
	if s.deps.Phone == nil {
		return ss.fail("systemResourceAvailibility", "serviceNotSupported")
	}
	var r phoneCall
	if xml.Unmarshal(body, &r) != nil || len(r.Conns) == 0 {
		return ss.fail("operation", "invalidConnectionID")
	}
	user := device(r.Conns[0].DeviceID)
	if user == "" {
		user = s.userOf(r.Conns[0].CallID)
	}
	if user == "" {
		return ss.fail("operation", "invalidConnectionID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := s.deps.Phone(ctx, user, phoneActions[service]); err != nil {
		s.deps.Log.Info("csta: phone control failed", "service", service, "device", user, "err", err)
		return ss.fail("stateIncompatibility", "invalidObjectState")
	}
	return ss.msg(service + "Response")
}

// userOf returns the user whose phone has a call, or "".
//
//   - id: the call ID (the parent of the line).
func (s *Server) userOf(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for user, lines := range s.lines {
		for line, parent := range lines {
			if id != "" && (parent == id || line == id) {
				return user
			}
		}
	}
	return ""
}

// device returns the user of a device ID: "201", "N<201>" and
// "sip:201@host" are all "201". It returns "" for an empty ID.
func device(id string) string {
	id = strings.TrimSpace(id)
	if s, ok := strings.CutPrefix(id, "N<"); ok {
		id = strings.TrimSuffix(s, ">")
	}
	if s, ok := strings.CutPrefix(id, "sip:"); ok {
		id, _, _ = strings.Cut(s, "@")
	}
	if strings.ContainsAny(id, "<>&\"' ") {
		return ""
	}
	return id
}

// el returns an XML element with escaped text, or with inner XML when
// the text starts with "<".
func el(name, text string) string {
	if !strings.HasPrefix(text, "<") {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(text))
		text = b.String()
	}
	return "<" + name + ">" + text + "</" + name + ">"
}

// msg returns a message in the namespace of the client.
func (ss *session) msg(name string, inner ...string) []byte {
	ss.mu.Lock()
	ns := ss.ns
	ss.mu.Unlock()
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<` + name + ` xmlns="` + ns + `">` + strings.Join(inner, "") + `</` + name + `>`)
}

// fail returns a negative answer (CSTAErrorCode).
//
//   - kind: the kind of the error, for example "operation".
//   - value: the error, for example "invalidConnectionID".
func (ss *session) fail(kind, value string) []byte { return ss.msg("CSTAErrorCode", el(kind, value)) }

// lineEvent sends a line event to the clients that monitor the user.
// The CSTA call ID is the ID of the call in the dialplan, so that a
// client can clear and transfer it.
func (s *Server) lineEvent(e module.LineEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := s.lines[e.User]
	if e.State == module.LineEnded {
		delete(lines, e.ID)
		if len(lines) == 0 {
			delete(s.lines, e.User)
		}
		// A shared line ends its ring token after the answer: the call
		// goes on, with another line ID.
		for _, p := range lines {
			if p == e.Parent {
				return
			}
		}
	} else {
		if lines == nil {
			lines = map[string]string{}
			s.lines[e.User] = lines
		}
		lines[e.ID] = e.Parent
	}
	for ss := range s.sessions {
		for _, ref := range ss.refs(e.User) {
			ss.send(eventInvoke, ss.event(ref, e))
		}
	}
}

// refs returns the cross reference IDs of the monitors of a device.
func (ss *session) refs(dev string) []string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var out []string
	for ref, d := range ss.monitors {
		if d == dev {
			out = append(out, ref)
		}
	}
	slices.Sort(out)
	return out
}

// event returns the CSTA event of a line event; nil if none.
func (ss *session) event(ref string, e module.LineEvent) []byte {
	conn := el("callID", e.Parent) + el("deviceID", e.User)
	dev := func(name, id string) string {
		if id == "" {
			return el(name, el("notKnown", ""))
		}
		return el(name, el("deviceIdentifier", id))
	}
	calling, called := e.Peer, e.User
	if !e.Incoming {
		calling, called = e.User, e.Peer
	}
	common := dev("callingDevice", calling) + dev("calledDevice", called) + el("lastRedirectionDevice", el("notRequired", ""))
	refEl := el("monitorCrossRefID", ref)
	switch {
	case e.State == module.LineRinging && e.Incoming:
		return ss.msg("DeliveredEvent", refEl, el("connection", conn), dev("alertingDevice", e.User), common, el("cause", "normal"))
	case e.State == module.LineConnected && e.Incoming:
		return ss.msg("EstablishedEvent", refEl, el("establishedConnection", conn), dev("answeringDevice", e.User), common, el("cause", "normal"))
	case e.State == module.LineConnected:
		return ss.msg("OriginatedEvent", refEl, el("originatedConnection", conn), dev("callingDevice", e.User), dev("calledDevice", e.Peer), el("cause", "normal"))
	case e.State == module.LineEnded:
		return ss.msg("ConnectionClearedEvent", refEl, el("droppedConnection", conn), dev("releasingDevice", e.User), el("cause", "normalClearing"))
	}
	return nil
}
