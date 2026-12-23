package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/radius"
)

// radiusConfig is the "radius" object: a RADIUS server for network
// access servers (NAS) that log in the clients of the BBS.
type radiusConfig struct {
	Addr     string               `json:"addr"`      // the authentication port; default ":1812"
	AcctAddr string               `json:"acct_addr"` // the accounting port; default ":1813"
	Clients  []radiusClientConfig `json:"clients"`
	// Limits are the time and data limits of the clients; nil for the
	// limits of the "ppp" object.
	Limits *clients.Limits `json:"limits"`
	// IdleTime is the time in seconds with no accounting packet after
	// which a session is ended in the usage history; default 7200.
	IdleTime int `json:"idle_time"`
}

// radiusClientConfig is one NAS.
type radiusClientConfig struct {
	Address        string `json:"address"`         // an IP address or a prefix, for example "192.168.1.0/24"
	Secret         string `json:"secret"`          // the shared secret
	DisconnectPort uint16 `json:"disconnect_port"` // the Disconnect-Request port of the NAS, normally 3799; 0 for none
}

// radiusClients returns the clients of the configuration.
func (c *radiusConfig) radiusClients() ([]radius.Client, error) {
	if len(c.Clients) == 0 {
		return nil, errors.New(`radius: "clients" is empty`)
	}
	out := make([]radius.Client, len(c.Clients))
	for i, cc := range c.Clients {
		pfx, err := netip.ParsePrefix(cc.Address)
		if err != nil {
			a, err2 := netip.ParseAddr(cc.Address)
			if err2 != nil {
				return nil, fmt.Errorf("radius: client address %q: %w", cc.Address, err)
			}
			pfx = netip.PrefixFrom(a, a.BitLen())
		}
		if len(cc.Secret) < 16 {
			return nil, fmt.Errorf("radius: the secret of client %s is shorter than 16 characters", cc.Address)
		}
		out[i] = radius.Client{Prefix: pfx.Masked(), Secret: []byte(cc.Secret), DisconnectPort: cc.DisconnectPort}
	}
	return out, nil
}

// startRADIUS starts the RADIUS server on its two ports. It returns a
// function that waits for the server to stop after ctx ends.
//
//   - rc: the "radius" object.
//   - d: the client directory.
//   - pppLimits: the limits of the "ppp" object, for a nil rc.Limits.
func startRADIUS(ctx context.Context, rc *radiusConfig, d *clients.Directory, pppLimits *clients.Limits, log *slog.Logger) (func() error, error) {
	cl, err := rc.radiusClients()
	if err != nil {
		return nil, err
	}
	addr, acct := rc.Addr, rc.AcctAddr
	if addr == "" {
		addr = ":1812"
	}
	if acct == "" {
		acct = ":1813"
	}
	h := newRADIUSHandler(ctx, d, rc, pppLimits, log)
	srv := &radius.Server{Clients: cl, Handler: h, Log: log}
	var conns []net.PacketConn
	for _, a := range []string{addr, acct} {
		c, err := net.ListenPacket("udp", a)
		if err != nil {
			for _, c := range conns {
				c.Close()
			}
			return nil, err
		}
		conns = append(conns, c)
	}
	done := make(chan error, len(conns)+1)
	for _, c := range conns {
		go func() { done <- srv.Serve(ctx, c) }()
	}
	go func() { h.run(ctx, beatEvery); done <- nil }()
	log.Info("radius: ready", "addr", addr, "acct_addr", acct, "clients", len(cl))
	return func() error {
		var err error
		for range len(conns) + 1 {
			err = errors.Join(err, <-done)
		}
		return err
	}, nil
}

// radiusHandler answers the RADIUS requests with the client directory,
// and keeps the sessions of the NAS in the online list and the usage
// history.
type radiusHandler struct {
	ctx    context.Context
	d      *clients.Directory
	limits *clients.Limits
	idle   time.Duration
	log    *slog.Logger
	// disconnect sends a Disconnect-Request; radius.Disconnect, or a
	// fake in the tests.
	disconnect func(ctx context.Context, nas netip.Addr, c *radius.Client, attrs []radius.Attr) error

	mu       sync.Mutex
	allow    map[string]clients.Allowance // by the lower-case user name, after Access-Accept
	sessions map[string]*radSession       // by the NAS and Acct-Session-Id
}

// radSession is a session that a NAS told about in accounting.
type radSession struct {
	client   *radius.Client
	from     netip.Addr // the source address of the NAS, for the disconnect
	nas      netip.Addr // the NAS-IP-Address, or the source address
	id       string     // Acct-Session-Id
	onlineID int64      // 0 if not in the online list
	s        clients.Session
	allow    clients.Allowance
	last     time.Time // the last accounting packet
	kicked   bool      // a disconnect was sent
}

