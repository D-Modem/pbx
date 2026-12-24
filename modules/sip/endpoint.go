package sip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/system/network"
)

// ListenConfig is one SIP socket on a named network (the "networks"
// object of the configuration file).
type ListenConfig struct {
	Network string `json:"network"` // the network name
	// Port is the UDP port; default the port of Addr.
	Port int `json:"port"`
	// NoRegister refuses REGISTER and SUBSCRIBE on this socket, for
	// example on the internet network where only trunks connect.
	NoRegister bool `json:"no_register"`
}

// endpoint is one SIP socket with its own SIP stack. With no
// networks, the channel has one endpoint on Addr. With networks, it
// has one endpoint for each Listen entry; each binds to the address of
// its network, and gives that address (or the public one) in Contact
// and SDP.
type endpoint struct {
	name       string         // the network name; "" for Addr
	conn       net.PacketConn // the UDP socket; nil on a WebSocket endpoint
	ln         net.Listener   // the TCP listener of a WebSocket endpoint
	transport  string         // "udp", "ws" or "wss"
	ua         *sipgo.UserAgent
	srv        *sipgo.Server
	client     *sipgo.Client
	contact    sip.ContactHeader // the Contact of the responses in a dialog
	dialogs    *dialogCache
	host       netip.Addr // the address for Contact and SDP; not valid: find it from each request
	bind       netip.Addr // the address of the RTP sockets
	noRegister bool
}

// webRTC tells if the phones of the endpoint are browsers: SIP over
// WebSocket. A call to such a phone offers WebRTC media.
func (ep *endpoint) webRTC() bool { return ep.transport == "ws" || ep.transport == "wss" }

// endpointSpec is what newEndpoint needs to open one endpoint.
type endpointSpec struct {
	name       string
	addr       string     // the UDP listen address
	host       netip.Addr // the advertised address; not valid for none
	noRegister bool
	transport  string           // "" or "udp", "ws" or "wss"
	cert       *tls.Certificate // the certificate of a "wss" endpoint
}

// specs returns the endpoints of the configuration. With no Listen
// entries, the one endpoint is on Addr.
//
//   - nets: the networks of the configuration file.
func (c *Channel) specs(nets network.Set) ([]endpointSpec, error) {
	if len(c.cfg.Listen) == 0 {
		return []endpointSpec{{addr: c.cfg.Addr, host: c.host}}, nil
	}
	_, defPort, err := net.SplitHostPort(c.cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("addr: %w", err)
	}
	var out []endpointSpec
	seen := make(map[string]bool)
	for i, l := range c.cfg.Listen {
		if _, ok := nets[l.Network]; !ok {
			return nil, fmt.Errorf("listen[%d]: no network %q in networks", i, l.Network)
		}
		if seen[l.Network] {
			return nil, fmt.Errorf("listen[%d]: network %q twice", i, l.Network)
		}
		seen[l.Network] = true
		port := strconv.Itoa(l.Port)
		if l.Port == 0 {
			port = defPort
		}
		local, err := nets.Addr(l.Network)
		if err != nil {
			return nil, err
		}
		adv, err := nets.Advertise(l.Network)
		if err != nil {
			return nil, err
		}
		out = append(out, endpointSpec{name: l.Network, addr: net.JoinHostPort(local.String(), port), host: adv, noRegister: l.NoRegister})
	}
	return out, nil
}

