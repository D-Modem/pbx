package mgcp

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/mgcp"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// conn is the audio of one call of a line: an RTP session of D-PBX and
// a connection on the gateway (CreateConnection). It is a
// station.Media.
type conn struct {
	e      *endpoint
	callID string
	codec  sdp.Codec
	sess   *rtp.Session
	local  netip.AddrPort // the RTP address of D-PBX for the gateway

	mu      sync.Mutex
	opening bool   // CreateConnection was sent
	closed  bool   // Close came
	connID  string // the connection ID of the gateway; empty before its answer
}

// Media makes the audio of a call: an RTP session on the address of
// D-PBX that the gateway reaches.
func (e *endpoint) Media(l station.Line) (station.Media, error) {
	cd := e.c.prefer[0]
	ip := e.c.localFor(e.g)
	s, err := rtp.Listen(netip.AddrPortFrom(ip, 0), rtp.SessionConfig{Format: format(cd), PT: cd.PT,
		Latch: true, DSCP: e.c.cfg.DSCP})
	if err != nil {
		return nil, err
	}
	return &conn{e: e, callID: fmt.Sprintf("%X", l.Ref), codec: cd, sess: s,
		local: netip.AddrPortFrom(ip, s.LocalAddr().Port())}, nil
}

// Endpoint returns the RTP session.
func (c *conn) Endpoint() media.Endpoint { return c.sess }

// Open asks the gateway for a connection, once. It sends the address of
// the RTP of D-PBX, and the answer gives the address of the gateway.
func (c *conn) Open() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opening || c.closed {
		return
	}
	c.opening = true
	go c.create()
}

// create sends CreateConnection and takes the answer.
func (c *conn) create() {
	offer := &sdp.Session{Origin: "dpbx", ID: uint64(time.Now().Unix()), Addr: c.local,
		Codecs: []sdp.Codec{c.codec}, Ptime: 20 * time.Millisecond, SendRecv: "sendrecv"}
	m := &mgcp.Message{Verb: mgcp.CRCX, Endpoint: c.e.name, SDP: offer.Marshal()}
	m.Set(mgcp.CallID, c.callID).Set(mgcp.Options, "p:20, a:"+c.codec.Name).Set(mgcp.Mode, "sendrecv")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := c.e.c.send(ctx, c.e.g, m)
	if err != nil || r.Code >= 300 {
		c.e.c.log.Warn("mgcp: no connection", "endpoint", c.e.name, "err", err, "response", r)
		return
	}
	id := r.Get(mgcp.ConnectionID)
	if ans, err := sdp.Parse(r.SDP); err == nil && ans.Addr.IsValid() {
		c.sess.SetRemote(ans.Addr)
	}
	c.mu.Lock()
	c.connID = id
	closed := c.closed
	c.mu.Unlock()
	if closed {
		c.remove(id)
	}
}

// remove sends DeleteConnection.
func (c *conn) remove(id string) {
	m := &mgcp.Message{Verb: mgcp.DLCX, Endpoint: c.e.name}
	m.Set(mgcp.CallID, c.callID)
	if id != "" {
		m.Set(mgcp.ConnectionID, id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if r, err := c.e.c.send(ctx, c.e.g, m); err != nil || r.Code >= 300 {
		c.e.c.log.Debug("mgcp: delete connection", "endpoint", c.e.name, "err", err)
	}
}

// Close deletes the connection on the gateway and closes the RTP
// session.
func (c *conn) Close() {
	c.mu.Lock()
	c.closed = true
	id, opening := c.connID, c.opening
	c.mu.Unlock()
	c.sess.Close()
	// Before the answer to CreateConnection, create sends the delete.
	if opening && id != "" {
		go c.remove(id)
	}
}

// Key gives a key of the line to the reader of the audio, as a DTMF
// event.
func (c *conn) Key(d byte) { c.sess.InjectEvent(d) }

// SetData turns comfort noise off for a modem or fax call.
func (c *conn) SetData(on bool) { c.sess.SetComfortNoise(!on) }
