package sip

import (
	"context"
	"fmt"
	"net"

	"github.com/emiago/sipgo/sip"
)

// branchRetry is the Retry-After of the 503 response of an idle branch
// node, in seconds.
const branchRetry = "30"

// SetBranchIdle sets the state of a branch node of a cluster. An idle
// branch node refuses REGISTER and new calls from phones with 503, so
// that the phones use the head office. Calls that are up stay up.
//
//   - idle: true while the head office serves the site.
func (c *Channel) SetBranchIdle(idle bool) { c.idle.Store(idle) }

// refuseIdle answers a request with 503 if this is an idle branch node.
// It returns true if it answered.
func (c *Channel) refuseIdle(req *sip.Request, tx sip.ServerTransaction) bool {
	if !c.idle.Load() {
		return false
	}
	c.respond(req, tx, 503, "Service Unavailable", sip.NewHeader("Retry-After", branchRetry))
	return true
}

// Ping sends a SIP OPTIONS request to a server and waits for the
// answer. Any response is an answer: the server is up.
//
//   - ctx: the time limit.
//   - addr: the server, host:port or host (port 5060).
func (c *Channel) Ping(ctx context.Context, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = addr, "5060"
	}
	ep := c.eps[0]
	req := sip.NewRequest(sip.OPTIONS, sip.Uri{Scheme: "sip", Host: host})
	req.SetDestination(net.JoinHostPort(host, port))
	// The client adds From, To, Call-ID and CSeq.
	if _, err := ep.client.Do(ctx, req); err != nil {
		return fmt.Errorf("sip: OPTIONS to %s: %w", addr, err)
	}
	return nil
}