// newRADIUSHandler returns the handler.
func newRADIUSHandler(ctx context.Context, d *clients.Directory, rc *radiusConfig, pppLimits *clients.Limits, log *slog.Logger) *radiusHandler {
	h := &radiusHandler{
		ctx: ctx, d: d, limits: rc.Limits, idle: time.Duration(rc.IdleTime) * time.Second, log: log,
		disconnect: radius.Disconnect,
		allow:      map[string]clients.Allowance{}, sessions: map[string]*radSession{},
	}
	if h.limits == nil {
		h.limits = pppLimits
	}
	if h.idle <= 0 {
		h.idle = 2 * time.Hour
	}
	return h
}

// dbCtx returns a context for one database operation. It works also
// after the server context ends, so that the usage history is complete.
func (h *radiusHandler) dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(h.ctx), 10*time.Second)
}

// Access checks the PAP password of a client and its limits. The accept
// has a Session-Timeout when the client has a time limit.
func (h *radiusHandler) Access(_ context.Context, req *radius.Request) *radius.Packet {
	ctx, cancel := h.dbCtx()
	defer cancel()
	user := req.String(radius.AttrUserName)
	c, err := h.d.Check(ctx, user, req.Password)
	if err != nil {
		if !errors.Is(err, clients.ErrLogin) {
			h.log.Error("radius: client directory", "user", user, "err", err)
		}
		return req.Response(radius.CodeAccessReject)
	}
	a, err := h.d.Allowance(ctx, c.Name, h.limits.For(c), time.Now())
	if err != nil {
		resp := req.Response(radius.CodeAccessReject)
		if errors.Is(err, clients.ErrLimit) {
			h.log.Info("radius: the client cannot log in", "user", c.Name, "reason", err)
			resp.AddString(radius.AttrReplyMessage, "Limit reached")
		} else {
			h.log.Error("radius: usage history", "user", c.Name, "err", err)
		}
		return resp
	}
	h.mu.Lock()
	h.allow[strings.ToLower(c.Name)] = a
	h.mu.Unlock()
	resp := req.Response(radius.CodeAccessAccept)
	if a.HasTime {
		resp.AddUint32(radius.AttrSessionTimeout, uint32((a.Time+time.Second-1)/time.Second))
	}
	return resp
}

// Accounting keeps the online list and the usage history.
func (h *radiusHandler) Accounting(_ context.Context, req *radius.Request) {
	status, _ := req.Uint32(radius.AttrAcctStatusType)
	nas, ok := req.Addr(radius.AttrNASIPAddress)
	if !ok {
		nas = req.From.Addr().Unmap()
	}
	key := nas.String() + "|" + req.String(radius.AttrAcctSessionID)
	now := time.Now()
	switch status {
	case radius.AcctStart, radius.AcctInterim:
		h.mu.Lock()
		rs, known := h.sessions[key]
		if !known {
			rs = &radSession{client: req.Client, from: req.From.Addr().Unmap(), nas: nas, id: req.String(radius.AttrAcctSessionID)}
			rs.s = sessionOf(req, now)
			rs.allow = h.allow[strings.ToLower(rs.s.Client)]
			h.sessions[key] = rs
		}
		rs.s.BytesIn, rs.s.BytesOut = octets(req)
		rs.last = now
		h.mu.Unlock()
		if !known {
			ctx, cancel := h.dbCtx()
			id, err := h.d.GoOnline(ctx, rs.s, "radius:"+nas.String(), 0)
			cancel()
			if err != nil {
				h.log.Error("radius: online list", "user", rs.s.Client, "err", err)
			}
			h.mu.Lock()
			rs.onlineID = id
			h.mu.Unlock()
		}
	case radius.AcctStop:
		h.mu.Lock()
		rs := h.sessions[key]
		delete(h.sessions, key)
		h.mu.Unlock()
		s := sessionOf(req, now)
		var onlineID int64
		if rs != nil {
			onlineID = rs.onlineID
			if _, ok := req.Uint32(radius.AttrAcctSessionTime); !ok {
				s.Started = rs.s.Started
			}
		}
		h.finish(onlineID, s, now)
	case radius.AcctOn, radius.AcctOff:
		// The NAS started or stops: its sessions ended.
		h.mu.Lock()
		var ended []*radSession
		for k, rs := range h.sessions {
			if rs.nas == nas {
				ended = append(ended, rs)
				delete(h.sessions, k)
			}
		}
		h.mu.Unlock()
		for _, rs := range ended {
			h.finish(rs.onlineID, rs.s, rs.last)
		}
	}
}

