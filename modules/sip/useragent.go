package sip

import (
	"context"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/internal/buildinfo"
)

// agentRequester sends the requests of a client through the transaction
// and transport layers of its user agent, as sipgo does, and adds the
// User-Agent header to each request first. sipgo itself sends no
// User-Agent: its user agent name is only the default From.
//
// It is the one point that all requests pass through: REGISTER, INVITE,
// in-dialog requests and ACK.
type agentRequester struct {
	ua    *sipgo.UserAgent
	agent string // the value of the header, for example "D-PBX 1.2.3"
}

// newAgentRequester makes the requester of the client of ua.
//
//   - ua: the user agent of the client.
func newAgentRequester(ua *sipgo.UserAgent) *agentRequester {
	return &agentRequester{ua: ua, agent: buildinfo.UserAgent()}
}

// Request adds the User-Agent header to req if it has none, and sends
// it. An ACK has no transaction: it goes to the transport layer, and the
// transaction is nil.
//
//   - ctx: the context of the transaction.
//   - req: the request to send.
func (r *agentRequester) Request(ctx context.Context, req *sip.Request) (sip.ClientTransaction, error) {
	// A retry, for example with digest auth, has the header already.
	if req.GetHeader("User-Agent") == nil {
		req.AppendHeader(sip.NewHeader("User-Agent", r.agent))
	}
	if req.IsAck() {
		return nil, r.ua.TransportLayer().WriteMsg(req)
	}
	return r.ua.TransactionLayer().Request(ctx, req)
}
