package sip

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/emiago/sipgo/sip"
)

// TrunkProbe is the result of an OPTIONS request to one server of a
// trunk.
type TrunkProbe struct {
	Server    netip.AddrPort // the server, from DNS
	Transport string         // "udp", "tcp" or "tls"
	RTT       time.Duration  // the time to the response
	Status    int            // the SIP status code; 0 if there is no response
	Reason    string         // the reason phrase of the response
	Err       error          // why there is no response
}

// probeTimeout is the time that TestTrunk waits for each server.
const probeTimeout = 5 * time.Second

// TestTrunk looks up the servers of a trunk again and sends an OPTIONS
// request to each. Any response is an answer: the server is up. A
// response such as 403 or 404 tells that the server is up but does not
// accept this account or this address.
//
//   - ctx: the time limit of all the probes.
//   - name: the name of the trunk.
func (c *Channel) TestTrunk(ctx context.Context, name string) ([]TrunkProbe, error) {
	t, ok := c.trunk(name)
	if !ok {
		return nil, fmt.Errorf("sip: no trunk %q", name)
	}
	t.hops.lookup()
	t.hops.mu.Lock()
	servers := append([]server(nil), t.hops.servers...)
	t.hops.mu.Unlock()
	if len(servers) == 0 {
		return nil, fmt.Errorf("sip: trunk %s: DNS gives no server for %s", name, t.hops.host)
	}
	ep := c.endpointNamed(t.cfg.Network)
	out := make([]TrunkProbe, 0, len(servers))
	for _, s := range servers {
		out = append(out, c.probe(ctx, ep, t, s))
	}
	return out, nil
}

// probe sends one OPTIONS request to a server of a trunk.
func (c *Channel) probe(ctx context.Context, ep *endpoint, t *trunk, s server) TrunkProbe {
	p := TrunkProbe{Server: s.addr, Transport: s.transport}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req := sip.NewRequest(sip.OPTIONS, t.uri(""))
	from := &sip.FromHeader{Address: t.fromUri(t.cfg.User), Params: sip.NewParams()}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	req.AppendHeader(&sip.ToHeader{Address: t.uri("")})
	// Microsoft Teams sends its OPTIONS to the host of this Contact,
	// and refuses a Contact with an IP address.
	req.AppendHeader(&sip.ContactHeader{Address: t.contact(ep, "dpbx")})
	t.addHeaders(req)
	req.SetDestination(s.addr.String())
	if s.transport != "udp" {
		req.SetTransport(s.transport)
	}
	start := time.Now()
	res, err := ep.client.Do(ctx, req)
	p.RTT = time.Since(start)
	switch {
	case err != nil:
		p.Err = err
	case res == nil:
		p.Err = fmt.Errorf("no response")
	default:
		p.Status, p.Reason = res.StatusCode, res.Reason
	}
	return p
}