// finish removes a session from the online list and records it.
//
//   - onlineID: the online row; 0 for none.
//   - s: the session.
//   - end: the end of the session.
func (h *radiusHandler) finish(onlineID int64, s clients.Session, end time.Time) {
	ctx, cancel := h.dbCtx()
	defer cancel()
	if onlineID != 0 {
		if err := h.d.GoOffline(ctx, onlineID); err != nil {
			h.log.Error("radius: online list", "user", s.Client, "err", err)
		}
	}
	s.Ended = end
	if err := h.d.AddSession(ctx, s); err != nil {
		h.log.Error("radius: usage history", "user", s.Client, "err", err)
	}
}

// run updates the online list every period until ctx ends. It ends
// the sessions with no accounting packet for the idle time, and sends a
// Disconnect-Request for a session that a sysop ended or that used the
// data of the client.
//
//   - every: the period.
func (h *radiusHandler) run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.tick(ctx)
		}
	}
}

// tick does one update of run.
func (h *radiusHandler) tick(ctx context.Context) {
	now := time.Now()
	type beat struct {
		rs                *radSession
		onlineID, in, out int64
		over              bool // the client used the data of the allowance
	}
	var beats []beat
	var idle []*radSession
	h.mu.Lock()
	for k, rs := range h.sessions {
		if now.Sub(rs.last) > h.idle {
			idle = append(idle, rs)
			delete(h.sessions, k)
			continue
		}
		over := rs.allow.HasBytes && rs.s.BytesIn+rs.s.BytesOut >= rs.allow.Bytes
		beats = append(beats, beat{rs, rs.onlineID, rs.s.BytesIn, rs.s.BytesOut, over})
	}
	h.mu.Unlock()
	for _, rs := range idle {
		h.log.Info("radius: no accounting from the NAS; the session ends", "user", rs.s.Client, "nas", rs.nas)
		h.finish(rs.onlineID, rs.s, rs.last)
	}
	for _, b := range beats {
		kick := b.over
		if b.onlineID != 0 {
			dctx, cancel := h.dbCtx()
			k, err := h.d.Beat(dctx, b.onlineID, b.in, b.out)
			cancel()
			if err != nil && !errors.Is(err, clients.ErrNotOnline) {
				h.log.Error("radius: online list", "user", b.rs.s.Client, "err", err)
			}
			kick = kick || k
		}
		h.mu.Lock()
		send := kick && !b.rs.kicked
		b.rs.kicked = b.rs.kicked || kick
		h.mu.Unlock()
		if send {
			go h.kick(ctx, b.rs, b.over)
		}
	}
}

// kick sends a Disconnect-Request for a session.
//
//   - over: the client used the data of the allowance; else a sysop
//     asked.
func (h *radiusHandler) kick(ctx context.Context, rs *radSession, over bool) {
	why := "a sysop ended the session"
	if over {
		why = "the client used the data of this month"
	}
	attrs := []radius.Attr{
		{Type: radius.AttrUserName, Value: []byte(rs.s.Client)},
		{Type: radius.AttrAcctSessionID, Value: []byte(rs.id)},
	}
	err := h.disconnect(ctx, rs.from, rs.client, attrs)
	switch {
	case errors.Is(err, radius.ErrNoDisconnect):
		h.log.Warn("radius: cannot end the session: the NAS has no disconnect_port", "user", rs.s.Client, "nas", rs.from, "reason", why)
	case err != nil:
		h.log.Error("radius: disconnect", "user", rs.s.Client, "nas", rs.from, "reason", why, "err", err)
	default:
		h.log.Info("radius: session ended", "user", rs.s.Client, "nas", rs.from, "reason", why)
	}
}

// sessionOf returns the session in an accounting request.
//
//   - now: the time of the request; the start is now less
//     Acct-Session-Time.
func sessionOf(req *radius.Request, now time.Time) clients.Session {
	s := clients.Session{
		Client: req.String(radius.AttrUserName), Caller: req.String(radius.AttrCallingStationID),
		Protocol: "radius", Rate: req.String(radius.AttrConnectInfo), Started: now,
	}
	if fp, ok := req.Uint32(radius.AttrFramedProtocol); ok && fp == 1 {
		s.Protocol = "ppp"
	}
	if a, ok := req.Addr(radius.AttrFramedIPAddress); ok {
		s.Address = a.String()
	}
	if t, ok := req.Uint32(radius.AttrAcctSessionTime); ok {
		s.Started = now.Add(-time.Duration(t) * time.Second)
	}
	s.BytesIn, s.BytesOut = octets(req)
	return s
}

// octets returns the bytes from and to the user in an accounting
// request, with the gigaword counters.
func octets(req *radius.Request) (in, out int64) {
	i, _ := req.Uint32(radius.AttrAcctInputOctets)
	o, _ := req.Uint32(radius.AttrAcctOutputOctets)
	ig, _ := req.Uint32(radius.AttrAcctInputGigawords)
	og, _ := req.Uint32(radius.AttrAcctOutputGigawords)
	return int64(ig)<<32 | int64(i), int64(og)<<32 | int64(o)
}
