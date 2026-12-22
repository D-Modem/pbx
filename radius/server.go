package radius

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// Client is a RADIUS client (a NAS) that the server accepts.
type Client struct {
	Prefix netip.Prefix // the addresses of the client
	Secret []byte       // the shared secret
	// DisconnectPort is the port of the Disconnect-Request (RFC 5176) on
	// the client, normally 3799; 0 if the client does not accept it.
	DisconnectPort uint16
}

// Request is a request that the server accepted from a client.
type Request struct {
	*Packet
	Client *Client
	From   netip.AddrPort
	// Password is the clear User-Password of an Access-Request; "" if
	// the request has none.
	Password string
}

// Handler answers the requests.
type Handler interface {
	// Access answers an Access-Request with a PAP password. The answer
	// is req.Response(CodeAccessAccept) or req.Response(CodeAccessReject)
	// with attributes.
	Access(ctx context.Context, req *Request) *Packet
	// Accounting records an Accounting-Request. The server sends the
	// Accounting-Response when it returns.
	Accounting(ctx context.Context, req *Request)
}

// dupTime is how long the server keeps a response, to send it again for
// a request that the client sends again.
const dupTime = 30 * time.Second

// maxWorkers is the most requests that the server answers at the same
// time. More requests wait.
const maxWorkers = 256

// Server is a RADIUS server for the authentication and the accounting
// ports.
type Server struct {
	Clients []Client
	Handler Handler
	Log     *slog.Logger

	mu   sync.Mutex
	dups map[dupKey]*dupEntry
	sem  chan struct{}
}

// dupKey identifies a request: the address, the ID and the
// authenticator.
type dupKey struct {
	from netip.AddrPort
	id   byte
	auth [16]byte
}

// dupEntry is a request that the server answers or answered. resp is
// nil while the answer is not ready.
type dupEntry struct {
	resp []byte
	at   time.Time
}

// Client returns the client of an address: the one with the longest
// prefix that contains it, or nil.
//
//   - a: the source address of a request.
func (s *Server) Client(a netip.Addr) *Client {
	a = a.Unmap()
	var best *Client
	for i := range s.Clients {
		c := &s.Clients[i]
		if c.Prefix.Contains(a) && (best == nil || c.Prefix.Bits() > best.Prefix.Bits()) {
			best = c
		}
	}
	return best
}

// Serve answers the requests on conn until ctx ends. Use one Serve for
// the authentication port and one for the accounting port: each port
// accepts all request types.
//
//   - conn: a UDP socket.
func (s *Server) Serve(ctx context.Context, conn net.PacketConn) error {
	s.mu.Lock()
	if s.dups == nil {
		s.dups = make(map[dupKey]*dupEntry)
		s.sem = make(chan struct{}, maxWorkers)
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
	s.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	buf := make([]byte, maxLen)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		ua, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		raw := append([]byte(nil), buf[:n]...)
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		wg.Add(1)
		go func() {
			defer func() { <-s.sem; wg.Done() }()
			if resp := s.handle(ctx, raw, ua.AddrPort()); resp != nil {
				conn.WriteTo(resp, addr)
			}
		}()
	}
}

// handle checks one request and returns the response bytes, or nil to
// send nothing.
func (s *Server) handle(ctx context.Context, raw []byte, from netip.AddrPort) []byte {
	c := s.Client(from.Addr())
	if c == nil {
		s.Log.Debug("radius: a request from an unknown address", "from", from)
		return nil
	}
	p, err := Parse(raw)
	if err != nil {
		s.Log.Debug("radius: a packet that is not valid", "from", from)
		return nil
	}
	key := dupKey{from: from, id: p.ID, auth: p.Authenticator}
	if resp, dup := s.dup(key); dup {
		return resp
	}
	req := &Request{Packet: p, Client: c, From: from}
	var resp *Packet
	switch p.Code {
	case CodeAccessRequest:
		if !VerifyAccessRequest(raw, c.Secret) {
			s.Log.Warn("radius: an Access-Request with no correct Message-Authenticator; set the client to send it, or check the secret", "from", from)
			s.forget(key)
			return nil
		}
		if req.Password, err = p.Password(c.Secret); err != nil {
			// CHAP and other methods need the clear password on the
			// server. The BBS keeps only a hash.
			resp = p.Response(CodeAccessReject)
			resp.AddString(AttrReplyMessage, "Use PAP")
			break
		}
		resp = s.Handler.Access(ctx, req)
	case CodeAccountingRequest:
		if !VerifyRequest(raw, c.Secret) {
			s.Log.Warn("radius: an Accounting-Request with a wrong authenticator; check the secret", "from", from)
			s.forget(key)
			return nil
		}
		s.Handler.Accounting(ctx, req)
		resp = p.Response(CodeAccountingResponse)
	default:
		s.forget(key)
		return nil
	}
	b, err := resp.EncodeResponse(c.Secret)
	if err != nil {
		s.Log.Error("radius: response", "err", err)
		s.forget(key)
		return nil
	}
	s.done(key, b)
	return b
}

// dup tells if a request is a copy of an earlier one, and returns the
// earlier response (nil if it is not ready). It records a new request.
func (s *Server) dup(k dupKey) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.dups) > 1024 {
		for key, e := range s.dups {
			if now.Sub(e.at) > dupTime {
				delete(s.dups, key)
			}
		}
	}
	if e, ok := s.dups[k]; ok && now.Sub(e.at) <= dupTime {
		return e.resp, true
	}
	s.dups[k] = &dupEntry{at: now}
	return nil, false
}

// done records the response of a request.
func (s *Server) done(k dupKey, resp []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dups[k] = &dupEntry{resp: resp, at: time.Now()}
}

// forget removes a request that got no response.
func (s *Server) forget(k dupKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dups, k)
}

// ErrNoDisconnect tells that a client does not accept the
// Disconnect-Request.
var ErrNoDisconnect = errors.New("radius: the client has no disconnect port")

// Disconnect sends a Disconnect-Request (RFC 5176) to a NAS and waits
// for the answer. It tries three times, 3 seconds each.
//
//   - nas: the address of the NAS.
//   - c: the client of the NAS.
//   - attrs: the attributes that identify the session, for example
//     User-Name and Acct-Session-Id.
func Disconnect(ctx context.Context, nas netip.Addr, c *Client, attrs []Attr) error {
	if c.DisconnectPort == 0 {
		return ErrNoDisconnect
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", net.JoinHostPort(nas.String(), strconv.Itoa(int(c.DisconnectPort))))
	if err != nil {
		return err
	}
	defer conn.Close()
	var id [1]byte
	rand.Read(id[:])
	p := &Packet{Code: CodeDisconnectRequest, ID: id[0], Attrs: attrs}
	b, err := p.EncodeRequest(c.Secret)
	if err != nil {
		return err
	}
	buf := make([]byte, maxLen)
	for range 3 {
		if _, err := conn.Write(b); err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			n, err := conn.Read(buf)
			if err != nil {
				break // the time ended: send again
			}
			r, err := Parse(buf[:n])
			if err != nil || r.ID != p.ID || !VerifyResponse(buf[:n], p.Authenticator, c.Secret) {
				continue
			}
			switch r.Code {
			case CodeDisconnectACK:
				return nil
			case CodeDisconnectNAK:
				cause, _ := r.Uint32(101) // Error-Cause
				return fmt.Errorf("radius: the NAS refused the disconnect (error cause %d)", cause)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.New("radius: the NAS did not answer the disconnect")
}
