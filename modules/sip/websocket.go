package sip

import (
	"crypto/tls"
	"fmt"
	"net"

	"github.com/D-Modem/pbx/system/network"
)

// WebSocketConfig is one SIP over WebSocket socket (RFC 7118), for
// browsers (WebRTC). With tls_cert and tls_key, it is a secure
// WebSocket (wss), which browsers need on a page with https.
type WebSocketConfig struct {
	Addr    string `json:"addr"`     // the TCP listen address, for example "0.0.0.0:8089"
	TLSCert string `json:"tls_cert"` // a PEM certificate file (with the chain); empty for ws without TLS, for example behind a proxy
	TLSKey  string `json:"tls_key"`  // the PEM private key file of tls_cert
	// ACME makes the socket a secure WebSocket with the certificate of
	// "acme", in place of tls_cert and tls_key.
	ACME bool `json:"acme"`
	// Network is the network (a "networks" entry) of the socket and of
	// the RTP of its calls. The socket uses the address of the network
	// and the port of addr. Empty: addr as given.
	Network string `json:"network"`
}

// webSocketSpecs returns the endpoints of the WebSocket sockets.
//
//   - nets: the networks of the configuration file.
func (c *Channel) webSocketSpecs(nets network.Set) ([]endpointSpec, error) {
	var out []endpointSpec
	for i, w := range c.cfg.WebSocket {
		sp := endpointSpec{name: fmt.Sprintf("websocket%d", i), addr: w.Addr, host: c.host, auto: c.cfg.Host == hostAuto, transport: "ws"}
		if (w.TLSCert == "") != (w.TLSKey == "") {
			return nil, fmt.Errorf("websocket[%d]: give tls_cert and tls_key together", i)
		}
		switch {
		case w.ACME && w.TLSCert != "":
			return nil, fmt.Errorf("websocket[%d]: give acme or tls_cert, not both", i)
		case w.ACME:
			if c.certs == nil {
				return nil, fmt.Errorf("websocket[%d]: acme needs \"acme\" in the configuration", i)
			}
			sp.transport, sp.getCert = "wss", c.certs.GetCertificate
		case w.TLSCert != "":
			cert, err := tls.LoadX509KeyPair(w.TLSCert, w.TLSKey)
			if err != nil {
				return nil, fmt.Errorf("websocket[%d]: %w", i, err)
			}
			sp.transport, sp.getCert = "wss", func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }
		}
		if w.Network != "" {
			_, port, err := net.SplitHostPort(w.Addr)
			if err != nil {
				return nil, fmt.Errorf("websocket[%d]: addr: %w", i, err)
			}
			local, err := nets.Addr(w.Network)
			if err != nil {
				return nil, fmt.Errorf("websocket[%d]: %w", i, err)
			}
			if sp.host, err = nets.Advertise(w.Network); err != nil {
				return nil, fmt.Errorf("websocket[%d]: %w", i, err)
			}
			sp.auto = nets.PublicAuto(w.Network)
			sp.addr = net.JoinHostPort(local.String(), port)
		}
		out = append(out, sp)
	}
	return out, nil
}