// newEndpoint opens the socket and the SIP stack of an endpoint, and
// sets the handlers of the channel on it.
func (c *Channel) newEndpoint(s endpointSpec, tlsConf *tls.Config) (*endpoint, error) {
	ep := &endpoint{name: s.name, host: s.host, noRegister: s.noRegister, transport: s.transport}
	var err error
	switch s.transport {
	case "ws":
		ep.ln, err = net.Listen("tcp", s.addr)
	case "wss":
		ep.ln, err = tls.Listen("tcp", s.addr, &tls.Config{Certificates: []tls.Certificate{*s.cert}, MinVersion: tls.VersionTLS12})
	default:
		ep.transport = "udp"
		ep.conn, err = net.ListenPacket("udp", s.addr)
	}
	if err != nil {
		return nil, err
	}
	local := ep.localAddr()
	ep.bind = local.Addr().Unmap()
	fail := func(err error) (*endpoint, error) {
		ep.close()
		return nil, err
	}
	if ep.ua, err = sipgo.NewUA(sipgo.WithUserAgent("D-PBX"), sipgo.WithUserAgenTLSConfig(tlsConf),
		sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerTLSServerName(c.tlsServerName))); err != nil {
		return fail(err)
	}
	if ep.srv, err = sipgo.NewServer(ep.ua, sipgo.WithServerLogger(c.log)); err != nil {
		return fail(err)
	}
	contactHost := local.Addr().Unmap().String()
	if s.host.IsValid() {
		contactHost = s.host.String()
	}
	// The client sends from the SIP socket, so that replies and
	// in-dialog requests come back to it.
	if ep.client, err = sipgo.NewClient(ep.ua, sipgo.WithClientHostname(contactHost),
		sipgo.WithClientPort(int(local.Port()))); err != nil {
		return fail(err)
	}
	ep.contact = sip.ContactHeader{Address: sip.Uri{User: "dpbx", Host: contactHost, Port: int(local.Port())}}
	if ep.webRTC() {
		ep.contact.Address.UriParams = sip.NewParams()
		ep.contact.Address.UriParams.Add("transport", ep.transport)
	}
	ep.dialogs = newDialogCache(ep.client, ep.contact, ep.webRTC())

	// Each handler knows the endpoint of its request.
	on := func(h func(*endpoint, *sip.Request, sip.ServerTransaction)) sipgo.RequestHandler {
		return func(req *sip.Request, tx sip.ServerTransaction) { h(ep, req, tx) }
	}
	ep.srv.OnInvite(on(c.onInvite))
	ep.srv.OnAck(on(c.onAck))
	ep.srv.OnBye(on(c.onBye))
	ep.srv.OnUpdate(on(c.onReinvite))
	ep.srv.OnRegister(on(c.onRegister))
	ep.srv.OnOptions(on(c.onOptions))
	ep.srv.OnRefer(on(c.onRefer))
	ep.srv.OnSubscribe(on(c.onSubscribe))
	ep.srv.OnPublish(on(c.onPublish))
	ep.srv.OnMessage(on(c.onMessage))
	ep.srv.OnInfo(on(c.onInfo))
	return ep, nil
}

// localAddr returns the address of the socket.
func (ep *endpoint) localAddr() netip.AddrPort {
	if ep.ln != nil {
		return ep.ln.Addr().(*net.TCPAddr).AddrPort()
	}
	return ep.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// serve serves SIP on the socket until ctx ends.
func (ep *endpoint) serve(ctx context.Context) error {
	var err error
	switch ep.transport {
	case "ws", "wss":
		stop := context.AfterFunc(ctx, func() { ep.ln.Close() })
		defer stop()
		if ep.transport == "ws" {
			err = ep.srv.ServeWS(ep.ln)
		} else {
			err = ep.srv.ServeWSS(ep.ln)
		}
	default:
		stop := context.AfterFunc(ctx, func() { ep.conn.Close() })
		defer stop()
		err = ep.srv.ServeUDP(ep.conn)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// close closes the socket and the SIP stack.
func (ep *endpoint) close() error {
	var errs []error
	if ep.conn != nil {
		if err := ep.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if ep.ln != nil {
		if err := ep.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if ep.ua != nil {
		errs = append(errs, ep.ua.Close())
	}
	return errors.Join(errs...)
}

// mediaAddr returns the local IP address for the SDP of a call: the
// address of the endpoint, or else the address that the request came
// to.
func (ep *endpoint) mediaAddr(req *sip.Request) netip.Addr {
	if ep.host.IsValid() {
		return ep.host
	}
	if ap, err := netip.ParseAddrPort(req.Destination()); err == nil && !ap.Addr().IsUnspecified() {
		return ap.Addr().Unmap()
	}
	if !ep.bind.IsUnspecified() {
		return ep.bind
	}
	// Find the local address of the route to the client. A UDP "dial"
	// sends no packet.
	if conn, err := net.Dial("udp", req.Source()); err == nil {
		defer conn.Close()
		return conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	}
	return netip.IPv4Unspecified()
}

// offerAddr returns the address for the SDP offer of an outgoing call.
func (ep *endpoint) offerAddr() netip.Addr {
	if ep.host.IsValid() {
		return ep.host
	}
	a, _ := netip.ParseAddr(ep.client.Hostname())
	return a
}

// endpointNamed returns the endpoint of a network; the first endpoint
// for "" or a name with no endpoint.
func (c *Channel) endpointNamed(name string) *endpoint {
	if ep := c.findEndpoint(name); ep != nil {
		return ep
	}
	return c.eps[0]
}

// hasEndpoint tells if a trunk may use a network: "" is always good.
func (c *Channel) hasEndpoint(name string) bool { return name == "" || c.findEndpoint(name) != nil }

// findEndpoint returns the endpoint of a network, or nil.
func (c *Channel) findEndpoint(name string) *endpoint {
	for _, ep := range c.eps {
		if ep.name == name {
			return ep
		}
	}
	return nil
}
